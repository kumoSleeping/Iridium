package server

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"testing"

	"github.com/kumoSleeping/iridium/internal/access"
	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/store"
)

// Host Harness derives Bash without a separate Bash switch, and 管理成员 need not see every group
// (kumo #766, #810, #930, #935).
func TestHostHarnessDerivesBashWithinGroups(t *testing.T) {
	t.Parallel()
	l := start(t)
	s := l.s
	l.want(200, "socket", "PUT", "/v1/internal/public", api.SetPublic{Origin: "https://ir.example.com"}, nil)
	mine, err := s.st.AddWorkspace("mine", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	theirs, err := s.st.AddWorkspace("theirs", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for ch, g := range map[string]int64{"in-mine": mine, "in-theirs": theirs} {
		if err := s.ch.Create(store.Channel{ID: ch}); err != nil {
			t.Fatal(err)
		}
		if err := s.st.Assign(ch, g, true); err != nil {
			t.Fatal(err)
		}
	}
	friend, err := s.gate().CreateWebLogin("friend")
	if err != nil {
		t.Fatal(err)
	}
	who := s.personID(friend.ID)
	l.want(200, "socket", "PUT", grantPath(store.Host, who), api.MachineGrant{Guilds: []int64{mine}, Harness: []string{"codex"}}, nil)
	c := caller{Identity: s.gate().IdentityOf(friend)}
	if a := s.can(c.Identity, store.Host); !a.Bash || a.Admin || a.All {
		t.Fatalf("its grant: %+v", a)
	}
	if !s.nonGuestAt(c, "in-mine") || s.nonGuestAt(c, "in-theirs") {
		t.Fatal("Bash where it sees: its groups' channels alone")
	}
	got := s.filterSessions(c, []api.Session{{ID: "in-mine", Workspace: mine}, {ID: "in-theirs", Workspace: theirs}})
	if len(got) != 1 || got[0].ID != "in-mine" {
		t.Fatalf("sessions seen: %+v", got)
	}
	if s.panel(c) {
		t.Fatal("Harness alone manages")
	}
	if use, _ := s.agentRights(c, api.AgentCodex); !use {
		t.Fatal("codex, in its Harness")
	}
	if use, _ := s.agentRights(c, api.AgentClaude); use {
		t.Fatal("claude, out of its Harness")
	}

	// Empty Harness turns the login into a chat-only guest without host Bash.
	l.want(200, "socket", "PUT", grantPath(store.Host, who), map[string]any{"all": false, "guilds": []int64{mine}, "harness": []string{}}, nil)
	if a := s.can(c.Identity, store.Host); a.Bash || a.Admin || a.All || len(a.Harness) != 0 {
		t.Fatalf("empty Harness should drop Bash: %+v", a)
	}
	if s.nonGuest(c) || s.nonGuestAt(c, "in-mine") {
		t.Fatal("chat-only guest should not have Bash")
	}

	// 管理成员 with picked groups keeps its picked groups (not forced to All).
	l.want(200, "socket", "PUT", grantPath(store.Host, who), map[string]any{"admin": true, "all": false, "guilds": []int64{mine}, "harness": []string{"codex"}}, nil)
	if a := s.can(c.Identity, store.Host); !a.Admin || !a.Bash || a.All || len(a.Guilds) != 1 || a.Guilds[0] != mine {
		t.Fatalf("管理成员 with picked groups: %+v", a)
	}
	if !s.panel(c) || !s.nonGuestAt(c, "in-mine") || s.nonGuestAt(c, "in-theirs") {
		t.Fatal("管理成员 should manage while seeing only picked group's sessions")
	}
}

// A member with Bash (non-empty Harness) restricted to picked groups must still be able to @-wake
// agents inside its group's channels, and its event stream must stay filtered to its groups.
func TestScopedBashMemberWakeAndStream(t *testing.T) {
	t.Parallel()
	w := newAccessWorldAs(t, true)
	l, s := w.l, w.l.s
	who := s.personID(w.guest)
	l.want(200, "socket", "PUT", grantPath(store.Host, who), api.MachineGrant{Guilds: []int64{w.groupA}, Harness: []string{api.AllHarness}}, nil)
	c := w.guestCaller()
	if a := s.can(c.Identity, store.Host); !a.Bash || a.All || !slices.Equal(a.Guilds, []int64{w.groupA}) {
		t.Fatalf("scoped grant: %+v", a)
	}

	nick := s.ch.Name(w.helperA)
	var out map[string]any
	if code := w.sat('B', "message.create", map[string]any{"channel_id": w.a, "content": "@" + nick + " hello"}, &out); code != 200 {
		t.Fatalf("@%s in groupA channel: got %d %v, want 200", nick, code, out)
	}

	// Out-of-group channel or out-of-channel agent stays refused.
	if err := s.wakeCheck(c, w.b, w.helperB); !access.IsDenied(err) {
		t.Fatalf("wakeCheck out-of-group: got %v, want denied", err)
	}
	if err := s.wakeCheck(c, w.a, w.helperB); !access.IsDenied(err) {
		t.Fatalf("wakeCheck non-member agent: got %v, want denied", err)
	}

	// Kind restriction still applies when waking inside an allowed group.
	l.want(200, "socket", "PUT", grantPath(store.Host, who), api.MachineGrant{Guilds: []int64{w.groupA}, Harness: []string{"codex"}}, nil)
	if err := s.wakeCheck(c, w.a, w.helperA); !access.IsDenied(err) {
		t.Fatalf("wakeCheck disallowed kind: got %v, want denied", err)
	}
	l.want(200, "socket", "PUT", grantPath(store.Host, who), api.MachineGrant{Guilds: []int64{w.groupA}, Harness: []string{api.AllHarness}}, nil)

	// stateFilter must filter guilds, list, voice, and session:* for scoped Bash members.
	filter := s.stateFilter(c)
	allGuilds, _ := json.Marshal(api.Guilds{Guilds: []api.Workspace{{ID: w.groupA}, {ID: w.groupB}}, Folders: []api.FolderMark{{Path: l.work, Pinned: true}}})
	var g api.Guilds
	if err := json.Unmarshal(filter("guilds", allGuilds), &g); err != nil || len(g.Guilds) != 1 || g.Guilds[0].ID != w.groupA || len(g.Folders) != 0 {
		t.Fatalf("stateFilter guilds: %+v (%v)", g, err)
	}
	ls, _ := s.m.List(context.Background())
	rawList, _ := json.Marshal(ls)
	var rows []api.Session
	if err := json.Unmarshal(filter("list", rawList), &rows); err != nil {
		t.Fatalf("stateFilter list unmarshal: %v", err)
	}
	if !slices.ContainsFunc(rows, func(x api.Session) bool { return x.ID == w.a }) ||
		slices.ContainsFunc(rows, func(x api.Session) bool { return x.ID == w.b }) {
		t.Fatalf("stateFilter list leaked or missed channel: %+v", rows)
	}
	rawVoice, _ := json.Marshal(map[string]any{strconv.FormatInt(w.groupA, 10): []any{}, strconv.FormatInt(w.groupB, 10): []any{}})
	var voice map[string]any
	if err := json.Unmarshal(filter("voice", rawVoice), &voice); err != nil || len(voice) != 1 || voice[strconv.FormatInt(w.groupA, 10)] == nil {
		t.Fatalf("stateFilter voice: %+v (%v)", voice, err)
	}
	if got := string(filter("session:"+w.b, []byte(`{"id":"`+w.b+`"}`))); got != "null" {
		t.Fatalf("stateFilter session:groupB = %s, want null", got)
	}
	if got := string(filter("session:"+w.a, []byte(`{"id":"`+w.a+`"}`))); got == "null" {
		t.Fatal("stateFilter hid session:groupA")
	}
}

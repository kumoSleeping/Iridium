package server

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"github.com/kumoSleeping/iridium/internal/channel"
	"github.com/kumoSleeping/iridium/internal/ident"
	"github.com/kumoSleeping/iridium/internal/satori"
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


// Group-scoped Bash members (like OC: Bash=true, All=false, Guilds=[g]) and guests do not see
// an agent's own session, so channel replies must expose files under the channel ID and the
// server must serve both links and carried non-link files through that channel ID while still
// blocking links attached elsewhere.
func TestChannelAgentFilesForScopedAndGuestMembers(t *testing.T) {
	t.Parallel()
	w := newAccessWorldAs(t, true)
	l, s := w.l, w.l.s
	who := s.personID(w.guest)
	// Give the login Bash + picked groupA (nonGuest=true, hasAll=false).
	l.want(200, "socket", "PUT", grantPath(store.Host, who), api.MachineGrant{Guilds: []int64{w.groupA}, Harness: []string{api.AllHarness}}, nil)

	// Agent attaches a UTF-8 BOM .txt file link and posts a reply naming it in channel A.
	txtBody := append([]byte{0xef, 0xbb, 0xbf}, []byte("print('hello idw')\n")...)
	txtPath := filepath.Join(l.work, "实验四_代码.txt")
	if err := os.WriteFile(txtPath, txtBody, 0o600); err != nil {
		t.Fatal(err)
	}
	var linkHere, linkElsewhere api.FileLink
	l.want(200, "agent-in:"+w.helperA, "POST", "/v1/internal/links", map[string]string{"path": atHost(txtPath)}, &linkHere)
	l.want(200, "socket", "POST", "/v1/internal/links", map[string]string{"path": atHost(txtPath)}, &linkElsewhere)
	ref := strings.TrimPrefix(linkHere.Link, "ir:")
	otherRef := strings.TrimPrefix(linkElsewhere.Link, "ir:")

	// Also create a non-link file uploaded under the agent's session and carried on a channel reply.
	nonLinkInfo := uploadInto(t, l, w.helperA, "carried.txt", []byte("from-agent-session\n"))
	nonLinkRef := nonLinkInfo.Ref

	if _, _, err := s.ch.Say(channel.Message{
		ChannelMessage: store.ChannelMessage{
			Channel: w.a,
			Author:  ident.AgentOf(s.self, w.helperA),
			Kind:    channel.KindSaid,
			Text:    "代码见 [完整代码 TXT](" + linkHere.Link + ")",
		},
		D: channel.Data{Session: w.helperA, Files: []api.FileRef{nonLinkInfo}},
	}); err != nil {
		t.Fatal(err)
	}

	// Satori message.list must emit /files/<channel>/<ref>, never /files/<agent>/<ref>.
	var page satori.BidiList[satori.Message]
	if code := w.sat('B', "message.list", map[string]any{"channel_id": w.a, "limit": 20}, &page); code != 200 {
		t.Fatalf("message.list as scoped Bash: %d", code)
	}
	if len(page.Data) == 0 {
		t.Fatal("empty message.list")
	}
	lastContent := page.Data[len(page.Data)-1].Content
	if !strings.Contains(lastContent, "/files/"+w.a+"/"+ref) || !strings.Contains(lastContent, "/files/"+w.a+"/"+nonLinkRef) {
		t.Fatalf("Satori message did not use channel ID for files: %s", lastContent)
	}
	if strings.Contains(lastContent, "/files/"+w.helperA+"/") {
		t.Fatalf("Satori message leaked agent session ID in file URL: %s", lastContent)
	}

	fetchAsB := func(path string, hdr map[string]string) (int, []byte, http.Header) {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, l.base+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+w.webTok)
		req.Header.Set(HeaderLogin, w.login('B'))
		req.Header.Set(satori.HeaderPlatform, s.self)
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		resp, err := l.web.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, b, resp.Header
	}

	checkMember := func(label string) {
		t.Helper()
		// Preview (Range) and download via channel ID succeed for link and non-link files.
		if code, body, _ := fetchAsB("/v1/internal/sessions/"+w.a+"/files/"+ref, map[string]string{"Range": "bytes=0-1048575"}); code != http.StatusPartialContent || string(body) != string(txtBody) {
			t.Fatalf("%s preview Range: got %d (%q)", label, code, body)
		}
		if code, body, hdr := fetchAsB("/v1/internal/sessions/"+w.a+"/files/"+ref+"?download", nil); code != http.StatusOK || string(body) != string(txtBody) || !strings.HasPrefix(hdr.Get("Content-Disposition"), "attachment") {
			t.Fatalf("%s download: got %d disp=%q", label, code, hdr.Get("Content-Disposition"))
		}
		if code, body, _ := fetchAsB("/v1/internal/sessions/"+w.a+"/files/"+nonLinkRef, nil); code != http.StatusOK || string(body) != "from-agent-session\n" {
			t.Fatalf("%s carried non-link file: got %d (%q)", label, code, body)
		}
		// A link attached elsewhere (outside this channel) must be refused.
		if code, _, _ := fetchAsB("/v1/internal/sessions/"+w.a+"/files/"+otherRef, nil); code != http.StatusUnprocessableEntity {
			t.Fatalf("%s link from elsewhere: got %d, want 422", label, code)
		}
	}

	checkMember("scoped-bash")

	// Drop Harness -> chat-only guest (Bash=false, All=false, Guilds=[groupA]) must also succeed.
	l.want(200, "socket", "PUT", grantPath(store.Host, who), api.MachineGrant{Guilds: []int64{w.groupA}}, nil)
	checkMember("guest")

	// Even after the agent leaves the channel, historical links named in channel messages stay readable.
	if err := s.ch.Leave(w.a, ident.AgentOf(s.self, w.helperA)); err != nil {
		t.Fatal(err)
	}
	checkMember("guest-after-agent-removed")
}

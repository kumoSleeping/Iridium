package server

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/channel"
	"github.com/kumoSleeping/iridium/internal/gate"
	serverlink "github.com/kumoSleeping/iridium/internal/link"
	"github.com/kumoSleeping/iridium/internal/session"
	"github.com/kumoSleeping/iridium/internal/store"
)

// A message naming its file by another session's reference (its agent's: a picture uploaded
// into it) names it by a link of its own after the upgrade, found under the channel; each step
// is done once.
func TestUpgradeFileRefs(t *testing.T) {
	t.Parallel()
	b := start(t)
	ch := b.create(200, "web", api.NewSession{Agent: api.AgentClaude, Cwd: b.work, Text: "first"})
	b.waitReply("web", ch, "ok: first")
	agent := b.agentOf(ch)
	p := filepath.Join(b.work, "pic.png")
	if err := os.WriteFile(p, []byte("\x89PNG\r\n\x1a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := b.s.files.Attach(agent, p)
	if err != nil {
		t.Fatal(err)
	}
	if b.s.knownRef(ch, f.Ref) {
		t.Fatal("known under the channel before")
	}
	d, _ := json.Marshal(channel.Data{Files: []api.FileRef{f}})
	seq, _, err := b.s.st.AddChannelMessage(store.ChannelMessage{Channel: ch, Kind: channel.KindUser, Text: "look", Data: string(d)})
	if err != nil {
		t.Fatal(err)
	}
	// As the first start past them: started already, so its marks taken back.
	for _, u := range upgrades {
		_ = b.s.st.Keep(upgradePrefix+u.name, "")
	}
	b.s.upgrade(upgrades)
	m, _, err := b.s.st.ChannelMessage(ch, seq)
	if err != nil {
		t.Fatal(err)
	}
	var got channel.Data
	if json.Unmarshal([]byte(m.Data), &got) != nil || len(got.Files) != 1 || got.Files[0].Ref == f.Ref {
		t.Fatalf("not named anew: %s", m.Data)
	}
	if q, err := b.s.files.Lookup(ch, got.Files[0].Ref); err != nil || !strings.HasSuffix(q, "pic.png") {
		t.Fatalf("lookup: %q %v", q, err)
	}
	for _, u := range upgrades {
		if b.s.st.Kept(upgradePrefix+u.name) == "" {
			t.Fatalf("%s not marked done", u.name)
		}
	}
	// Done: not again, whatever is there now.
	d2, _ := json.Marshal(channel.Data{Files: []api.FileRef{f}})
	seq2, _, _ := b.s.st.AddChannelMessage(store.ChannelMessage{Channel: ch, Kind: channel.KindUser, Text: "again", Data: string(d2)})
	b.s.upgrade(upgrades)
	m2, _, _ := b.s.st.ChannelMessage(ch, seq2)
	if m2.Data != string(d2) {
		t.Fatalf("run again: %s", m2.Data)
	}
}

// An Iridium paired before v0.2.101 has what it shares noted once: its approved logins that are
// no person of its and no seat; one noted already is left as it is.
func TestUpgradeShares(t *testing.T) {
	t.Parallel()
	b := start(t)
	old, _, err := b.s.gate().CreateApp("old", linkAppType)
	if err != nil {
		t.Fatal(err)
	}
	noted, _, err := b.s.gate().CreateApp("noted", linkAppType)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for _, id := range []string{"claude", "u:1", "local", "seat~1"} {
		if _, err := b.s.st.AddApprovedLogin(old.ID, id, id, now); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := b.s.st.AddLogin(old.ID, "codex", "codex", 10, now); err != nil {
		t.Fatal(err)
	}
	b.s.st.AddApprovedLogin(noted.ID, "claude", "claude", now)
	b.s.st.Keep(sharesKey(noted.ID), `["pi"]`)
	b.s.st.Keep(upgradePrefix+"0.2.109-shares", "")
	b.s.upgrade(upgrades)
	if got := b.s.sharesOf(old.ID); len(got) != 1 || got[0] != "claude" {
		t.Fatalf("old: %v", got)
	}
	if got := b.s.sharesOf(noted.ID); len(got) != 1 || got[0] != "pi" {
		t.Fatalf("noted: %v", got)
	}
}

// A usage row from before the rows said where they ran is placed once: where its session is (one
// this Iridium does not host: here).
func TestUpgradeUsageMachine(t *testing.T) {
	t.Parallel()
	s, cfg, _ := setup(t)
	if err := s.st.AddUsage(store.Usage{Terminal: "x", Session: "gone", Agent: "claude", Model: "m", Input: 5}); err != nil {
		t.Fatal(err)
	}
	if err := s.st.AddUsage(store.Usage{Terminal: "x", Session: "far", Machine: "m1", Agent: "claude", Model: "m", Input: 7}); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+filepath.Join(cfg.StateDir, "iridium.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE usage SET machine = NULL WHERE session = 'gone'`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	for _, u := range upgrades {
		_ = s.st.Keep(upgradePrefix+u.name, "")
	}
	s.upgrade(upgrades)
	if ids, err := s.st.UsageSessionsUnplaced(); err != nil || len(ids) != 0 {
		t.Fatalf("unplaced: %v %v", ids, err)
	}
	here, err := s.st.UsageBy(0, func(time.Time) string { return "d" }, nil, store.UsageOf{Keep: func(m string) bool { return m == "" }})
	if err != nil || len(here) != 1 || here[0].Input != 5 {
		t.Fatalf("here: %+v %v", here, err)
	}
}

// The use of a session run for another Iridium, counted to "link" before 0.2.111, is that
// Iridium's: the one its session is run for, else the one linked here alone.
func TestUpgradeUsageLink(t *testing.T) {
	t.Parallel()
	s, _, _ := setup(t)
	if _, err := s.links.Add(serverlink.Link{ID: "l1", Name: "Bee", URL: "https://bee.example", App: "appB"}); err != nil {
		t.Fatal(err)
	}
	s.st.Keep(session.DrivenKey+"run", "appX/run")
	for _, u := range []store.Usage{
		{Terminal: oldLinkUsage, Session: "run", Agent: "claude", Model: "m", Input: 1},
		{Terminal: oldLinkUsage, Session: "done", Agent: "claude", Model: "m", Input: 2},
		{Terminal: "kumo", Session: "own", Agent: "claude", Model: "m", Input: 4},
	} {
		if err := s.st.AddUsage(u); err != nil {
			t.Fatal(err)
		}
	}
	for _, u := range upgrades {
		_ = s.st.Keep(upgradePrefix+u.name, "")
	}
	s.upgrade(upgrades)
	got, err := s.st.UsageBy(0, func(time.Time) string { return "d" }, nil, store.UsageOf{})
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]int64{}
	for _, r := range got {
		if r.Via != "" {
			t.Fatalf("by an app: %+v", r)
		}
		by[r.Terminal] += r.Input
	}
	if by["appX"] != 1 || by["appB"] != 2 || by["kumo"] != 4 || by[oldLinkUsage] != 0 {
		t.Fatalf("counted to: %v", by)
	}
}

// The nicks Iridium gave before 0.2.111 (a harness's name or a role's with hex digits of the
// session's own id) are taken back; one chosen stays; one of a session another Iridium runs is
// that Iridium's, taken back here (kumo, 2026-12-06).
func TestUpgradeNicks(t *testing.T) {
	t.Parallel()
	s, _, _ := setup(t)
	nicks := map[string]string{
		"b134e2f0-aaaa":    "Claude-b134",
		"session-c54bdf12": "DeepSeek-c54b",
		"d04a1234":         "Neon-d04a",
		"e4446f91-bd02":    "克劳德大小姐-e444",
		"e5556f91-bd02":    "克劳德大小姐-e5556", // more digits of its own, its name taken then
		"f0f0f0f0":         "Fable-fd54",   // digits not of its own id: chosen
		"a1a1a1a1":         "Rin",
		"b2b2b2b2":         "claude2",
		"c3c3c3c3":         "Mio", // run by another Iridium
	}
	for id, nick := range nicks {
		if err := s.st.KeepOldNick(id, nick); err != nil {
			t.Fatal(err)
		}
	}
	s.st.Keep(farPrefix+"c3c3c3c3", `{"app":"appB","login":"claude"}`)
	for _, u := range append(upgrades, gatedUpgrades...) {
		_ = s.st.Keep(upgradePrefix+u.name, "")
	}
	s.ch.Far = nil // the store's own, as the step sees it
	s.upgrade(upgrades)
	s.upgrade(gatedUpgrades)
	// And then made names (0.2.113-names).
	got, err := s.st.AgentNames()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"f0f0f0f0": "Fable-fd54", "a1a1a1a1": "Rin", "b2b2b2b2": "claude2"}
	if len(got) != len(want) {
		t.Fatalf("names: %v", got)
	}
	for id, n := range want {
		if got[id] != n {
			t.Errorf("%s: %q, want %q", id, got[id], n)
		}
	}
	if s.ch.Name("a1a1a1a1") != "Rin" || s.ch.Name("b134e2f0-aaaa") != "" {
		t.Errorf("as the channels read them: %q %q", s.ch.Name("a1a1a1a1"), s.ch.Name("b134e2f0-aaaa"))
	}
}

// Nicks are names since 0.2.113 (kumo, 2026-12-06): each becomes its agent's name, one with none
// has none; in a channel where two go by one name, the later to join is "<name>-2" there alone.
func TestUpgradeNames(t *testing.T) {
	t.Parallel()
	s, _, _ := setup(t)
	s.ch.GiveName = nil
	for _, id := range []string{"x", "y"} {
		if err := s.ch.Create(store.Channel{ID: id}); err != nil {
			t.Fatal(err)
		}
	}
	for _, j := range [][2]string{{"x", "a"}, {"x", "b"}, {"x", "c"}, {"x", "n"}, {"y", "b"}, {"x", "d"}} {
		if _, err := s.ch.Join(j[0], j[1], nil, ""); err != nil {
			t.Fatal(err)
		}
	}
	// d went by the owner's name: a person's in x (the gate open: the step runs after it, the
	// people known; before, the server stopped on a nil gate at each start).
	host := meName
	if !s.ch.Has("x", gate.WebApp, s.meID()) {
		t.Fatalf("the owner %q not a person of x", host)
	}
	for id, nick := range map[string]string{"a": "Rin", "b": "rin", "c": "RIN", "d": host} {
		if err := s.st.KeepOldNick(id, nick); err != nil {
			t.Fatal(err)
		}
	}
	_ = s.st.Keep(upgradePrefix+"0.2.113-names", "") // not done: again
	s.upgrade(gatedUpgrades)
	if s.ch.Name("a") != "Rin" || s.ch.Name("b") != "rin" || s.ch.Name("n") != "" {
		t.Fatalf("names: %q %q %q", s.ch.Name("a"), s.ch.Name("b"), s.ch.Name("n"))
	}
	for _, w := range [][3]string{{"x", "a", "Rin"}, {"x", "b", "rin-2"}, {"x", "c", "RIN-3"}, {"y", "b", "rin"}, {"x", "d", host + "-2"}} {
		if got := s.ch.ShownIn(w[0], w[1]); got != w[2] {
			t.Errorf("%s in %s: %q, want %q", w[1], w[0], got, w[2])
		}
	}
	if old, err := s.st.OldNicks(); err != nil || len(old) != 0 {
		t.Errorf("the nicks left: %v %v", old, err)
	}
}

// Two people's channels (no more, kumo 2026-12-06) lose their marks, "dm:<the two>"; what else
// is kept stays.
func TestUpgradeNoDM(t *testing.T) {
	t.Parallel()
	s, _, _ := setup(t)
	s.st.Keep("dm:a:local|p:ir_web/x", "ch-1")
	s.st.Keep("dm:p:ir_web/x|p:ir_web/y", "ch-2")
	s.st.Keep("dmx", "stays")
	_ = s.st.Keep(upgradePrefix+"0.2.112-no-dm", "") // done as it was set up: again
	s.upgrade(upgrades)
	if kept, err := s.st.KeptUnder("dm:"); err != nil || len(kept) != 0 {
		t.Errorf("marks left: %v %v", kept, err)
	}
	if s.st.Kept("dmx") != "stays" {
		t.Error("another key deleted")
	}
}

// 0.2.114: another Iridium's logins not a kind of agent go, and leave the channels with the rows
// of apps removed before.
func TestUpgradeLinkLogins(t *testing.T) {
	t.Parallel()
	s, _, _ := setup(t)
	info, _, err := s.gate().CreateApp("east", linkAppType)
	if err != nil {
		t.Fatal(err)
	}
	bot, _, err := s.gate().CreateApp("koishi", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range [][2]string{{info.ID, "claude"}, {info.ID, "Fable"}, {info.ID, "Claude"}, {bot.ID, "Fable"}} {
		if _, err := s.st.AddApprovedLogin(l[0], l[1], l[1], time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.ch.Create(store.Channel{ID: "x"}); err != nil {
		t.Fatal(err)
	}
	for _, m := range []string{info.ID + "/claude", info.ID + "/Fable", info.ID + "/Claude", bot.ID + "/Fable", bot.ID + "/*", "gonegonegone/pi", "gonegonegone/*"} {
		if err := s.st.PutChannelMember(store.ChannelMember{Channel: "x", Member: m}); err != nil {
			t.Fatal(err)
		}
	}
	s.ch.Reread()
	_ = s.st.Keep(upgradePrefix+"0.2.114-link-logins", "")
	s.upgrade(gatedUpgrades)
	ms, _ := s.st.ChannelMembers("x")
	var left []string
	for _, m := range ms {
		left = append(left, m.Member)
	}
	if want := []string{info.ID + "/claude", bot.ID + "/Fable", bot.ID + "/*"}; !slices.Equal(left, want) {
		t.Errorf("members %v, want %v", left, want)
	}
	for _, l := range [][3]string{{info.ID, "claude", "y"}, {info.ID, "Fable", ""}, {info.ID, "Claude", ""}, {bot.ID, "Fable", "y"}} {
		if _, there, _ := s.st.Login(l[0], l[1]); there != (l[2] == "y") {
			t.Errorf("login %s/%s there: %v", l[0], l[1], there)
		}
	}
}

// The folder groups of before, as workspaces (docs/workspaces.md "迁移"): this computer's with 5
// channels not archived, or given a guest, kept; one in a kept one's folder with a channel its
// group; the rest removed; marks only on what is left.
func TestUpgradeWorkspaces(t *testing.T) {
	t.Parallel()
	s, _, work := setup(t)
	// The groups of before, as a binary before 0.2.119 put sessions in them (store.OldAssignments).
	db, err := sql.Open("sqlite", filepath.Join(s.cfg.StateDir, "iridium.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	// The server made ran every upgrade on its new database already: assignments as it was.
	if _, err := db.Exec(`CREATE TABLE assignments (session TEXT PRIMARY KEY, workspace INTEGER REFERENCES workspaces(id) ON DELETE CASCADE, manual INTEGER NOT NULL DEFAULT 0, at INTEGER NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	n := 0
	ws := func(path string, shown, archived int) int64 {
		t.Helper()
		id, err := s.st.CreateWorkspace(filepath.Base(path), path)
		if err != nil {
			t.Fatal(err)
		}
		for i := range shown + archived {
			n++
			ch := "ch" + strconv.Itoa(n)
			if err := s.ch.Create(store.Channel{ID: ch, Cwd: path}); err != nil {
				t.Fatal(err)
			}
			if i < shown {
				if _, err := s.st.Show("", ch); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := db.Exec(`INSERT INTO assignments (session, workspace, manual, at) VALUES (?, ?, 0, 1)`, ch, id); err != nil {
				t.Fatal(err)
			}
		}
		return id
	}
	ir := ws(work+"/ir", 5, 0)
	web := ws(work+"/ir/web", 1, 0)
	ws(work+"/ir/web/src", 1, 0) // in a group: none
	ws(work+"/ir/empty", 0, 3)
	few := ws(work+"/few", 2, 0)
	ws(work+"/old", 0, 9)
	ws("pc:/home/u/far", 6, 0)
	given := ws(work+"/given", 1, 0)
	info, err := s.gate().CreateWebLogin("guest")
	if err != nil {
		t.Fatal(err)
	}
	s.st.SetLoginGuest(info.ID, true)
	if err := s.st.SetLoginGuilds(info.ID, []int64{given}); err != nil {
		t.Fatal(err)
	}
	red := "red"
	for _, p := range []string{work + "/ir", work + "/ir/web", work + "/few", work + "/ir/other"} {
		if err := s.st.SetFolderColor(p, red); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.upgradeWorkspaces(); err != nil {
		t.Fatal(err)
	}
	left, _ := s.st.Workspaces()
	var ids []int64
	for _, w := range left {
		ids = append(ids, w.ID)
	}
	slices.Sort(ids)
	if !slices.Equal(ids, []int64{ir, given}) {
		t.Errorf("kept: %+v (ir %d, web %d, few %d)", left, ir, web, few)
	}
	groups, _ := s.st.Groups()
	if len(groups) != 1 || groups[0] != (store.Group{Path: work + "/ir/web", Name: "web"}) {
		t.Errorf("groups: %+v", groups)
	}
	colors, _ := s.st.FolderColors()
	if len(colors) != 2 || colors[work+"/ir"] != red || colors[work+"/ir/web"] != red {
		t.Errorf("marks: %v", colors)
	}
	if g, _ := s.st.LoginGuilds(info.ID); len(g) != 1 || g[0] != given {
		t.Errorf("the guest's: %v", g)
	}
	if _, err := os.Stat(filepath.Join(s.cfg.StateDir, "iridium.db.v0.2.119.bak")); err != nil {
		t.Errorf("no copy before it: %v", err)
	}
	// The groups of before dropped once read, not before.
	if err := s.st.Keep(upgradePrefix+"0.2.119-workspaces", ""); err != nil {
		t.Fatal(err)
	}
	if err := s.upgradeAssignments(); err == nil {
		t.Error("dropped before 0.2.119-workspaces was done")
	}
	if err := s.st.Keep(upgradePrefix+"0.2.119-workspaces", "now"); err != nil {
		t.Fatal(err)
	}
	if err := s.upgradeAssignments(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.st.OldAssignments(); err == nil {
		t.Error("assignments still there")
	}
}

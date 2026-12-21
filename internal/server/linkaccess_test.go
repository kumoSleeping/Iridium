package server

import (
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/gate"
	serverlink "github.com/kumoSleeping/iridium/internal/link"
	"github.com/kumoSleeping/iridium/internal/satori"
	"github.com/kumoSleeping/iridium/internal/sessions"
	"github.com/kumoSleeping/iridium/internal/store"
)

func TestUpgradeLinkAccess(t *testing.T) {
	w := newAccessWorldAs(t, true)
	s := w.l.s
	if err := s.st.DropAccess("link:peerlink"); err != nil {
		t.Fatal(err)
	}
	off := false
	if err := s.links.SetScope("peerlink", api.ServerLinkPatch{On: &off}); err != nil {
		t.Fatal(err)
	}
	if err := s.upgradeLinkAccess(); err != nil {
		t.Fatal(err)
	}
	l, ok := s.links.Get("peerlink")
	if !ok || !l.On || !l.Shares(w.groupA) {
		t.Fatal("old group lost")
	}
	a, err := s.st.AccessList("link:peerlink")
	if err != nil || len(a.Users) != 1 || !a.Users[w.peer.App.ID+"/*"].All {
		t.Fatalf("old grants: %v, %v", a, err)
	}
}

func TestLinkScopeChanges(t *testing.T) {
	a, b := start(t), start(t)
	rm, _ := pairBoth(t, a, b)
	guest := b.addGuest("limited")
	ctx := gate.NewContext(t.Context(), b.s.webWho(guest, "limited"))
	if _, err := rm.Choices(ctx, "claude"); err == nil {
		t.Fatal("restricted login used wildcard")
	}

	id, ok := a.s.links.Of(b.s.self)
	if !ok {
		t.Fatal("no Link")
	}
	l, ok := b.s.links.ByApp(a.s.self)
	if !ok {
		t.Fatal("no reverse transport")
	}
	get := func() api.LinkAccess {
		var out api.LinkAccess
		if code := a.asLogin(l.Token, "", "GET", "/v1/internal/link/access", nil, &out); code != 200 {
			t.Fatalf("access: %d", code)
		}
		return out
	}
	who := b.s.personID(b.s.meID())
	user := gate.Identity{Self: a.s.self, Node: true, App: b.s.self, Login: b.s.meID()}
	if snap := get(); !snap.On || !slices.ContainsFunc(snap.Users, func(x api.MachineMember) bool { return x.Who == b.s.self+"/*" && x.All }) {
		t.Fatal("missing migrated grant")
	}
	if snap := get(); !slices.Contains(snap.Offered, "codex") {
		t.Fatalf("missing installed codex in offered: %v", snap.Offered)
	}
	a.want(200, "socket", "PUT", grantPath("link:"+id, who), map[string]any{"all": true, "harness": []string{"codex"}}, nil)
	if _, err := rm.Choices(gate.NewContext(t.Context(), b.s.webWho(b.s.meID(), "")), "claude"); err == nil {
		t.Fatal("ungranted agent allowed")
	}

	g, err := a.s.st.AddWorkspace("later", a.work+"/new")
	if err != nil {
		t.Fatal(err)
	}
	if lk, _ := a.s.links.Get(id); !lk.Shares(g) {
		t.Fatal("new workspace excluded")
	}
	a.want(400, "socket", "PUT", "/v1/internal/machines/link:"+id+"/master", api.SetMaster{Who: who}, nil)
	if err := a.s.st.DropAccess("link:" + id); err != nil {
		t.Fatal(err)
	}
	a.want(200, "socket", "PUT", grantPath("link:"+id, who), api.MachineGrant{Admin: true, Bash: true}, nil)
	cli := gate.HostIdentity
	cli.Login = b.s.meID()
	if _, err := rm.Choices(gate.NewContext(t.Context(), cli), "codex"); err != nil {
		t.Fatalf("signed-in CLI: %v", err)
	}
	for _, on := range []bool{false, true} {
		a.want(200, "socket", "PATCH", "/v1/internal/serverlinks/"+id, api.ServerLinkPatch{On: &on}, nil)
		if snap := get(); snap.On != on || !snap.All || len(snap.Users) != 1 || snap.Users[0].Who != who {
			t.Fatal("switch discarded state")
		}
		if a.s.can(user, "link:"+id).Bash != on {
			t.Fatal("switch ignored")
		}
		for until := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			if v, ok := b.s.receivedAccess.Load(a.s.self); ok {
				got := v.(api.LinkAccess)
				if got.All && got.On == on && len(got.Users) == 1 && got.Users[0].Who == who {
					break
				}
			}
			if time.Now().After(until) {
				t.Fatalf("access push on=%v", on)
			}
		}
	}
}

func testReturnVisit(t *testing.T, a, b *live, id, source, receiver string) {
	t.Helper()
	if err := b.s.setHostAccess(receiver, store.Access{Admin: true, Bash: true}); err != nil {
		t.Fatal(err)
	}
	for until := time.Now().Add(12 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		_, seen := a.s.receivedAccess.Load(b.s.self)
		_, sent := b.s.receivedAccess.Load(a.s.self)
		if seen && sent && b.s.far.Remote(a.s.self).Online() {
			break
		}
		if time.Now().After(until) {
			t.Fatalf("pair not ready: sent=%v seen=%v", sent, seen)
		}
	}
	ch := b.create(200, "web", api.NewSession{Agent: api.AgentClaude, Cwd: atHost(b.work)})
	room := b.s.self + "/" + ch
	read := func(who string) int { return a.satAs(who, "message.list", map[string]any{"channel_id": room}, nil) }
	denied := func(who string) {
		t.Helper()
		if code := read(who); code != 403 && code != 404 && code != 422 {
			t.Fatalf("unexpected channel visibility: %d", code)
		}
	}
	denied(source)
	path := "/v1/internal/channels/" + ch + "/members"
	var members api.ChannelMembers
	if code := b.asLogin(b.s.webToken, receiver, "POST", path, api.NewMember{Node: a.s.self, Agent: "claude", Nick: "helper"}, &members); code != 200 {
		t.Fatalf("add offered agent: %d", code)
	}
	var member string
	for _, m := range members.Members {
		if m.Node == a.s.self {
			member = m.Member
		}
	}
	if member == "" {
		t.Fatal("missing offered agent")
	}
	if code := read(source); code != 200 {
		t.Fatalf("return read: %d", code)
	}
	denied(a.addGuest("reader"))
	if code := a.satAs(source, "message.create", map[string]any{"channel_id": room, "content": "@helper hello"}, nil); code != 200 {
		t.Fatalf("return mention: %d", code)
	}
	b.waitSaid("web", ch, "ok: #", "hello")
	if code := a.satAs(source, "message.create", map[string]any{"channel_id": room, "content": "@helper /clear"}, nil); code == 200 {
		t.Fatal("return command allowed")
	}
	for _, on := range []bool{false, true} {
		a.want(200, "socket", "PATCH", "/v1/internal/serverlinks/"+id, api.ServerLinkPatch{On: &on}, nil)
		for until := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			v, ok := b.s.receivedAccess.Load(a.s.self)
			if ok && v.(api.LinkAccess).On == on {
				break
			}
			if time.Now().After(until) {
				t.Fatalf("return offer on=%v", on)
			}
		}
		if !on {
			denied(source)
		} else if code := read(source); code != 200 {
			t.Fatalf("reopened: %d", code)
		}
	}
	cl := caller{Identity: a.s.webWho(source, "source")}
	var row satori.Channel
	if code := a.satAs(source, "channel.get", map[string]any{"channel_id": room}, &row); code != 200 || row.ID != room || row.Audience != nil {
		t.Fatalf("client channel: %d %s %v", code, row.ID, row.Audience)
	}
	if !a.s.remoteVisible(cl, b.s.self, room) {
		t.Fatal("missing return access")
	}
	b.want(200, "web", "DELETE", path+"/"+url.PathEscape(member), nil, nil)
	for end := time.Now().Add(5 * time.Second); a.s.remoteVisible(cl, b.s.self, room); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("last remote agent left but the cached return grant survived")
		}
	}
	denied(source)
}

func TestLinkedAudience(t *testing.T) {
	w := newAccessWorld(t)
	s, app := w.l.s, w.peer.App.ID
	backend := satoriBackend{s: s}
	s.receivedAccess.Store(app, api.LinkAccess{On: true, Groups: []int64{1, 2}, Users: []api.MachineMember{
		{Who: s.personID(w.kumo), Guilds: []int64{1, 3}},
		{Who: s.personID(w.guest), Guilds: []int64{2}},
	}})
	channels := []satori.Channel{}
	for i, name := range []string{"one", "two", "private"} {
		id := app + "/" + name
		channels = append(channels, satori.Channel{ID: id, Audience: &satori.Audience{Guild: int64(i + 1)}, Data: &api.Session{ID: id, Workspace: int64(i + 1)}})
	}
	s.acceptChannels(app, channels, true, false)
	s.acceptChannels(app, channels[1:2], true, false)
	s.acceptChannels(app, []satori.Channel{{ID: app + "/return", Audience: &satori.Audience{Return: true}}}, false, false)
	for i, ch := range channels[:2] {
		s.remoteEvent(app, satori.Event{Type: "message-created", Channel: &satori.Channel{ID: strings.TrimPrefix(ch.ID, app+"/")}, Audience: &satori.Audience{Guild: int64(i + 1)}, Message: &satori.Message{ID: "1", Content: `<at type="all"/>`, Data: map[string]string{"kind": "user"}}})
	}
	for i, login := range []string{w.kumo, w.guest} {
		p := s.personOf(caller{Identity: s.webWho(login, "")})
		if marks := s.atsOf(p); len(marks) != 1 || marks[channels[i].ID].Seq != 1 {
			t.Errorf("marks: %d %v", i, marks)
		}

		c := satori.Caller{App: s.self, Login: login}
		rows := backend.RemoteChannels(t.Context(), c, false)
		if len(rows) != 1 || rows[0].ID != channels[i].ID {
			t.Fatalf("offline rows for %d: %+v", i, rows)
		}
		for j, ch := range channels {
			if backend.Sees(c, ch.ID) != (i == j) {
				t.Errorf("event for %d from group %d", i, j+1)
			}
		}
		if backend.Sees(c, app+"/return") != (i == 0) {
			t.Errorf("return event for %d", i)
		}
	}
}

func TestPeerChannelAudience(t *testing.T) {
	a, b := start(t), start(t)
	pairBoth(t, b, a)
	node := a.s.self
	room := a.create(200, "web", api.NewSession{Cwd: atHost(a.work)})
	group, err := a.s.st.AddWorkspace("shared", a.work+"/shared")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.s.st.Assign(room, group, true); err != nil {
		t.Fatal(err)
	}
	a.want(200, "web", "POST", "/v1/internal/channels/"+room+"/members", api.NewMember{Node: b.s.self, Agent: api.AgentClaude}, nil)
	restricted := b.addGuest("reader")
	cl := caller{Identity: b.s.webWho(restricted, "reader")}
	id, ok := b.s.links.Of(node)
	if !ok {
		t.Fatal("missing transport")
	}
	link, ok := a.s.links.Of(b.s.self)
	if !ok {
		t.Fatal("missing offer")
	}
	if err := a.s.st.ChangeAccess("link:"+link, cl.ID(), "", &store.Access{Guilds: []int64{group}}); err != nil {
		t.Fatal(err)
	}
	a.s.publishLinkAccess(link)
	raw, err := b.s.linkc.Call(t.Context(), id, b.s.linkLogin(cl, node), "channel.list", nil)
	if err != nil {
		t.Fatal(err)
	}
	var page satori.List[satori.Channel]
	if err := json.Unmarshal(raw, &page); err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(page.Data, func(c satori.Channel) bool { return c.ID == room })
	if i < 0 || page.Data[i].Audience == nil || !page.Data[i].Audience.Return || page.Data[i].Audience.Guild != group {
		t.Fatal("missing node audience in channel.list")
	}
	var client satori.List[satori.Channel]
	b.wantSat(200, "web", "channel.list", nil, &client)
	full := node + "/" + room
	if !slices.ContainsFunc(client.Data, func(c satori.Channel) bool { return c.ID == full && c.Audience == nil }) {
		t.Fatal("channel missing or audience exposed")
	}
	b.s.acceptChannels(node, nil, true, true)
	b.s.remotes.mu.Lock()
	cached := b.s.remotes.node(b.s, node).Audiences[full]
	b.s.remotes.mu.Unlock()
	if cached.Return || cached.Guild != group {
		t.Fatalf("absent channel after refresh: %+v", cached)
	}
}

// A shared group reaches the other node as the sidebar draws it: its folder colour and its face,
// the face a path of the sharing node, made one of the receiving node's as it is shown there.
func TestLinkGroupLooks(t *testing.T) {
	w := newAccessWorldAs(t, true)
	s := w.l.s
	if err := s.st.SetWorkspaceColor(w.groupA, "blue"); err != nil {
		t.Fatal(err)
	}
	if err := s.st.PutAvatar(store.GuildAvatarKey(w.groupA), []byte("\x89PNG\r\n\x1a\n"), "v1"); err != nil {
		t.Fatal(err)
	}
	l, ok := s.links.Get("peerlink")
	if !ok {
		t.Fatal("no Link")
	}
	if err := s.st.ChangeAccess("link:peerlink", w.peer.App.ID+"/mio", "", &store.Access{Guilds: []int64{w.groupA}}); err != nil {
		t.Fatal(err)
	}
	out, err := s.linkAccess(l)
	if err != nil {
		t.Fatal(err)
	}
	face := fmt.Sprintf("/v1/internal/guilds/%d/avatar?v=v1", w.groupA)
	i := slices.IndexFunc(out.Folders, func(g api.LinkGroup) bool { return g.ID == w.groupA })
	if i < 0 || out.Folders[i].Color != "blue" || out.Folders[i].Avatar != face {
		t.Fatalf("shared group: %+v", out.Folders)
	}

	const peer = "ir_looks"
	s.receivedAccess.Store(peer, out)
	a := &api.App{ID: peer}
	s.receivedView(caller{Identity: s.webWho(w.kumo, "")}, a)
	if a.Received == nil || len(a.Received.Folders) <= i || a.Received.Folders[i].Avatar != nodeFaceURL(peer, face) || a.Received.Folders[i].Color != "blue" {
		t.Fatalf("received group: %+v", a.Received)
	}
	if kept, _ := s.receivedAccess.Load(peer); kept.(api.LinkAccess).Folders[i].Avatar != face {
		t.Fatal("the stored summary was rewritten")
	}
}

// A person's words come to a linked channel's row (kumo #118: "undefined:" as they came): the row
// says who by name and whole ID, as this node's rows do, so the page can tell the one looking.
func TestLinkedRowSaysWho(t *testing.T) {
	w := newAccessWorld(t)
	s, app := w.l.s, w.peer.App.ID
	backend := satoriBackend{s: s}
	s.receivedAccess.Store(app, api.LinkAccess{On: true, Groups: []int64{1}, Users: []api.MachineMember{{Who: s.personID(w.kumo), Guilds: []int64{1}}}})
	id := app + "/room"
	s.acceptChannels(app, []satori.Channel{{ID: id, Audience: &satori.Audience{Guild: 1}, Data: &api.Session{ID: id, Workspace: 1}}}, true, false)
	s.remoteEvent(app, satori.Event{Type: "message-created", Channel: &satori.Channel{ID: "room"}, Audience: &satori.Audience{Guild: 1}, Message: &satori.Message{ID: "1", Content: "hi", CreatedAt: 1, User: &satori.User{ID: "someone", Name: "Someone"}, Data: map[string]string{"kind": "user"}}})
	rows := backend.RemoteChannels(t.Context(), satori.Caller{App: s.self, Login: w.kumo}, false)
	if len(rows) != 1 || rows[0].Data == nil || rows[0].Data.Last == nil {
		t.Fatalf("rows %+v", rows)
	}
	l := rows[0].Data.Last
	if l.Role != "user" || l.From != "Someone" || l.FromTerminal == "" || l.Nick != "" {
		t.Fatalf("last %+v", *l)
	}
}

func TestLinkHarnessDecoupledFromGroups(t *testing.T) {
	a, b := start(t), start(t)
	rm, _ := pairBoth(t, a, b)
	id, ok := a.s.links.Of(b.s.self)
	if !ok {
		t.Fatal("no Link")
	}
	l, ok := a.s.links.Get(id)
	if !ok {
		t.Fatal("missing Link")
	}
	bLink, ok := b.s.links.ByApp(a.s.self)
	if !ok {
		t.Fatal("missing reverse transport")
	}
	group, err := a.s.st.AddWorkspace("shared", a.work+"/shared")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.s.st.DropAccess("link:" + id); err != nil {
		t.Fatal(err)
	}
	if l, ok = a.s.links.Get(id); !ok {
		t.Fatal("missing Link")
	}
	claudeCh := a.create(200, "socket", api.NewSession{Agent: api.AgentClaude, Cwd: atHost(a.work)})
	codexCh := a.create(200, "socket", api.NewSession{Agent: api.AgentCodex, Cwd: atHost(a.work)})
	claudeSID, codexSID := a.agentOf(claudeCh), a.agentOf(codexCh)

	withClaudeAndGroup := b.addGuest("grp-h")
	harnessOnly := b.addGuest("h-only")
	allNoHarness := b.addGuest("no-harness")
	for _, row := range []struct {
		who   string
		grant store.Access
	}{
		{b.s.personID(withClaudeAndGroup), store.Access{Admin: true, Bash: true, Guilds: []int64{group}, Harness: []string{"claude"}}},
		{b.s.personID(harnessOnly), store.Access{Harness: []string{"claude"}}},
		{b.s.personID(allNoHarness), store.Access{All: true, Harness: []string{}}},
	} {
		if err := a.s.st.ChangeAccess("link:"+id, row.who, "", &row.grant); err != nil {
			t.Fatal(err)
		}
	}
	l, _ = a.s.links.Get(id)

	// 1. CheckCall + Link RPCs (Choices, Open, PeerSessions, PeerQuota, Close, Decline).
	asPeer := func(login string) linkPeer {
		t.Helper()
		p, err := (linkPeer{s: a.s, l: l}).CheckCall(sessions.Msg{M: "Choices", Who: b.s.personID(login)})
		if err != nil {
			t.Fatalf("CheckCall Choices for %s: %v", login, err)
		}
		return p.(linkPeer)
	}
	checkCallErr := func(login, method string) error {
		_, err := (linkPeer{s: a.s, l: l}).CheckCall(sessions.Msg{M: method, Who: b.s.personID(login)})
		return err
	}

	// withClaudeAndGroup (all=false, guilds=[group], harness=[claude]):
	pGroup := asPeer(withClaudeAndGroup)
	if _, err := pGroup.Choices(t.Context(), "claude"); err != nil {
		t.Fatalf("withClaudeAndGroup Choices claude: %v", err)
	}
	if _, err := pGroup.Choices(t.Context(), "codex"); err == nil {
		t.Fatal("withClaudeAndGroup Choices codex should be denied")
	}
	if _, err := pGroup.Open(t.Context(), sessions.Open{Login: "codex"}); err == nil {
		t.Fatal("withClaudeAndGroup Open codex should be denied")
	}
	if _, err := pGroup.Open(t.Context(), sessions.Open{Only: true, Resume: codexSID}); err == nil {
		t.Fatal("withClaudeAndGroup Open Only codex should be denied")
	}
	if list, err := pGroup.PeerSessions(t.Context()); err != nil {
		t.Fatalf("withClaudeAndGroup PeerSessions: %v", err)
	} else {
		var ids []string
		for _, s := range list {
			ids = append(ids, s.ID)
		}
		if !slices.Contains(ids, claudeSID) || slices.Contains(ids, codexSID) {
			t.Fatalf("withClaudeAndGroup PeerSessions = %v, want claude only", ids)
		}
	}
	if err := checkCallErr(withClaudeAndGroup, "PeerQuota"); err != nil {
		t.Fatalf("withClaudeAndGroup PeerQuota CheckCall: %v", err)
	}
	if err := checkCallErr(withClaudeAndGroup, "Close"); err != nil {
		t.Fatalf("withClaudeAndGroup Close CheckCall: %v", err)
	}
	if err := checkCallErr(withClaudeAndGroup, "Decline"); err == nil {
		t.Fatal("withClaudeAndGroup Decline should still require all groups")
	}
	if _, err := rm.Choices(gate.NewContext(t.Context(), b.s.webWho(withClaudeAndGroup, "with-group")), "claude"); err != nil {
		t.Fatalf("remote Choices claude with all=false: %v", err)
	}
	if _, err := rm.Choices(gate.NewContext(t.Context(), b.s.webWho(withClaudeAndGroup, "with-group")), "codex"); err == nil {
		t.Fatal("remote Choices codex should be denied")
	}

	// harnessOnly (all=false, guilds=nil, harness=[claude]):
	if err := checkCallErr(harnessOnly, "Choices"); err != nil {
		t.Fatalf("harnessOnly Choices CheckCall: %v", err)
	}
	if err := checkCallErr(harnessOnly, "Open"); err != nil {
		t.Fatalf("harnessOnly Open CheckCall: %v", err)
	}
	if err := checkCallErr(harnessOnly, "PeerSessions"); err != nil {
		t.Fatalf("harnessOnly PeerSessions CheckCall: %v", err)
	}
	if err := checkCallErr(harnessOnly, "PeerQuota"); err != nil {
		t.Fatalf("harnessOnly PeerQuota CheckCall: %v", err)
	}
	if code := a.asLogin(bLink.Token, harnessOnly, "GET", "/v1/internal/agents/claude/choices", nil, nil); code != 200 {
		t.Fatalf("harnessOnly HTTP claude choices: %d", code)
	}
	if code := a.asLogin(bLink.Token, harnessOnly, "GET", "/v1/internal/agents/codex/choices", nil, nil); code != 403 {
		t.Fatalf("harnessOnly HTTP codex choices: %d, want 403", code)
	}

	// allNoHarness (all=true, harness=[]):
	for _, m := range []string{"Choices", "Open", "PeerSessions", "PeerQuota"} {
		if err := checkCallErr(allNoHarness, m); err == nil {
			t.Fatalf("allNoHarness %s should be denied", m)
		}
	}
	if code := a.asLogin(bLink.Token, allNoHarness, "GET", "/v1/internal/agents/claude/choices", nil, nil); code != 403 {
		t.Fatalf("allNoHarness HTTP claude choices: %d, want 403", code)
	}

	// 2. Denial wording points to an Admin on the providing node, not local settings.
	if err := checkCallErr(allNoHarness, "Choices"); err == nil || strings.Contains(err.Error(), "Settings ›") || !strings.Contains(err.Error(), "Admin") {
		t.Fatalf("unexpected denial wording: %v", err)
	}
	// Unknown method fails closed.
	if err := checkCallErr(withClaudeAndGroup, "UnknownFutureMethod"); err == nil {
		t.Fatal("unknown peer method should fail closed")
	}

	// 3. receivedGrant + receivedView + legacy b.ebb858b compatibility.
	peer := a.s.self
	b.s.receivedAccess.Store(peer, api.LinkAccess{
		On:      true,
		All:     true,
		Offered: []string{"claude", "codex"},
		Users: []api.MachineMember{
			{Who: b.s.personID(withClaudeAndGroup), Admin: true, Bash: true, Guilds: []int64{group}, Harness: []string{"claude"}},
			{Who: b.s.personID(harnessOnly), Harness: []string{"claude"}},
			{Who: b.s.personID(allNoHarness), All: true, Harness: []string{}},
		},
	})
	checkView := func(login string) *api.App {
		app := &api.App{ID: peer, Far: true}
		b.s.receivedView(caller{Identity: b.s.webWho(login, "")}, app)
		return app
	}
	if app := checkView(withClaudeAndGroup); !app.Far || !slices.Equal(app.Shares, []string{"claude"}) || app.Received == nil {
		t.Fatalf("withClaudeAndGroup view: far=%t shares=%v recv=%+v", app.Far, app.Shares, app.Received)
	}
	if app := checkView(harnessOnly); !app.Far || !slices.Equal(app.Shares, []string{"claude"}) || app.Received == nil || !slices.Equal(app.Received.Offered, []string{"claude"}) {
		t.Fatalf("harnessOnly view: far=%t shares=%v recv=%+v", app.Far, app.Shares, app.Received)
	}
	if app := checkView(allNoHarness); app.Far || len(app.Shares) != 0 || app.Received == nil || len(app.Received.Offered) != 0 {
		t.Fatalf("allNoHarness view: far=%t shares=%v recv=%+v", app.Far, app.Shares, app.Received)
	}

	// Legacy b.ebb858b provider (all=true, harness omitted / nil).
	legacyUser := b.addGuest("legacy")
	b.s.receivedAccess.Store(peer, api.LinkAccess{
		On:      true,
		All:     true,
		Offered: []string{"codex"},
		Users:   []api.MachineMember{{Who: b.s.personID(legacyUser), All: true}},
	})
	if app := checkView(legacyUser); !app.Far || !slices.Equal(app.Shares, []string{"codex"}) {
		t.Fatalf("legacy b.ebb858b view: far=%t shares=%v", app.Far, app.Shares)
	}
}

func TestReadsSharedAllowsHarnessOnly(t *testing.T) {
	a, b := start(t), start(t)
	pairBoth(t, a, b)
	peer := a.s.self
	hostAdmin := b.addPanel("boss")
	restricted := b.addGuest("viewer")
	empty := b.addGuest("empty")

	// Set A's Link roster for one-way Harness-only access (no groups), with only claude installed.
	linkID, ok := a.s.links.Of(b.s.self)
	if !ok {
		t.Fatal("missing Link on A")
	}
	a.s.links.InstalledOffers = func() []serverlink.Offer {
		return []serverlink.Offer{{Login: "claude", Agent: api.AgentClaude}}
	}
	a.want(200, "socket", "PUT", grantPath("link:"+linkID, b.s.personID(hostAdmin)), map[string]any{"admin": true, "bash": true, "all": false, "guilds": []int64{}, "harness": []string{"claude"}}, nil)
	a.want(200, "socket", "PUT", grantPath("link:"+linkID, b.s.personID(restricted)), map[string]any{"all": false, "guilds": []int64{}, "harness": []string{"claude"}}, nil)
	a.want(200, "socket", "PUT", grantPath("link:"+linkID, b.s.personID(empty)), map[string]any{"all": false, "guilds": []int64{}, "harness": []string{}}, nil)
	a.want(200, "socket", "DELETE", grantPath("link:"+linkID, b.s.self+"/*"), nil, nil)
	var lastSnap api.LinkAccess
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if v, ok := b.s.receivedAccess.Load(peer); ok {
			snap := v.(api.LinkAccess)
			lastSnap = snap
			if slices.ContainsFunc(snap.Users, func(u api.MachineMember) bool {
				return u.Who == b.s.personID(restricted) && !u.All && len(u.Guilds) == 0 && slices.Equal(u.Harness, []string{"claude"})
			}) &&
				slices.ContainsFunc(snap.Users, func(u api.MachineMember) bool {
					return u.Who == b.s.personID(empty) && !u.All && len(u.Guilds) == 0 && len(u.Harness) == 0
				}) &&
				!slices.ContainsFunc(snap.Users, func(u api.MachineMember) bool { return u.Who == b.s.self+"/*" }) {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("B never received updated LinkAccess snapshot: %+v", lastSnap)
		}
	}

	if err := b.s.readsShared(caller{Identity: b.s.webWho(hostAdmin, "")}, peer); err != nil {
		t.Fatalf("hostAdmin with Harness-only Link refused by readsShared: %v", err)
	}
	if err := b.s.readsShared(caller{Identity: b.s.webWho(restricted, "")}, peer); err != nil {
		t.Fatalf("restricted login with Harness-only Link refused by readsShared: %v", err)
	}
	if err := b.s.readsShared(caller{Identity: b.s.webWho(empty, "")}, peer); err == nil {
		t.Fatal("login with neither groups nor Harness should still be refused by readsShared")
	}
	// The invitation panel needs the approved login even before any agent
	// from that node has joined a channel the caller can see.
	for login, want := range map[string]bool{restricted: true, empty: false} {
		var apps api.Apps
		if code := b.asLogin(b.s.webToken, login, "GET", "/v1/internal/apps", nil, &apps); code != 200 {
			t.Fatalf("apps: %d", code)
		}
		visible := slices.ContainsFunc(apps.Logins, func(l api.Login) bool { return l.App == peer && l.ID == "claude" && l.ApprovedAt > 0 })
		if visible != want {
			t.Fatalf("shared Agent visible=%v, want %v", visible, want)
		}
	}
	// The desktop changed its selection after pairing. A stale pairing
	// record must neither deny the current offer nor revive the previous one.
	if err := b.s.st.Keep(sharesKey(peer), `["codex"]`); err != nil {
		t.Fatal(err)
	}
	if err := b.s.memberNode(&api.NewMember{Node: peer, Agent: api.AgentCodex}); err == nil {
		t.Fatal("stale offer accepted")
	}
	room := b.create(200, "web", api.NewSession{Agent: api.AgentClaude, Cwd: atHost(b.work)})
	if err := b.s.ch.SetPeople(room, append(b.s.ch.People(room), b.s.personID(restricted), b.s.personID(empty))); err != nil {
		t.Fatal(err)
	}
	path := "/v1/internal/channels/" + room + "/members"
	if code := b.asLogin(b.s.webToken, restricted, "POST", path, api.NewMember{Node: peer, Agent: api.AgentClaude, Cwd: "/private"}, nil); code != 403 {
		t.Fatalf("custom folder: %d, want 403", code)
	}
	for login, want := range map[string]int{empty: 403, restricted: 200} {
		if code := b.asLogin(b.s.webToken, login, "POST", path, api.NewMember{Node: peer, Agent: api.AgentClaude, Nick: "helper"}, nil); code != want {
			t.Fatalf("invite status %d, want %d", code, want)
		}
	}
	// Verify readsAgentChoices allows ?node=<peer> for Harness-only callers and denies empty callers.
	if code := b.asLogin(b.s.webToken, restricted, "GET", "/v1/internal/agents/claude/choices?node="+peer, nil, nil); code == 403 {
		t.Fatalf("restricted Harness-only choices?node=%s returned 403", peer)
	}
	if code := b.asLogin(b.s.webToken, empty, "GET", "/v1/internal/agents/claude/choices?node="+peer, nil, nil); code != 403 {
		t.Fatalf("empty caller choices?node=%s returned %d, want 403", peer, code)
	}
}

func TestLinkMemberRowDirectWithoutCeiling(t *testing.T) {
	a, b := start(t), start(t)
	pairBoth(t, a, b)
	id, ok := a.s.links.Of(b.s.self)
	if !ok {
		t.Fatal("missing Link")
	}
	g1, err := a.s.st.AddWorkspace("one", a.work+"/one")
	if err != nil {
		t.Fatal(err)
	}
	g2, err := a.s.st.AddWorkspace("two", a.work+"/two")
	if err != nil {
		t.Fatal(err)
	}
	alice := b.addGuest("alice")
	aliceWho := b.s.personID(alice)
	a.want(200, "socket", "PUT", grantPath("link:"+id, aliceWho), map[string]any{
		"all":     false,
		"guilds":  []int64{g1, g2},
		"harness": []string{"claude", "agy"},
	}, nil)

	lk, _ := a.s.links.Get(id)
	peer := linkPeer{s: a.s, l: lk}
	checkKind := func(method string, kind api.Agent) error {
		p, err := peer.CheckCall(sessions.Msg{M: method, Who: aliceWho})
		if err != nil {
			return err
		}
		if !p.(linkPeer).allowsKind(kind) {
			return p.(linkPeer).denyKind(kind)
		}
		return nil
	}
	if err := checkKind("Choices", api.AgentClaude); err != nil {
		t.Fatalf("claude on member row: %v", err)
	}
	if err := checkKind("Choices", api.AgentAgy); err != nil {
		t.Fatalf("agy on member row: %v", err)
	}
	if err := checkKind("Choices", api.AgentCodex); err == nil {
		t.Fatal("codex outside member row should be blocked")
	}

	// Narrowing Alice's own row immediately removes agy and g2.
	a.want(200, "socket", "PUT", grantPath("link:"+id, aliceWho), map[string]any{
		"all":     false,
		"guilds":  []int64{g1},
		"harness": []string{"claude"},
	}, nil)
	if err := checkKind("Choices", api.AgentClaude); err != nil {
		t.Fatalf("claude after narrow: %v", err)
	}
	if err := checkKind("Choices", api.AgentAgy); err == nil {
		t.Fatal("agy should be blocked once removed from member row")
	}

	// receivedView reflects Alice's own row directly.
	b.s.receivedAccess.Store(a.s.self, api.LinkAccess{
		On:      true,
		All:     false,
		Groups:  []int64{g1},
		Offered: []string{"claude", "agy"},
		Folders: []api.LinkGroup{{ID: g1, Name: "one"}},
		Users:   []api.MachineMember{{Who: aliceWho, All: false, Guilds: []int64{g1}, Harness: []string{"claude"}}},
	})
	app := &api.App{ID: a.s.self, Far: true}
	b.s.receivedView(caller{Identity: b.s.webWho(alice, "")}, app)
	if !slices.Equal(app.Shares, []string{"claude"}) || app.LinkGrant == nil || !slices.Equal(app.LinkGrant.Guilds, []int64{g1}) || app.Received == nil || !slices.Equal(app.Received.Groups, []int64{g1}) {
		t.Fatalf("receivedView mismatch: shares=%v grant=%+v recv=%+v", app.Shares, app.LinkGrant, app.Received)
	}
}

func TestLinkPeerLoginsAPI(t *testing.T) {
	t.Parallel()
	a, b := start(t), start(t)
	pairBoth(t, a, b)

	// Add a brand-new panel login on B that has never spoken to A.
	silent := b.addGuest("SilentAlice")

	// GET /v1/internal/link/logins: bare Link token works; login-qualified Link token and web token get 403.
	bLink, ok := a.s.links.ByApp(b.s.self)
	if !ok {
		t.Fatal("missing A -> B link")
	}
	var rawLogins []api.Login
	if code := b.asLogin(bLink.Token, "", "GET", "/v1/internal/link/logins", nil, &rawLogins); code != 200 {
		t.Fatalf("GET link/logins with bare Link token: %d", code)
	}
	if !slices.ContainsFunc(rawLogins, func(l api.Login) bool { return l.ID == silent && l.Name == "SilentAlice" }) {
		t.Fatalf("link/logins missing silent login %s: %+v", silent, rawLogins)
	}
	if code := b.asLogin(bLink.Token, a.s.meID(), "GET", "/v1/internal/link/logins", nil, nil); code != 403 {
		t.Fatalf("GET link/logins with login header: %d, want 403", code)
	}
	if code := b.do("web", "GET", "/v1/internal/link/logins", nil, nil); code != 403 {
		t.Fatalf("GET link/logins with web token: %d, want 403", code)
	}

	// GET /v1/internal/nodes/{node}/logins on A lists all panel logins of B live, including SilentAlice.
	var nodeLogins []api.Login
	a.want(200, "web", "GET", "/v1/internal/nodes/"+b.s.self+"/logins", nil, &nodeLogins)
	if !slices.ContainsFunc(nodeLogins, func(l api.Login) bool { return l.App == b.s.self && l.ID == silent && l.Name == "SilentAlice" }) {
		t.Fatalf("nodes/{node}/logins missing silent login %s: %+v", silent, nodeLogins)
	}
	// Remote callers are refused.
	aLink, ok := b.s.links.ByApp(a.s.self)
	if !ok {
		t.Fatal("missing B -> A link")
	}
	if code := a.asLogin(aLink.Token, b.s.meID(), "GET", "/v1/internal/nodes/"+b.s.self+"/logins", nil, nil); code != 403 {
		t.Fatalf("remote caller GET nodes/{node}/logins: %d, want 403", code)
	}

	// When B goes offline, cached logins on A are still returned as fallback.
	if _, err := a.s.st.AddApprovedLogin(b.s.self, "cached-bob", "CachedBob", time.Now()); err != nil {
		t.Fatal(err)
	}
	b.stop()
	var fallback []api.Login
	a.want(200, "web", "GET", "/v1/internal/nodes/"+b.s.self+"/logins", nil, &fallback)
	if !slices.ContainsFunc(fallback, func(l api.Login) bool { return l.App == b.s.self && l.ID == "cached-bob" && l.Name == "CachedBob" }) {
		t.Fatalf("offline fallback missing cached login: %+v", fallback)
	}
}

func TestV1PairingNoWildcard(t *testing.T) {
	t.Parallel()
	a, b := start(t), start(t)
	var made serverlink.View
	a.want(200, "socket", "POST", "/v1/internal/serverlinks", serverlink.NewLink{Name: "Bee", URL: b.base, As: "east"}, &made)
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		var ns api.Needs
		b.want(200, "socket", "GET", "/v1/internal/needs", nil, &ns)
		if i := slices.IndexFunc(ns.Pending, func(n api.Need) bool { return n.Kind == api.NeedAppJoin && n.Name == "east" }); i >= 0 {
			b.want(200, "socket", "POST", "/v1/internal/needs/"+ns.Pending[i].ID, api.NeedAnswer{Allow: true}, nil)
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no pairing need at B")
		}
	}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if l, ok := a.s.links.Get(made.ID); ok && l.App == b.s.self && l.Token != "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("A never finished pairing")
		}
	}
	list, err := a.s.st.AccessList("link:" + made.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Users) != 0 {
		t.Fatalf("v1 pairing without Users must not auto-write wildcard: %+v", list.Users)
	}
}

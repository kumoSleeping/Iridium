package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/gate"
	serverlink "github.com/kumoSleeping/iridium/internal/link"
	"github.com/kumoSleeping/iridium/internal/route"
	"github.com/kumoSleeping/iridium/internal/satori"
	"github.com/kumoSleeping/iridium/internal/session"
	"github.com/kumoSleeping/iridium/internal/store"
	"github.com/kumoSleeping/iridium/internal/webapp"
)

// sat is a Satori method (or one of Iridium's own on /v1/) by caller k of accessWorld: the status
// and the answer into out.
func (w *accessWorld) sat(k byte, method string, body, out any) int {
	b, _ := json.Marshal(body)
	code, raw := w.do(k, "POST", "/v1/"+method, b, "")
	if out != nil {
		json.Unmarshal([]byte(raw), out)
	}
	return code
}

// get is GET path (/v1/…) by caller k: the status, the answer into out.
func (w *accessWorld) get(k byte, path string, out any) int {
	code, raw := w.do(k, "GET", path, nil, "")
	if out != nil {
		json.Unmarshal([]byte(raw), out)
	}
	return code
}

func (w *accessWorld) guestCaller() caller {
	return caller{Identity: w.l.s.webWho(w.guest, "guest")}
}

// Only managers see a login's groups in the connection list.
func TestFolderAccessInLoginList(t *testing.T) {
	t.Parallel()
	w := newAccessWorldAs(t, true)
	var apps api.Apps
	w.l.want(200, "socket", "GET", "/v1/internal/apps", nil, &apps)
	i := slices.IndexFunc(apps.Logins, func(l api.Login) bool { return l.ID == w.guest })
	if i < 0 || !slices.Equal(apps.Logins[i].Guilds, []int64{w.groupA}) {
		t.Fatal("manager cannot see assigned group")
	}
	apps = api.Apps{}
	if code := w.get('B', "/v1/internal/apps", &apps); code != 200 {
		t.Fatalf("GET apps: %d", code)
	}
	for _, l := range apps.Logins {
		if l.Guilds != nil {
			t.Error("a group member received private grants")
		}
	}
}

// A host admin may manage ordinary users across the upgrade. An admin without
// bash cannot remove another admin; a Member can, the Master excepted.
func TestAdminRemoval(t *testing.T) {
	l := start(t)
	l.want(200, "socket", "PUT", "/v1/internal/public", api.SetPublic{Origin: "https://ir.example.com"}, nil)
	admin := l.addGuest("admin")
	if err := l.s.setHostAccess(admin, store.Access{Admin: true}); err != nil {
		t.Fatal(err)
	}
	second := l.addPanel("second")
	master := l.addGuest("master")
	user := l.addGuest("member")
	remove := func(by, id string, want int) {
		t.Helper()
		if code := l.asLogin(l.s.webToken, by, "DELETE", "/v1/internal/apps/"+id, nil, nil); code != want {
			t.Fatalf("remove %s by %s: %d, want %d", id, by, code, want)
		}
	}
	remove(admin, user, 200)
	remove(admin, second, 200)
	if err := l.s.st.Keep("master", l.s.personID(master)); err != nil {
		t.Fatal(err)
	}
	third := l.addPanel("third")
	remove(admin, third, 200)
	remove(admin, master, 403)
	if code := l.asLogin(l.s.webToken, admin, "POST", "/v1/internal/invites", api.NewInvite{Login: master}, nil); code != 403 {
		t.Fatalf("issue for Master: %d", code)
	}
	if code := l.asLogin(l.s.webToken, admin, "POST", "/v1/internal/invites", api.NewInvite{Name: "ordinary"}, nil); code != 200 {
		t.Fatalf("ordinary invite: %d", code)
	}
	var slot []byte
	for _, i := range l.s.web().Invites() {
		if i.Name == "ordinary" {
			slot = i.Perms
		}
	}
	if len(slot) == 0 || readSlot(slot).Bash || readSlot(slot).Admin {
		t.Fatal("admin granted host use without bash")
	}
	bash := l.addPanel("bash")
	remove(bash, master, 403)
	if code := l.asLogin(l.s.webToken, bash, "DELETE", "/v1/internal/machines/host/access/"+url.PathEscape(l.s.personID(master)), nil, nil); code != 403 {
		t.Fatalf("Member revokes the Master's grant: %d, want 403", code)
	}
	// Member peers can remove each other; Master remains protected.
	fourth := l.addPanel("fourth")
	remove(bash, fourth, 200)
	remove(master, bash, 200)
}

// An invite says 访客模式 and folder groups of the login that takes it (a person's gives no
// channel by itself); an agent's invite is guest in the channel it was called in unless the person
// allowing it says otherwise.
func TestInviteAsGuest(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	l := w.l
	g, err := l.s.st.AddWorkspace("ga", l.work+"/ga")
	if err != nil {
		t.Fatal(err)
	}
	l.s.st.Assign(w.a, g, true)
	var inv api.Invite
	l.want(200, "socket", "POST", "/v1/internal/invites", api.NewInvite{Name: "pad", Guilds: []int64{g}}, &inv)
	l.want(400, "socket", "POST", "/v1/internal/invites", api.NewInvite{Guilds: []int64{g + 100}}, nil)
	var slot []byte
	for _, i := range l.s.web().Invites() {
		if i.Name == "pad" {
			slot = i.Perms
		}
	}
	info, err := l.s.gate().CreateWebLogin("pad")
	if err != nil {
		t.Fatal(err)
	}
	l.s.joined(webapp.Joined{Endpoint: info, Perms: slot})
	if lt := l.s.can(l.s.webWho(info.ID, ""), store.Host); lt.Bash || !slices.Equal(lt.Guilds, []int64{g}) || !l.s.entersHere(caller{Identity: l.s.webWho(info.ID, "")}, w.a) {
		t.Fatalf("the invite's 访客模式 and folder groups: %s %+v", slot, lt)
	}
	// An agent's (of a non-guest's turn: a guest's invites none), as it is called in A.
	if code := l.do("agent-in:"+w.helperA, "POST", "/v1/internal/invites", api.NewInvite{Name: "nope", Bash: true}, nil); code != 403 {
		t.Fatalf("an agent of a guest's turn asks for an invite: %d", code)
	}
	l.s.noteOrigin(caller{Identity: l.s.webWho(w.kumo, "kumo")}, w.helperA, "")
	l.s.route.Add(route.Call{Session: w.helperA, Channel: w.a, Seq: 1})
	// Of a turn of one who manages logins: at once, as that one would (kumo #235).
	var link webapp.InviteLink
	l.want(200, "agent-in:"+w.helperA, "POST", "/v1/internal/invites", api.NewInvite{Name: "pal", Bash: true}, &link)
	var got inviteSlot
	for _, i := range l.s.web().Invites() {
		if i.Name == "pal" {
			json.Unmarshal(i.Perms, &got)
		}
	}
	if link.URL == "" || !got.Bash {
		t.Fatalf("the invite: %+v %+v", link, got)
	}
}

// Member-model invites carry Harness orthogonally with Admin and Groups (reusing checkHarness and
// checkGrant), keeping an explicit empty harness [] distinct from legacy omitted nil.
func TestInviteMemberRow(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	l := w.l
	g, err := l.s.st.AddWorkspace("ga", l.work+"/ga")
	if err != nil {
		t.Fatal(err)
	}
	l.s.st.Assign(w.a, g, true)

	slotFor := func(name string) []byte {
		t.Helper()
		for _, i := range l.s.web().Invites() {
			if i.Name == name {
				return i.Perms
			}
		}
		t.Fatalf("invite %q missing", name)
		return nil
	}
	joinAs := func(name string) store.Access {
		t.Helper()
		info, err := l.s.gate().CreateWebLogin(name)
		if err != nil {
			t.Fatal(err)
		}
		l.s.joined(webapp.Joined{Endpoint: info, Perms: slotFor(name)})
		m, err := l.s.st.AccessList(store.Host)
		if err != nil {
			t.Fatal(err)
		}
		return m.Users[l.s.personID(info.ID)]
	}

	// Harness-only member restricted to group g: Bash follows Harness, All stays false.
	l.want(200, "socket", "POST", "/v1/internal/invites", map[string]any{"name": "honly", "harness": []string{"codex"}, "guilds": []int64{g}}, nil)
	if a := joinAs("honly"); a.Admin || !a.Bash || a.All || a.ShareLink || !slices.Equal(a.Guilds, []int64{g}) || !slices.Equal(a.Harness, []string{"codex"}) {
		t.Fatalf("harness invite = %+v", a)
	}

	// Explicit empty harness [] stays empty (no Bash, not ["*"]) across inviteSlot JSON round-trip.
	l.want(200, "socket", "POST", "/v1/internal/invites", map[string]any{"name": "chat", "harness": []string{}, "guilds": []int64{g}}, nil)
	if a := joinAs("chat"); a.Admin || a.Bash || a.All || a.ShareLink || !slices.Equal(a.Guilds, []int64{g}) || len(a.Harness) != 0 {
		t.Fatalf("empty harness invite = %+v", a)
	}

	// Admin scoped to group g keeps selected groups and gets ShareLink matching LocalMembers.
	l.want(200, "socket", "POST", "/v1/internal/invites", map[string]any{"name": "adm", "admin": true, "harness": []string{"*"}, "guilds": []int64{g}}, nil)
	if a := joinAs("adm"); !a.Admin || !a.Bash || a.All || !a.ShareLink || !slices.Equal(a.Guilds, []int64{g}) || !slices.Equal(a.Harness, []string{"*"}) {
		t.Fatalf("scoped admin invite = %+v", a)
	}

	// What is not said is not given; admin alone is every group and Harness.
	l.want(200, "socket", "POST", "/v1/internal/invites", map[string]any{"name": "bare"}, nil)
	if a := joinAs("bare"); a.Admin || a.Bash || a.All || len(a.Guilds) != 0 || len(a.Harness) != 0 {
		t.Fatalf("bare invite = %+v", a)
	}
	l.want(200, "socket", "POST", "/v1/internal/invites", map[string]any{"name": "boss", "admin": true}, nil)
	if a := joinAs("boss"); !a.Admin || !a.All || !slices.Equal(a.Harness, []string{"*"}) {
		t.Fatalf("admin invite = %+v", a)
	}

	// Changed before it is taken: listed so, and what the login gets.
	var inv api.Invite
	l.want(200, "socket", "POST", "/v1/internal/invites", map[string]any{"name": "later", "harness": []string{"codex"}}, &inv)
	path := "/v1/internal/invites/" + inv.ID
	l.want(200, "socket", "PATCH", path, map[string]any{"harness": []string{"claude"}, "guilds": []int64{g}}, nil)
	l.want(400, "socket", "PATCH", path, map[string]any{"harness": []string{"nope"}}, nil)
	if code := l.asLogin(l.s.webToken, w.guest, "PATCH", path, map[string]any{"admin": true}, nil); code != 403 {
		t.Fatalf("a guest changes an invite: %d", code)
	}
	var apps api.Apps
	l.want(200, "socket", "GET", "/v1/internal/apps", nil, &apps)
	i := slices.IndexFunc(apps.Invites, func(p api.PendingInvite) bool { return p.ID == inv.ID })
	if i < 0 || apps.Invites[i].Grant == nil || !slices.Equal(apps.Invites[i].Grant.Harness, []string{"claude"}) {
		t.Fatalf("listed: %+v", apps.Invites)
	}
	if a := joinAs("later"); a.Admin || a.All || !slices.Equal(a.Guilds, []int64{g}) || !slices.Equal(a.Harness, []string{"claude"}) {
		t.Fatalf("changed invite = %+v", a)
	}
	l.want(200, "socket", "DELETE", "/v1/internal/apps/"+inv.ID, nil, nil)
	l.want(404, "socket", "PATCH", path, map[string]any{"admin": true}, nil)

	// Unknown Harness kind and All + Guilds are rejected.
	l.want(400, "socket", "POST", "/v1/internal/invites", map[string]any{"name": "bad", "harness": []string{"nope"}}, nil)
	l.want(400, "socket", "POST", "/v1/internal/invites", map[string]any{"name": "both", "all": true, "harness": []string{"*"}, "guilds": []int64{g}}, nil)
}

// A guest answers the questions of a turn it started; not a tool approval, not a question
// of another's turn.
func TestGuestAnswers(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	l := w.l
	nick := l.s.ch.Name(w.helperA)
	ask := func(k byte, text string) api.Ask {
		t.Helper()
		if code := w.sat(k, "message.create", map[string]any{"channel_id": w.a, "content": "@" + nick + " " + text}, nil); code != 200 {
			t.Fatalf("said: %d", code)
		}
		for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			if st, err := l.s.m.State(w.helperA); err == nil && len(st.Asks) > 0 {
				return st.Asks[0]
			}
		}
		t.Fatal("no ask")
		return api.Ask{}
	}
	button := func(k byte, a api.Ask, option string) int {
		return w.sat(k, "internal/button", map[string]any{"id": "ask:" + w.helperA + ":" + a.RequestID, "option": option}, nil)
	}
	// A tool approval of its own turn: not its.
	a := ask('B', "please ASK")
	if code := button('B', a, "allow"); code == 200 {
		t.Fatalf("a guest approves a tool: %d", code)
	}
	if err := l.s.mayAnswerAsGuest(w.guestCaller(), w.helperA, a.RequestID); err == nil {
		t.Fatal("may approve a tool")
	}
	if code := button('H', a, "allow"); code != 200 {
		t.Fatalf("the host approves it: %d", code)
	}
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		// Its turn ended: the next words begin a turn of their own (told taken after its end).
		if st, err := l.s.m.State(w.helperA); err == nil && len(st.Asks) == 0 && st.Status == api.StatusIdle && len(st.Queue) == 0 {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the approved ask still there")
		}
	}
	// A plan of its own turn: not its either (approving it lets the agent act); told in A, where
	// one not a guest answers it.
	p := ask('B', "please PLAN")
	if p.Kind != "plan" || guestAnswers(p.Kind) {
		t.Fatalf("a plan: %+v", p)
	}
	if code := button('B', p, "approve"); code == 200 {
		t.Fatalf("a guest approves a plan: %d", code)
	}
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		var raw string
		if w.l.sat("socket", "message.list", map[string]any{"channel_id": w.a}, &raw); strings.Contains(raw, "ask:"+w.helperA+":"+p.RequestID) {
			break
		}
		if time.Now().After(end) {
			st, _ := l.s.m.State(w.helperA)
			t.Fatalf("the plan not told in A (tellIn %v, working for %q, asks %+v)", l.s.tellIn(w.helperA, w.a), l.s.workingFor(w.helperA), st.Asks)
		}
	}
	if code := button('T', p, "approve"); code != 200 {
		t.Fatalf("one not a guest in A approves it: %d", code)
	}
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		// Its turn ended: the next words begin a turn of their own (told taken after its end).
		if st, err := l.s.m.State(w.helperA); err == nil && len(st.Asks) == 0 && st.Status == api.StatusIdle && len(st.Queue) == 0 {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the approved plan still there")
		}
	}
	// A question of its own turn: its.
	q := ask('B', "please QUESTION")
	if err := l.s.mayAnswerAsGuest(w.guestCaller(), w.helperA, q.RequestID); err != nil {
		t.Fatalf("its own turn's question: %v", err)
	}
	var ns api.Needs
	w.get('B', "/v1/internal/needs", &ns)
	if len(ns.Pending) != 1 || ns.Pending[0].Kind != api.NeedAsk {
		t.Fatalf("its needs: its own turn's question: %+v", ns.Pending)
	}
	// Another speaking to the agent meanwhile: the ask stays of the turn that raised it (kept as
	// the ask is told: waited for here).
	for end := time.Now().Add(5 * time.Second); l.s.st.Kept(askOriginKey(w.helperA, q.RequestID)) == ""; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the ask's origin not kept")
		}
	}
	l.s.noteOrigin(caller{Identity: localIdentity}, w.helperA, "")
	if err := l.s.mayAnswerAsGuest(w.guestCaller(), w.helperA, q.RequestID); err != nil {
		t.Fatalf("its question, after another spoke: %v", err)
	}
	for _, b := range []string{"#0.1", "#1.0", "#submit"} {
		if code := w.sat('H', "internal/button", map[string]any{"id": "ask:" + w.helperA + ":" + q.RequestID + b}, nil); code != 200 {
			t.Fatalf("the host answers it (%s): %d", b, code)
		}
	}
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if st, err := l.s.m.State(w.helperA); err == nil && len(st.Asks) == 0 && st.Status == api.StatusIdle && len(st.Queue) == 0 {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the answered question still there")
		}
	}
	// A question of another's turn (a non-guest's): not its.
	q = ask('T', "please QUESTION")
	if err := l.s.mayAnswerAsGuest(w.guestCaller(), w.helperA, q.RequestID); err == nil {
		t.Fatal("may answer another's turn's question")
	}
	ns = api.Needs{}
	w.get('B', "/v1/internal/needs", &ns)
	if len(ns.Pending) != 0 {
		t.Fatalf("another's turn's ask in its needs: %+v", ns.Pending)
	}
}

// 公网访问 through an agent's ir (docs/public.md): an agent does what its turn's person may (kumo
// #235): of a Member's turn it reads and changes it, of a guest's turn not even reads. This
// machine's one-time link stays the host's own ir's.
func TestPublicByAgents(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	l := w.l
	in := "agent-in:" + w.helperA
	changes := []struct{ method, path string }{{"POST", "/v1/internal/public/flow"}, {"POST", "/v1/internal/public/flow/answer"}, {"POST", "/v1/internal/public/flow/retry"}, {"DELETE", "/v1/internal/public"}, {"PUT", "/v1/internal/public"}, {"POST", "/v1/internal/public/tunnel"}, {"POST", "/v1/internal/public/local"}}
	for _, who := range []string{w.guest, w.kumo} {
		l.s.noteOrigin(caller{Identity: l.s.webWho(who, "")}, w.helperA, "")
		nonGuest := who == w.kumo
		code := l.do(in, "GET", "/v1/internal/public", nil, nil)
		if nonGuest && code != 200 || !nonGuest && code != 403 {
			t.Errorf("its state read by the agent of %s's turn: %d", who, code)
		}
		for _, c := range changes {
			code := l.do(in, c.method, c.path, map[string]any{}, nil)
			if may := nonGuest && c.path != "/v1/internal/public/local"; may == (code == 403) {
				t.Errorf("%s %s by the agent of %s's turn: %d", c.method, c.path, who, code)
			}
		}
	}
}

// A guest or a Link sees the public rows it shares, in order. Adding another app or login
// to the response must not cost another enumeration of the server's session list.
func TestSharedAppsSingleScan(t *testing.T) {
	t.Parallel()
	s, _, work := setup(t)
	const room = "music"
	if err := s.ch.Create(store.Channel{ID: room}); err != nil {
		t.Fatal(err)
	}
	if err := s.ch.SetPeople(room, []string{s.loginID("catalog", "reader")}); err != nil {
		t.Fatal(err)
	}
	group, err := s.st.AddWorkspace("shared", work)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.st.Assign(room, group, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.links.Add(serverlink.Link{ID: "east", App: "peer", Token: "test"}); err != nil {
		t.Fatal(err)
	}
	if err := s.st.ChangeAccess("link:east", "peer/*", "", &store.Access{Guilds: []int64{group}}); err != nil {
		t.Fatal(err)
	}
	guest, err := s.gate().CreateWebLogin("visitor")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.setHostAccess(guest.ID, store.Access{Guilds: []int64{group}}); err != nil {
		t.Fatal(err)
	}

	host := api.App{ID: gate.HostID, Host: true}
	peer := api.App{ID: "peer", Type: linkAppType}
	computer := api.App{ID: "box", Type: api.TypeComputer, Owner: &api.AppOwner{ID: "other"}}
	catalog := api.App{ID: "catalog"}
	reader := api.Login{ID: "reader", App: catalog.ID, Name: "Reader", Online: true}
	public := api.Apps{
		Apps:   []api.App{host, {ID: "hidden"}, peer, computer, catalog},
		Logins: []api.Login{reader, {ID: "outside", App: "hidden"}},
	}

	s.m.SettleList()
	var scans atomic.Int32
	s.m.SetChannels(func(over map[string]store.Overlay) []api.Session {
		scans.Add(1)
		return s.channelRows(over)
	}, s.channelRow)
	defer s.m.SetChannels(s.channelRows, s.channelRow)

	for _, tc := range []struct {
		who  gate.Identity
		apps []api.App
	}{
		{s.identity("peer", "", ""), []api.App{host, peer, computer, catalog}},
		{s.gate().IdentityOf(guest), []api.App{host, computer, catalog}},
	} {
		want := api.Apps{Apps: tc.apps, Logins: []api.Login{reader}, Invites: []api.PendingInvite{}}
		scans.Store(0)
		got := s.sharedApps(caller{Identity: tc.who}, public)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: shared apps = %+v, want %+v", tc.who.ID(), got, want)
		}
		if n := scans.Load(); n > 1 {
			t.Errorf("%s: one apps request enumerated the session list %d times", tc.who.ID(), n)
		}
	}
}

// What a guest is shown: its channel, the people who share it, its own GitHub, no folder
// group, no agent's session, nothing of B.
func TestGuestLists(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	l := w.l
	other, err := l.s.gate().CreateWebLogin("stranger")
	if err != nil {
		t.Fatal(err)
	}
	l.s.joined(webapp.Joined{Endpoint: other, Perms: []byte(`{}`)}) // in none
	// A's people by name: not every login of this node.
	l.want(200, "socket", "PUT", "/v1/internal/channels/"+w.a+"/people", api.People{People: []string{w.l.s.personID(w.kumo), w.l.s.personID(w.guest)}}, nil)
	var page satori.List[satori.Channel]
	w.sat('B', "channel.list", map[string]any{"_data": map[string]any{"all": true}}, &page)
	page.Data = slices.DeleteFunc(page.Data, func(c satori.Channel) bool { return c.Type != satori.ChannelText })
	if len(page.Data) != 1 || page.Data[0].ID != w.a {
		t.Fatalf("channel.list: %+v", page.Data)
	}
	var gs satori.List[satori.Guild]
	w.sat('B', "guild.list", nil, &gs)
	if len(gs.Data) != 1 || gs.Data[0].ID != satori.Loose {
		t.Fatalf("guild.list: %+v", gs.Data)
	}
	var ms satori.List[satori.GuildMember]
	w.sat('B', "guild.member.list", map[string]any{"_data": map[string]any{"channel_id": w.a}}, &ms)
	for _, m := range ms.Data {
		if m.User != nil && m.User.ID == w.l.s.personID(other.ID) {
			t.Errorf("a login sharing no channel listed: %+v", m)
		}
	}
	if code := w.sat('B', "user.get", map[string]any{"user_id": w.l.s.personID(other.ID)}, nil); code != 422 {
		t.Errorf("user.get of one sharing no channel: %d", code)
	}
	if code := w.sat('B', "user.get", map[string]any{"user_id": w.l.s.personID(w.kumo)}, nil); code != 200 {
		t.Errorf("user.get of one sharing A: %d", code)
	}
	if code := w.get('B', "/v1/internal/members/"+w.l.s.personID(other.ID), nil); code != 422 {
		t.Errorf("the card of one sharing no channel: %d", code)
	}
	// A shared channel does not expose a private computer.
	if _, err := w.l.s.gate().SetOwner(w.pc.App.ID, w.kumo); err != nil {
		t.Fatal(err)
	}
	var as api.Apps
	w.get('B', "/v1/internal/apps", &as)
	for _, lg := range as.Logins {
		if lg.ID == other.ID {
			t.Errorf("GET apps lists one sharing no channel: %+v", lg)
		}
	}
	if slices.ContainsFunc(as.Apps, func(a api.App) bool { return a.ID == w.pc.App.ID }) {
		t.Error("another person's private Computer listed")
	}
	if _, err := w.l.s.gate().SetOwner(w.pc.App.ID, ""); err != nil {
		t.Fatal(err)
	}
	// A's agent: what a guest sees of it (guestView), not its record; B's not at all.
	var seen api.SessionState
	if code := w.get('B', "/v1/internal/sessions/"+w.helperA, &seen); code != 200 || seen.Cwd != "" || seen.Tail != nil || seen.Mode != "auto" || slices.Contains(seen.Modes, "bypassPermissions") {
		t.Errorf("A's agent's session: %d %+v", code, seen)
	}
	if code := w.get('B', "/v1/internal/sessions/"+w.helperB, nil); code != 422 {
		t.Errorf("B's agent's session: %d", code)
	}
	w.sat('H', "message.create", map[string]any{"channel_id": w.b, "content": "secret words"}, nil)
	var found []api.RecallHit
	w.sat('B', "internal/recall", map[string]any{"q": "secret words"}, &found)
	for _, h := range found {
		if h.Channel != w.a {
			t.Errorf("recall out of A: %+v", h)
		}
	}
	// A file link given elsewhere is not had through A; one A's agent gave is.
	f := filepath.Join(l.work, "note.txt")
	if err := os.WriteFile(f, []byte("note"), 0o600); err != nil {
		t.Fatal(err)
	}
	var elsewhere, here api.FileLink
	l.want(200, "socket", "POST", "/v1/internal/links", map[string]string{"path": atHost(f)}, &elsewhere)
	l.want(200, "agent-in:"+w.helperA, "POST", "/v1/internal/links", map[string]string{"path": atHost(f)}, &here)
	byLink := func(k byte, link api.FileLink) int {
		return w.get(k, "/v1/internal/sessions/"+w.a+"/files/"+strings.TrimPrefix(link.Link, "ir:")+"/info", nil)
	}
	if byLink('B', elsewhere) == 200 || byLink('T', elsewhere) != 200 {
		t.Error("a link given elsewhere: to the non-guest alone")
	}
	if here.Link == elsewhere.Link {
		t.Fatal("one link for both")
	}
	if code := byLink('B', here); code != 200 {
		t.Errorf("a link A's agent gave: %d", code)
	}
	// A prefix of an id it does not see is no prefix to it.
	if id, err := l.s.sessionArg(context.Background(), w.guestCaller(), w.b[:8]); err != nil || id != w.b[:8] {
		t.Errorf("B's prefix resolved for the guest: %q %v", id, err)
	}
}

// The states and drafts a guest is carried are A's alone: the list, a session's, its
// reads, who is looking; no one else's needs, no draft of an agent at work; it is not counted looking at B.
func TestGuestStream(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	s := w.l.s
	c := w.guestCaller()
	keys := []string{"list", "session:" + w.a, "session:" + w.b, "session:" + w.helperA, "session:" + w.helperB, "context:" + w.helperA, "reads:" + w.b, "viewers:" + w.b, "needs", "faces", "ats", "unread", "public", "session:nosuch"}
	// Its place in A and in B (as before it lost B), and the non-guest's in B. The words wake no
	// agent there (each woken by its maker's words): the only draft is the one for B below.
	w.wakeNone(t, w.a, w.b)
	for _, ch := range []string{w.a, w.b} {
		if code := w.sat('H', "message.create", map[string]any{"channel_id": ch, "content": "one"}, nil); code != 200 {
			t.Fatalf("said: %d", code)
		}
		s.st.SetChannelRead(ch, s.loginID(s.self, w.guest), "guest", 1)
	}
	s.st.SetChannelRead(w.b, s.loginID(s.self, w.kumo), "kumo", 1)
	s.unreadChanged()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var mu sync.Mutex
	got := map[string]string{}
	drafts := 0
	done := make(chan struct{})
	go func() {
		defer close(done)
		changes := make(chan satori.Watch, 1)
		changes <- satori.Watch{Keys: keys}
		_ = s.watchStates(ctx, c, changes, func(kind string, data []byte) error {
			mu.Lock()
			defer mu.Unlock()
			if kind == "draft" {
				drafts++
				return nil
			}
			var st api.StateEvent
			json.Unmarshal(data, &st)
			v, _ := json.Marshal(st.Value)
			if st.Ignored != "" {
				v = []byte("ignored:" + st.Ignored)
			}
			got[st.Key] = string(v)
			return nil
		})
	}()
	time.Sleep(300 * time.Millisecond)
	s.hub.Draft(w.helperA, 1, 1, "working for B")
	s.viewers.mu.Lock()
	_, looking := s.viewers.of[w.b]
	s.viewers.mu.Unlock()
	// Every key's first value, then a moment for a draft that would have come: the stream ended
	// then, not sat with for two seconds.
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		mu.Lock()
		n := len(got)
		mu.Unlock()
		if n == len(keys) {
			break
		}
	}
	time.Sleep(300 * time.Millisecond)
	cancel()
	<-done
	if looking {
		t.Error("counted looking at B")
	}
	if drafts != 0 {
		t.Errorf("%d drafts of an agent's work", drafts)
	}
	var l []api.Session
	json.Unmarshal([]byte(got["list"]), &l)
	if len(l) != 1 || l[0].ID != w.a {
		t.Errorf("list: %s", got["list"])
	}
	// A's agent: what a guest sees of it (guestView), no more.
	var agent api.SessionState
	if err := json.Unmarshal([]byte(got["session:"+w.helperA]), &agent); err != nil || agent.ID != w.helperA || agent.Cwd != "" || len(agent.Asks) != 0 {
		t.Errorf("session:%s: %s", w.helperA, got["session:"+w.helperA])
	}
	for _, k := range []string{"session:" + w.b, "session:" + w.helperB, "context:" + w.helperA, "reads:" + w.b, "session:nosuch"} {
		if got[k] != "null" {
			t.Errorf("%s: %s", k, got[k])
		}
	}
	if got["session:"+w.a] == "null" || got["session:"+w.a] == "" {
		t.Errorf("its channel's state: %q", got["session:"+w.a])
	}
	if got["needs"] != `{"pending":[]}` {
		t.Errorf("needs, none of its own: %s", got["needs"])
	}
	var u api.ChannelUnreads
	if json.Unmarshal([]byte(got["unread"]), &u); len(u) != 1 || u[w.a].End == 0 {
		t.Errorf("unread, A's alone: %s", got["unread"])
	}
	if got["public"] != "ignored:forbidden" {
		t.Errorf("public, a non-guest's: %q", got["public"])
	}
	_ = session.ErrNotFound
}

// The events a guest is sent are of A alone: what is said in B never comes; an ask its
// agent makes for B's work is not told in A.
func TestGuestEvents(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	l := w.l
	ws := l.satoriDial(http.Header{"Authorization": {"Bearer " + w.webTok}, HeaderLogin: {w.guest}, satori.HeaderPlatform: {w.l.s.self}})
	ws.send(satori.OpIdentify, satori.Identify{})
	var ready satori.Ready
	if op, err := ws.read(&ready); op != satori.OpReady || err != nil {
		t.Fatalf("READY: %d %v", op, err)
	}
	// An agent of A and of B both at work for B, asking there: told in B, not in A.
	nickB := l.s.ch.Name(w.helperB)
	l.want(200, "socket", "POST", "/v1/internal/channels/"+w.b+"/members", map[string]any{"session": w.helperA, "on": []api.Trigger{}}, nil)
	w.sat('H', "message.create", map[string]any{"channel_id": w.b, "content": "secret for B"}, nil)
	w.sat('H', "message.create", map[string]any{"channel_id": w.b, "content": "@" + l.s.ch.Name(w.helperA) + " please ASK"}, nil)
	_ = nickB
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if st, err := l.s.m.State(w.helperA); err == nil && len(st.Asks) > 0 {
			break
		}
		if time.Now().After(end) {
			t.Fatal("no ask")
		}
	}
	// "for A" wakes no agent of A (each woken by its maker's words): A's log holds the words alone.
	w.wakeNone(t, w.a)
	w.sat('H', "message.create", map[string]any{"channel_id": w.a, "content": "for A"}, nil)
	for {
		ev := ws.event(func(satori.Event) bool { return true })
		if ev.Channel != nil && ev.Channel.ID != w.a {
			t.Fatalf("an event of another channel: %+v", ev)
		}
		if ev.Message != nil && strings.Contains(ev.Message.Content, "secret") || ev.Message != nil && strings.Contains(ev.Message.Content, "ls") {
			t.Fatalf("B's words or ask in A: %+v", ev.Message)
		}
		if ev.Message != nil && strings.Contains(ev.Message.Content, "for A") {
			break
		}
	}
	var log satori.BidiList[satori.Message]
	w.sat('B', "message.list", map[string]any{"channel_id": w.a}, &log)
	for _, m := range log.Data {
		if strings.Contains(m.Content, "ls") || strings.Contains(m.Content, "secret") {
			t.Errorf("A's log tells of B's work: %+v", m)
		}
	}
}

// Only an explicit local name grants entry to one channel.
func TestPeopleAndEntry(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	l := w.l
	d := l.create(200, "socket", api.NewSession{Cwd: atHost(l.work)})
	people := func(ch string, p ...string) {
		t.Helper()
		l.want(200, "socket", "PUT", "/v1/internal/channels/"+ch+"/people", api.People{People: p}, nil)
	}
	enters := func(ch string) bool { return l.s.entersHere(w.guestCaller(), ch) }
	guest, kumo := w.l.s.personID(w.guest), w.l.s.personID(w.kumo)
	// People → entry.
	people(d, kumo)
	people(d, kumo, w.l.s.self+"/*")
	if enters(d) {
		t.Fatal("all of ir_web named: an entry")
	}
	people(d, kumo, guest)
	if !enters(d) {
		t.Fatal("named by one not a guest: no entry")
	}
	if code := w.get('B', "/v1/internal/sessions/"+d, nil); code != 200 {
		t.Fatalf("its new channel: %d", code)
	}
	people(d, kumo)
	if enters(d) {
		t.Fatal("its name taken out: still an entry")
	}
	people(d, kumo, w.kumo+"/x") // of no node here: no one, nothing
	if enters(d) {
		t.Fatal("one of no node here: an entry")
	}
	people(d, "*")
	if enters(d) {
		t.Fatal("everyone granted entry")
	}
	people(d, "*", guest)
	if !enters(d) || enters(w.b) {
		t.Fatal("an explicit mention must grant exactly its channel")
	}
}

// A login's 访客模式 changed while its page is open (kumo, 2026-12-02: made guest, not a guest again
// 16 s later, its page drew what a guest sees till reloaded): its stream goes on, each state
// sent again as 访客模式 now lets it see. The hub sends a state only as it changes, and the
// list itself did not, so the list filtered for what it was before stayed.
func TestGuestChangeOpenStream(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	s := w.l.s
	c := w.guestCaller()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var mu sync.Mutex
	got := map[string]string{}
	changes := make(chan satori.Watch, 1)
	changes <- satori.Watch{Keys: []string{"list"}}
	go s.watchStates(ctx, c, changes, func(kind string, data []byte) error {
		var st api.StateEvent
		json.Unmarshal(data, &st)
		v, _ := json.Marshal(st.Value)
		if st.Ignored != "" {
			v = []byte("ignored:" + st.Ignored)
		}
		mu.Lock()
		got[st.Key] = string(v)
		mu.Unlock()
		return nil
	})
	seen := func(what string, ok func(list []api.Session, public string) bool) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			mu.Lock()
			var l []api.Session
			json.Unmarshal([]byte(got["list"]), &l)
			public := got["public"]
			mu.Unlock()
			if ok(l, public) {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s: list %d rows, public %q", what, len(l), public)
			}
		}
	}
	has := func(l []api.Session, id string) bool {
		return slices.ContainsFunc(l, func(x api.Session) bool { return x.ID == id })
	}
	// Retaining the list across a WATCH must not retain it across access changes.
	changes <- satori.Watch{Keys: []string{"list", "public"}}
	seen("guest", func(l []api.Session, p string) bool { return len(l) == 1 && has(l, w.a) && p == "ignored:forbidden" })
	if err := s.setHostAccess(w.guest, store.Access{Admin: true, Bash: true}); err != nil {
		t.Fatal(err)
	}
	// Member via public.origin gains the full channel list and watches "public" (kumo #60).
	seen("made not a guest", func(l []api.Session, p string) bool {
		return has(l, w.b) && has(l, w.helperB) && strings.Contains(p, "origin")
	})
	if err := s.ch.SetPeople(w.a, []string{s.self + "/*"}); err != nil {
		t.Fatal(err)
	}
	if err := s.setHostAccess(w.guest, store.Access{}); err != nil {
		t.Fatal(err)
	}
	seen("guest again, no channels", func(l []api.Session, p string) bool { return len(l) == 0 && p == "ignored:forbidden" })
	w.l.nameLogin(w.a, w.guest)
	seen("given A", func(l []api.Session, p string) bool { return len(l) == 1 && has(l, w.a) })
}

// A guest given a folder group (kumo, 2026-12-02) enters each channel of its own in it,
// one made there later too, and speaks there whoever the channel's people name; not one moved
// out, nor an agent's own session in it; it sees that group and no other. The group gone, the
// grant goes with it.
func TestFolderGrants(t *testing.T) {
	t.Parallel()
	w := newAccessWorldAs(t, true)
	l := w.l
	s := l.s
	c := w.guestCaller()
	e := l.create(200, "socket", api.NewSession{Cwd: atHost(l.work)})
	sees := func(id string) bool { return w.get('B', "/v1/internal/sessions/"+id, nil) == 200 }
	listed := func(id string) bool {
		var ls []api.Session
		if code := w.get('B', "/v1/internal/sessions", &ls); code != 200 {
			t.Fatalf("guest session list: %d", code)
		}
		return slices.ContainsFunc(ls, func(x api.Session) bool { return x.ID == id })
	}
	if sees(e) || listed(e) || s.guestIn(e) {
		t.Fatal("E, in no group of its: seen")
	}
	// Made in A's group later (put there): seen, listed, spoken in though its people name only kumo.
	s.st.Assign(e, w.groupA, true)
	if !sees(e) || !listed(e) || !s.guestIn(e) {
		t.Fatal("E, put in A's group: not seen")
	}
	l.want(200, "socket", "PUT", "/v1/internal/channels/"+e+"/people", api.People{People: []string{s.personID(w.kumo)}}, nil)
	if code := w.sat('B', "message.create", map[string]any{"channel_id": e, "content": "hi"}, nil); code != 200 {
		t.Fatalf("spoken in E: %d", code)
	}
	if s.inChannel(c, e) != nil || slices.Contains(s.ch.People(e), s.personID(w.guest)) {
		t.Fatal("one of E's people by its group, worked out: not, or written in")
	}
	// An agent's own session in the group: not listed, nor seen as a channel (s.seenBy); what a
	// guest sees of an agent of A (guestView) alone.
	if st, _ := s.ss.State(w.helperA); listed(w.helperA) || s.seenBy(c, st.Session) {
		t.Fatal("A's agent's own session, in the group: seen")
	}
	// Moved out: gone; back: there.
	s.st.Assign(e, w.groupB, true)
	if sees(e) || listed(e) {
		t.Fatal("E, moved to B's group: still seen")
	}
	if code := w.sat('B', "message.create", map[string]any{"channel_id": e, "content": "hi"}, nil); code == 200 {
		t.Fatal("spoken in E out of its group")
	}
	s.st.Assign(e, w.groupA, true)
	if !sees(e) {
		t.Fatal("E, moved back: not seen")
	}
	// Its group, no other (the stream's "guilds", Satori's guild.list: guildSeen).
	if !s.guildSeen(c, api.Workspace{ID: w.groupA}) || s.guildSeen(c, api.Workspace{ID: w.groupB}) {
		t.Fatal("its folder groups: not A's alone")
	}
	// Its stream as its sidebar draws it (kumo, 2026-12-03): A's group in "guilds", E's row in
	// "list" in that group.
	filter := s.stateFilter(c)
	all, _ := json.Marshal(api.Guilds{Guilds: []api.Workspace{{ID: w.groupA}, {ID: w.groupB}}, Folders: []api.FolderMark{{Path: l.work, Pinned: true}}})
	var g api.Guilds
	if err := json.Unmarshal(filter("guilds", all), &g); err != nil || len(g.Guilds) != 1 || g.Guilds[0].ID != w.groupA || len(g.Folders) != 0 {
		t.Fatalf("its stream's guilds: %+v (%v)", g, err)
	}
	ls, _ := s.m.List(context.Background())
	raw, _ := json.Marshal(ls)
	var rows []api.Session
	json.Unmarshal(filter("list", raw), &rows)
	if i := slices.IndexFunc(rows, func(x api.Session) bool { return x.ID == e }); i < 0 || rows[i].Workspace != w.groupA {
		t.Fatalf("its stream's list: E not in A's group: %+v", rows)
	}
	// The group gone: the grant with it.
	if err := s.st.DeleteWorkspace(w.groupA, false); err != nil {
		t.Fatal(err)
	}
	if g := s.can(w.guestCaller().Identity, store.Host).Guilds; len(g) != 0 {
		t.Fatalf("a group gone, still given: %v", g)
	}
}

// Two logins of one app are two callers (gate.Identity.ID would make them one, the app): a
// question of a turn one of them began is that one's to answer, not the other's.
func TestAppLoginsAnswerApart(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	l := w.l
	now := time.Now()
	l.s.st.AddLogin(w.bot.App.ID, "side", "side", 20, now)
	l.s.st.ApproveLogin(w.bot.App.ID, "side", now)
	if code := w.sat('P', "message.create", map[string]any{"channel_id": w.a, "content": "@" + l.s.ch.Name(w.helperA) + " please QUESTION"}, nil); code != 200 {
		t.Fatalf("said: %d", code)
	}
	var q api.Ask
	for end := time.Now().Add(10 * time.Second); q.RequestID == ""; time.Sleep(20 * time.Millisecond) {
		if st, err := l.s.m.State(w.helperA); err == nil && len(st.Asks) > 0 {
			q = st.Asks[0]
		}
		if time.Now().After(end) {
			t.Fatal("no ask")
		}
	}
	main := caller{Identity: gate.Identity{App: w.bot.App.ID, Login: "main", Name: "main"}}
	side := caller{Identity: gate.Identity{App: w.bot.App.ID, Login: "side", Name: "side"}}
	if err := l.s.mayAnswerAsGuest(main, w.helperA, q.RequestID); err != nil || !l.s.answersIn(main, w.helperA) {
		t.Fatalf("the login whose turn it is: %v", err)
	}
	if err := l.s.mayAnswerAsGuest(side, w.helperA, q.RequestID); err == nil || l.s.answersIn(side, w.helperA) {
		t.Fatal("another login of the app answers it")
	}
}

func TestComputerDenialRespectsOwnerVisibility(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	w.l.want(200, "socket", "PUT", "/v1/internal/channels/"+w.a+"/people", api.People{People: []string{w.l.s.personID(w.kumo), w.l.s.personID(w.guest)}}, nil)
	s, pc := w.l.s, w.pc.App.ID
	private, err := s.gate().CreateWebLogin("hidden")
	if err != nil {
		t.Fatal(err)
	}
	for _, owner := range []string{w.kumo, private.ID} {
		if _, err := s.gate().SetOwner(pc, owner); err != nil {
			t.Fatal(err)
		}
		body, _ := json.Marshal(api.TermRun{Computer: pc, Line: "true"})
		code, raw := w.do('B', "POST", "/v1/internal/terms/run", body, "")
		if code != 403 || !strings.Contains(raw, "share") || strings.Contains(raw, private.Name) || strings.Contains(raw, private.ID) {
			t.Fatalf("denial for owner %s: %d %s", owner, code, raw)
		}
		if owner == w.kumo && !strings.Contains(raw, "kumo") {
			t.Fatalf("missing visible owner: %s", raw)
		}
	}
	if err := s.usesComputer(caller{Identity: s.noOne(), agent: true}, pc); err == nil || !strings.Contains(err.Error(), "no one's") || strings.Contains(err.Error(), unknownOrigin) {
		t.Fatalf("unknown turn: %v", err)
	}
}

// wakeNone empties the wake lists of the agents in the channels given, so a test's own words there
// wake none of them.
func (w *accessWorld) wakeNone(t *testing.T, chs ...string) {
	t.Helper()
	none := []api.Trigger{}
	for _, ch := range chs {
		ms, err := w.l.s.ch.Named(ch)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range ms {
			if m.Agent() {
				if _, err := w.l.s.ch.Change(ch, m.Member, nil, &none, nil); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
}

// A Member naming a computer that is not there (or has not said what it is yet) is refused.
func TestRightsNoSuchComputer(t *testing.T) {
	t.Parallel()
	l := start(t)
	id := l.addPanel("mem")
	if _, err := l.s.rights(caller{Identity: l.s.webWho(id, "")}, "gone"); err == nil {
		t.Fatal("rights at no computer")
	}
}

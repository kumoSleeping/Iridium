package server

import (
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/ident"
	serverlink "github.com/kumoSleeping/iridium/internal/link"
	"github.com/kumoSleeping/iridium/internal/satori"
	"github.com/kumoSleeping/iridium/internal/store"
)

func TestScriptAndCronUnifiedAccessAndUpgrade(t *testing.T) {
	t.Parallel()
	l := startIndexed(t)
	l.want(200, "socket", "PUT", "/v1/internal/public", api.SetPublic{Origin: "https://ir.example.com"}, nil)
	master := l.addGuest("master")
	admin := l.addGuest("admin")
	l.want(200, "socket", "PUT", "/v1/internal/machines/host/master", api.SetMaster{Who: l.s.personID(master)}, nil)
	if err := l.s.setHostAccess(admin, store.Access{Admin: true}); err != nil {
		t.Fatal(err)
	}

	dir := filepath.Join(l.work, "proj")
	_ = os.MkdirAll(dir, 0o755)
	var g api.Workspace
	l.want(200, "socket", "POST", "/v1/internal/guilds", api.NewGuild{Name: "proj", Path: atHost(dir)}, &g)
	ch := l.create(200, "socket", api.NewSession{Agent: api.AgentClaude, Cwd: atHost(dir), Text: "hi"})
	l.waitReply("socket", ch, "ok: hi")
	if err := l.s.st.Assign(ch, g.ID, true); err != nil {
		t.Fatal(err)
	}
	sid := l.agentOf(ch)

	// Add a script as Master -> seeded Admin row.
	l.want(200, "socket", "POST", "/v1/internal/channels/"+ch+"/scripts", api.NewScript{
		Name: "deploy",
		Run:  "echo @claude run-deploy",
		On:   []api.Trigger{{Command: "deploy"}},
	}, nil)
	scriptWho := l.s.scriptAccessID(ch, "deploy")
	list, err := l.s.st.AccessList(store.Host)
	if err != nil {
		t.Fatal(err)
	}
	if a, ok := list.Users[scriptWho]; !ok || !a.Admin || !a.Bash {
		t.Fatalf("script not seeded as Admin: ok=%t %+v", ok, a)
	}

	// Add a cron trigger on the channel agent -> seeded Admin row.
	cronTrig := api.Trigger{Cron: "0 9 * * *", Text: "morning"}
	memberID := ident.AgentOf(l.s.self, sid)
	l.want(200, "socket", "PATCH", "/v1/internal/channels/"+ch+"/members/"+url.PathEscape(memberID), api.MemberPatch{
		On: &[]api.Trigger{cronTrig},
	}, nil)
	cronWho := l.s.cronAccessID(ch, sid, cronTrig.Cron, cronTrig.Text)
	list, _ = l.s.st.AccessList(store.Host)
	if a, ok := list.Users[cronWho]; !ok || !a.Admin || !a.Bash {
		t.Fatalf("cron not seeded as Admin: ok=%t %+v", ok, a)
	}

	// Member can edit an Admin script as well as Restricted scripts (#612).
	if code := l.asLogin(l.s.webToken, admin, "PUT", grantPath(store.Host, scriptWho), api.MachineGrant{All: true}, nil); code != 200 {
		t.Fatalf("admin downgrade admin script: %d, want 200", code)
	}
	if code := l.asLogin(l.s.webToken, admin, "PUT", grantPath(store.Host, scriptWho), api.MachineGrant{Admin: true}, nil); code != 200 {
		t.Fatalf("admin promote script: %d, want 200", code)
	}
	if code := l.asLogin(l.s.webToken, master, "PUT", grantPath(store.Host, scriptWho), api.MachineGrant{Guilds: []int64{g.ID}}, nil); code != 200 {
		t.Fatalf("master downgrade script: %d", code)
	}
	x, ok, _ := l.s.st.Script(ch, "deploy")
	if !ok {
		t.Fatal("missing script")
	}
	sc, seeded := l.s.scriptActorCaller(x)
	if !seeded || sc.ID() != scriptWho || sc.Web() || l.s.nonGuest(sc) {
		t.Fatalf("downgraded script caller unexpected: seeded=%t id=%s web=%t nonGuest=%t", seeded, sc.ID(), sc.Web(), l.s.nonGuest(sc))
	}
	// Now Admin can edit the User-tier script's groups.
	if code := l.asLogin(l.s.webToken, admin, "PUT", grantPath(store.Host, scriptWho), api.MachineGrant{All: true}, nil); code != 200 {
		t.Fatalf("admin edit user-tier script: %d, want 200", code)
	}

	// cronActorOrigin resolves to the cron identity (not nil, not Web).
	co := l.s.cronActorOrigin(ch, sid, cronTrig)
	if co == nil || co.ID() != cronWho || co.Web() {
		t.Fatalf("cronActorOrigin: %+v", co)
	}

	// Actors list includes both script and cron.
	var actors api.ActorList
	if code := l.asLogin(l.s.webToken, master, "GET", "/v1/internal/actors", nil, &actors); code != 200 {
		t.Fatalf("actors: %d", code)
	}
	if !slices.ContainsFunc(actors.Scripts, func(m api.ActorInfo) bool { return m.Who == scriptWho }) {
		t.Fatalf("actors missing script: %+v", actors.Scripts)
	}
	if !slices.ContainsFunc(actors.Crons, func(m api.ActorInfo) bool { return m.Who == cronWho }) {
		t.Fatalf("actors missing cron: %+v", actors.Crons)
	}

	// Rename moves access row; delete removes it.
	newName := "release"
	l.want(200, "socket", "PATCH", "/v1/internal/channels/"+ch+"/scripts/deploy", api.ScriptPatch{Name: &newName}, nil)
	releaseWho := l.s.scriptAccessID(ch, "release")
	list, _ = l.s.st.AccessList(store.Host)
	if _, oldOK := list.Users[scriptWho]; oldOK {
		t.Fatal("old script access row left behind after rename")
	}
	if _, newOK := list.Users[releaseWho]; !newOK {
		t.Fatal("renamed script access row missing")
	}

	// upgradeActorAccess seeds an existing script missing from access table.
	if err := l.s.st.ChangeAccess(store.Host, releaseWho, "", nil); err != nil {
		t.Fatal(err)
	}
	if err := l.s.upgradeActorAccess(); err != nil {
		t.Fatal(err)
	}
	list, _ = l.s.st.AccessList(store.Host)
	if a, ok := list.Users[releaseWho]; !ok || !a.Admin {
		t.Fatalf("upgradeActorAccess did not seed script: ok=%t %+v", ok, a)
	}

	// Removing script drops access row.
	l.want(200, "socket", "DELETE", "/v1/internal/channels/"+ch+"/scripts/release", nil, nil)
	list, _ = l.s.st.AccessList(store.Host)
	if _, ok := list.Users[releaseWho]; ok {
		t.Fatal("deleted script access row left behind")
	}
}

func TestActorAccessDeleteRevokesWithoutCreatorFallback(t *testing.T) {
	t.Parallel()
	l := startIndexed(t)
	l.want(200, "socket", "PUT", "/v1/internal/public", api.SetPublic{Origin: "https://ir.example.com"}, nil)
	master := l.addGuest("master")
	l.want(200, "socket", "PUT", "/v1/internal/machines/host/master", api.SetMaster{Who: l.s.personID(master)}, nil)

	dir := filepath.Join(l.work, "proj")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	ch := l.create(200, "socket", api.NewSession{Agent: api.AgentClaude, Cwd: atHost(dir), Text: "hi"})
	l.waitReply("socket", ch, "ok: hi")
	sid := l.agentOf(ch)

	if code := l.asLogin(l.s.webToken, master, "POST", "/v1/internal/channels/"+ch+"/scripts", api.NewScript{
		Name: "deploy",
		Run:  "echo ok",
		On:   []api.Trigger{{Command: "deploy"}},
	}, nil); code != 200 {
		t.Fatalf("create script: %d", code)
	}
	scriptWho := l.s.scriptAccessID(ch, "deploy")

	cronTrig := api.Trigger{Cron: "0 9 * * *", Text: "morning", By: l.s.personID(master)}
	memberID := ident.AgentOf(l.s.self, sid)
	if code := l.asLogin(l.s.webToken, master, "PATCH", "/v1/internal/channels/"+ch+"/members/"+url.PathEscape(memberID), api.MemberPatch{
		On: &[]api.Trigger{cronTrig},
	}, nil); code != 200 {
		t.Fatalf("create cron: %d", code)
	}
	cronWho := l.s.cronAccessID(ch, sid, cronTrig.Cron, cronTrig.Text)

	if code := l.asLogin(l.s.webToken, master, "DELETE", grantPath(store.Host, scriptWho), nil, nil); code != 200 {
		t.Fatalf("delete script access: %d", code)
	}
	if code := l.asLogin(l.s.webToken, master, "DELETE", grantPath(store.Host, cronWho), nil, nil); code != 200 {
		t.Fatalf("delete cron access: %d", code)
	}

	x, ok, err := l.s.st.Script(ch, "deploy")
	if err != nil || !ok {
		t.Fatalf("load script: ok=%t err=%v", ok, err)
	}
	sc, seeded := l.s.scriptActorCaller(x)
	if seeded || sc.ID() != scriptWho || sc.Web() {
		t.Fatalf("deleted script caller unexpected: seeded=%t id=%s want=%s web=%t", seeded, sc.ID(), scriptWho, sc.Web())
	}
	if a := l.s.can(sc.Identity, store.Host); a.Admin || a.Bash || a.All || len(a.Guilds) != 0 {
		t.Fatalf("deleted script still has host access: %+v", a)
	}

	co := l.s.cronActorOrigin(ch, sid, cronTrig)
	if co == nil || co.ID() != cronWho || co.Web() {
		t.Fatalf("deleted cron origin unexpected: %+v want=%s", co, cronWho)
	}
	if a := l.s.can(*co, store.Host); a.Admin || a.Bash || a.All || len(a.Guilds) != 0 {
		t.Fatalf("deleted cron still has host access: %+v", a)
	}
}

func TestActorsCrossNodeReadOnly(t *testing.T) {
	t.Parallel()
	provider := startIndexed(t)
	client := start(t)
	pairBoth(t, provider, client)
	lid, _ := provider.s.links.Of(client.s.self)

	pubDir := filepath.Join(provider.work, "pub")
	secDir := filepath.Join(provider.work, "sec")
	_ = os.MkdirAll(pubDir, 0o755)
	_ = os.MkdirAll(secDir, 0o755)
	var pub, sec api.Workspace
	provider.want(200, "socket", "POST", "/v1/internal/guilds", api.NewGuild{Name: "pub", Path: atHost(pubDir)}, &pub)
	provider.want(200, "socket", "POST", "/v1/internal/guilds", api.NewGuild{Name: "sec", Path: atHost(secDir)}, &sec)

	var pubCh, secCh satori.Channel
	provider.wantSat(200, "socket", "channel.create", map[string]any{"data": map[string]any{"name": "pub"}, "_data": map[string]any{"cwd": atHost(pubDir)}}, &pubCh)
	provider.wantSat(200, "socket", "channel.create", map[string]any{"data": map[string]any{"name": "sec"}, "_data": map[string]any{"cwd": atHost(secDir)}}, &secCh)
	_ = provider.s.st.Assign(pubCh.ID, pub.ID, true)
	_ = provider.s.st.Assign(secCh.ID, sec.ID, true)

	provider.want(200, "socket", "POST", "/v1/internal/channels/"+pubCh.ID+"/scripts", api.NewScript{Name: "pub-job", Run: "echo SECRET_PAYLOAD", On: []api.Trigger{{Command: "p"}}}, nil)
	provider.want(200, "socket", "POST", "/v1/internal/channels/"+secCh.ID+"/scripts", api.NewScript{Name: "sec-job", Run: "echo hidden", On: []api.Trigger{{Command: "s"}}}, nil)

	bot := provider.newApp("mybot")
	provider.want(200, "socket", "PUT", "/v1/internal/apps/"+bot.App.ID+"/managed-logins", map[string]bool{"on": true}, nil)
	_, _ = provider.s.st.AddApprovedLogin(bot.App.ID, "worker", "Worker", time.Now())

	allTrue := true
	provider.want(200, "socket", "PATCH", "/v1/internal/serverlinks/"+lid, api.ServerLinkPatch{All: &allTrue}, nil)
	provider.want(200, "socket", "PUT", grantPath("link:"+lid, client.s.personID(client.s.meID())), api.MachineGrant{Admin: true}, nil)
	waitLinkGrant(t, client, client.s.meID(), provider.s.self)

	var raw string
	if code := client.do("web", "GET", "/v1/internal/actors?node="+url.QueryEscape(provider.s.self), nil, &raw); code != 200 {
		t.Fatalf("GET remote actors: %d %s", code, raw)
	}
	if !strings.Contains(raw, "pub-job") || !strings.Contains(raw, "mybot") || !strings.Contains(raw, "/worker") || !strings.Contains(raw, "sec-job") || strings.Contains(raw, "SECRET_PAYLOAD") {
		t.Fatalf("unexpected remote actors payload: %s", raw)
	}
	// Strictly read-only.
	if code := client.do("web", "PUT", "/v1/internal/actors?node="+url.QueryEscape(provider.s.self), map[string]any{}, nil); code != 405 {
		t.Fatalf("PUT actors: %d, want 405", code)
	}
	// Non-admin on client cannot view.
	guest := client.addGuest("guest")
	if code := client.asLogin(client.s.webToken, guest, "GET", "/v1/internal/actors?node="+url.QueryEscape(provider.s.self), nil, nil); code != 403 {
		t.Fatalf("guest GET remote actors: %d, want 403", code)
	}
}

func TestPairingInitialUsersList(t *testing.T) {
	t.Parallel()
	initSrv := start(t)
	peer := start(t)
	initSrv.want(200, "socket", "PUT", "/v1/internal/public", api.SetPublic{Origin: "https://init.example.com"}, nil)
	master := initSrv.addGuest("master")
	admin := initSrv.addGuest("admin")
	initSrv.want(200, "socket", "PUT", "/v1/internal/machines/host/master", api.SetMaster{Who: initSrv.s.personID(master)}, nil)
	_ = initSrv.s.setHostAccess(admin, store.Access{Admin: true})

	peerKumo := peer.addGuest("kumo")
	peerReader := peer.addGuest("reader")

	// Wildcard cannot be Admin.
	initSrv.want(403, "socket", "POST", "/v1/internal/serverlinks", serverlink.NewLink{
		Name: "Hub", URL: peer.base, As: "spoke",
		Offered: []serverlink.OfferState{{Login: "claude", Agent: api.AgentClaude}},
		Users:   []api.MachineMember{{Who: "*", Admin: true}},
	}, nil)

	// Member (with ShareLink) creates Link with initial Users including Admin (#612).
	if err := initSrv.s.st.ChangeAccess(store.Host, initSrv.s.personID(admin), "", &store.Access{Admin: true, Bash: true, Harness: []string{"*"}, ShareLink: true}); err != nil {
		t.Fatal(err)
	}
	var created serverlink.View
	if code := initSrv.asLogin(initSrv.s.webToken, admin, "POST", "/v1/internal/serverlinks", serverlink.NewLink{
		Name: "Hub", URL: peer.base, As: "spoke",
		Offered: []serverlink.OfferState{{Login: "claude", Agent: api.AgentClaude}},
		Users: []api.MachineMember{
			{Who: peerKumo, Admin: true},
			{Who: "Hub/" + peerReader, All: true},
		},
	}, &created); code != 200 {
		t.Fatalf("member initial Admin user: %d, want 200", code)
	}

	// Approve on peer as peer's confirmer (NOT listed in Users -> also gets Admin).
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		var ns api.Needs
		peer.want(200, "socket", "GET", "/v1/internal/needs", nil, &ns)
		if i := slices.IndexFunc(ns.Pending, func(n api.Need) bool { return n.Kind == api.NeedAppJoin && n.Name == "spoke" }); i >= 0 {
			peer.want(200, "socket", "POST", "/v1/internal/needs/"+ns.Pending[i].ID, api.NeedAnswer{Allow: true}, nil)
			break
		}
		if time.Now().After(end) {
			t.Fatal("no pairing need at peer")
		}
	}
	waitLinkOnline(t, initSrv, peer)

	list, err := initSrv.s.st.AccessList("link:" + created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if a := list.Users[peer.s.personID(peerKumo)]; !a.Admin || !a.Bash || !a.All {
		t.Fatalf("initial peerKumo not Admin: %+v (all=%+v)", a, list.Users)
	}
	if a := list.Users[peer.s.personID(peerReader)]; a.Admin || a.Bash || !a.All {
		t.Fatalf("initial peerReader not User(All): %+v (all=%+v)", a, list.Users)
	}

	// Verify confirmer-listed entry overrides auto-Admin without duplicating.
	lk, _ := initSrv.s.links.Get(created.ID)
	confirmer := peer.s.personID(peerReader)
	lk.Users = []api.MachineMember{{Who: confirmer, All: true}}
	if err := initSrv.s.links.InitAccess(lk, confirmer); err != nil {
		t.Fatal(err)
	}
	list, _ = initSrv.s.st.AccessList("link:" + created.ID)
	if a := list.Users[confirmer]; a.Admin || !a.All {
		t.Fatalf("confirmer listed in Users should use Users entry, not auto-Admin: %+v", a)
	}
}

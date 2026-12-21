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

func TestScriptAndCronTriggerPermissionsAndHolder(t *testing.T) {
	t.Parallel()
	l := startIndexed(t)
	l.want(200, "socket", "PUT", "/v1/internal/public", api.SetPublic{Origin: "https://ir.example.com"}, nil)
	master := l.addGuest("master")
	member := l.addGuest("member")
	visitor := l.addGuest("visitor")
	l.want(200, "socket", "PUT", "/v1/internal/machines/host/master", api.SetMaster{Who: l.s.personID(master)}, nil)

	dir := filepath.Join(l.work, "proj")
	_ = os.MkdirAll(dir, 0o755)
	var g api.Workspace
	l.want(200, "socket", "POST", "/v1/internal/guilds", api.NewGuild{Name: "proj", Path: atHost(dir)}, &g)
	if err := l.s.setHostAccess(member, store.Access{Bash: true, Guilds: []int64{g.ID}, Harness: []string{"claude"}}); err != nil {
		t.Fatal(err)
	}
	if err := l.s.setHostAccess(visitor, store.Access{Guilds: []int64{g.ID}, Harness: []string{}}); err != nil {
		t.Fatal(err)
	}

	ch := l.create(200, "socket", api.NewSession{Agent: api.AgentClaude, Cwd: atHost(dir), Text: "hi"})
	l.waitReply("socket", ch, "ok: hi")
	if err := l.s.st.Assign(ch, g.ID, true); err != nil {
		t.Fatal(err)
	}
	sid := l.agentOf(ch)

	// Add a script as master -> no static host row seeded; Owner records creator.
	if code := l.asLogin(l.s.webToken, master, "POST", "/v1/internal/channels/"+ch+"/scripts", api.NewScript{
		Name: "deploy",
		Run:  "echo ran-by-$IR_FROM",
		On:   []api.Trigger{{Command: "deploy"}},
	}, nil); code != 200 {
		t.Fatalf("create script: %d", code)
	}
	scriptWho := l.s.scriptAccessID(ch, "deploy")
	list, err := l.s.st.AccessList(store.Host)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := list.Users[scriptWho]; ok {
		t.Fatalf("script should not seed static host row: %+v", list.Users[scriptWho])
	}

	// Add a cron trigger as member -> cronActorOrigin resolves directly to member's live identity.
	cronTrig := api.Trigger{Cron: "0 9 * * *", Text: "morning", By: l.s.personID(member)}
	memberID := ident.AgentOf(l.s.self, sid)
	if code := l.asLogin(l.s.webToken, member, "PATCH", "/v1/internal/channels/"+ch+"/members/"+url.PathEscape(memberID), api.MemberPatch{
		On: &[]api.Trigger{cronTrig},
	}, nil); code != 200 {
		t.Fatalf("create cron: %d", code)
	}
	co := l.s.cronActorOrigin(ch, sid, cronTrig)
	if co == nil || co.ID() != l.s.personID(member) || !co.Web() {
		t.Fatalf("cronActorOrigin want %s, got %+v", l.s.personID(member), co)
	}

	// Actors endpoint exposes Owner for both script and cron.
	var actors api.ActorList
	if code := l.asLogin(l.s.webToken, master, "GET", "/v1/internal/actors", nil, &actors); code != 200 {
		t.Fatalf("actors: %d", code)
	}
	si := slices.IndexFunc(actors.Scripts, func(m api.ActorInfo) bool { return m.Who == scriptWho })
	if si < 0 || actors.Scripts[si].Owner == nil || actors.Scripts[si].Owner.Who != l.s.personID(master) {
		t.Fatalf("actors script owner: %+v", actors.Scripts)
	}
	if len(actors.Crons) != 1 || actors.Crons[0].Owner == nil || actors.Crons[0].Owner.Who != l.s.personID(member) {
		t.Fatalf("actors cron owner: %+v", actors.Crons)
	}

	// Pure chat visitor (no host Bash) triggering /deploy cannot execute host /bin/sh (#1007).
	if code := l.satAs(visitor, "message.create", map[string]any{"channel_id": ch, "content": "/deploy"}, nil); code != 200 {
		t.Fatalf("visitor message: %d", code)
	}
	for end := time.Now().Add(3 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		runs, _ := l.s.st.ScriptRuns(ch, "deploy", 5)
		if len(runs) > 0 {
			if runs[0].Code == 0 || !strings.Contains(runs[0].Err, "no host shell permission") {
				t.Fatalf("visitor ran host script: %+v", runs[0])
			}
			break
		}
		if time.Now().After(end) {
			t.Fatal("visitor script run not recorded")
		}
	}

	// Member with host Bash triggers /deploy -> runs under member's identity.
	if code := l.satAs(member, "message.create", map[string]any{"channel_id": ch, "content": "/deploy"}, nil); code != 200 {
		t.Fatalf("member message: %d", code)
	}
	l.waitSaid("socket", ch, "script:", "ran-by-member")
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
		Users: []api.MachineMember{{Who: "*", Admin: true}},
	}, nil)

	// Admin creates Link with initial Users including Admin (#612).
	var created serverlink.View
	if code := initSrv.asLogin(initSrv.s.webToken, admin, "POST", "/v1/internal/serverlinks", serverlink.NewLink{
		Name: "Hub", URL: peer.base, As: "spoke",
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

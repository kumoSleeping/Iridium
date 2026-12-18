package server

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/gate"
	"github.com/kumoSleeping/iridium/internal/ident"
	"github.com/kumoSleeping/iridium/internal/store"
)

func TestGitHubTurnHoldersAndCrossNode(t *testing.T) {
	t.Parallel()

	l := start(t)
	s := l.s

	alice := l.addPanel("alice")
	bob := l.addPanel("bob")
	outsider := l.addPanel("outsider")
	guest := l.addGuest("guest")
	if err := s.setHostAccess(guest, store.Access{All: true}); err != nil {
		t.Fatal(err)
	}

	bind := func(srv *Server, login, ghLogin, tok string, id int64) {
		t.Helper()
		if err := srv.st.PutGitHub(store.GitHub{Member: srv.personID(login), Login: ghLogin, ID: id}, tok); err != nil {
			t.Fatal(err)
		}
	}
	bind(s, bob, "bob-gh", "tok-bob", 2)
	bind(s, outsider, "outsider-gh", "tok-outsider", 3)
	bind(s, guest, "guest-gh", "tok-guest", 4)

	ch := l.create(200, "web", api.NewSession{Agent: api.AgentClaude, Cwd: atHost(l.work)})
	id := l.agentOf(ch)
	agent := "agent-in:" + id
	states := l.watchTurn(id)

	// 1. Unbound Member alice starts -> 204 (machine default).
	l.speakTo(alice, ch, id, "start BUSY")
	wantRunningHolders(t, states, s.personID(alice))
	l.want(204, agent, "GET", "/v1/internal/github/token", nil, nil)
	l.want(403, agent, "GET", "/v1/internal/github/token?user=@outsider-gh", nil, nil)
	l.want(422, agent, "GET", "/v1/internal/github/token?user=nobody", nil, nil)

	// 2. Bound Restricted guest interjects -> NOT added to turnHolders, still 204.
	l.speakTo(guest, ch, id, "guest chimes in")
	wantRunningHolders(t, states, s.personID(alice))
	l.want(204, agent, "GET", "/v1/internal/github/token", nil, nil)
	l.want(403, agent, "GET", "/v1/internal/github/token?user=@guest-gh", nil, nil)

	// 3. Bound Member bob interjects -> sole bound holder, auto-selected without IR_GITHUB_USER.
	l.speakTo(bob, ch, id, "bob helps")
	wantRunningHolders(t, states, s.personID(alice), s.personID(bob))
	var tok api.GitHubToken
	if l.want(200, agent, "GET", "/v1/internal/github/token", nil, &tok); tok.Token != "tok-bob" {
		t.Fatalf("sole interjector token = %+v, want tok-bob", tok)
	}
	var list api.GitHubList
	l.want(200, agent, "GET", "/v1/internal/github", nil, &list)
	if len(list.Bindings) != 1 || list.Turn != s.personID(bob) || list.Ambiguous || list.Revoked {
		t.Fatalf("list with sole bound holder = %+v", list)
	}

	// 4. Bind alice as well -> 2 bound holders -> ambiguous=true, 409 without ?user, 200 with ?user.
	bind(s, alice, "alice-gh", "tok-alice", 1)
	list = api.GitHubList{}
	l.want(200, agent, "GET", "/v1/internal/github", nil, &list)
	if len(list.Bindings) != 2 || list.Turn != "" || !list.Ambiguous || list.Revoked {
		t.Fatalf("ambiguous list = %+v", list)
	}
	var errBody api.Error
	l.want(409, agent, "GET", "/v1/internal/github/token", nil, &errBody)
	if errBody.Code != "multiple_github" || !strings.Contains(errBody.Message, "@alice-gh") || !strings.Contains(errBody.Message, "@bob-gh") {
		t.Fatalf("409 body = %+v", errBody)
	}
	if l.want(200, agent, "GET", "/v1/internal/github/token?user=@alice-gh", nil, &tok); tok.Token != "tok-alice" {
		t.Fatalf("selected alice = %+v", tok)
	}
	if l.want(200, agent, "GET", "/v1/internal/github/token?user=bob-gh", nil, &tok); tok.Token != "tok-bob" {
		t.Fatalf("selected bob = %+v", tok)
	}
	l.want(403, agent, "GET", "/v1/internal/github/token?user=@outsider-gh", nil, nil)

	// 5. turnPermLine emits the multi-GitHub notice when a new bound Member joins a bound holder.
	l.withdraw(bob, id, true, false)
	wantRunningHolders(t, states, s.personID(alice))
	if line := s.turnPermLine(id, s.webWho(bob, "bob")); !strings.Contains(line, "@alice-gh") || !strings.Contains(line, "@bob-gh") || !strings.Contains(line, "IR_GITHUB_USER") {
		t.Fatalf("turnPermLine missing multi-GitHub hint: %q", line)
	}
	if line := s.turnPermLine(id, s.webWho(alice, "alice")); line != "" {
		t.Fatalf("turnPermLine repeated for existing holder: %q", line)
	}
	// After bob revoked, alice is auto-selected and bob is 403.
	if l.want(200, agent, "GET", "/v1/internal/github/token", nil, &tok); tok.Token != "tok-alice" {
		t.Fatalf("after bob revoke = %+v, want tok-alice", tok)
	}
	l.want(403, agent, "GET", "/v1/internal/github/token?user=@bob-gh", nil, nil)

	// 6. All holders revoked -> 403 (never 204), list reports revoked=true.
	l.withdraw(alice, id, true, true)
	l.want(403, agent, "GET", "/v1/internal/github/token", nil, nil)
	list = api.GitHubList{}
	l.want(200, agent, "GET", "/v1/internal/github", nil, &list)
	if len(list.Bindings) != 0 || !list.Revoked || list.Turn != "" {
		t.Fatalf("revoked list = %+v", list)
	}

	l.want(200, "web", "POST", "/v1/internal/sessions/"+id+"/interrupt", nil, nil)
	l.idle(id)

	// 7. Cross-node 1-hop lookup: binds, local override, peerActs, unauthorized peer, RPC, and no 2-hop.
	a, b, c := start(t), start(t), start(t)
	pairNamed(t, a, b, "NodeB", "NodeA")
	pairNamed(t, b, c, "NodeC", "NodeB")
	pairNamed(t, a, c, "NodeC", "NodeA")

	aKumo := a.addPanel("kumo")
	aUnbound := a.addPanel("unbound")
	aSecret := a.addPanel("secret")
	bKumo := b.addPanel("kumo")
	cKumo := c.addPanel("kumo")
	bind(a.s, aKumo, "a-kumo-gh", "tok-a-kumo", 11)
	bind(a.s, aUnbound, "a-unbound-gh", "tok-a-unbound", 12)
	bind(a.s, aSecret, "a-secret-gh", "tok-a-secret", 13)

	// Bind a/kumo <-> b/kumo on both sides, and b/kumo <-> c/kumo on b and c (NOT a <-> c).
	putBind := func(srv *Server, hereLogin, peer, thereLogin string) {
		t.Helper()
		if err := srv.st.PutBind(store.Bind{
			Here:  srv.personID(hereLogin),
			Peer:  peer,
			There: ident.PersonOf(peer, thereLogin),
			State: store.BindBound,
		}); err != nil {
			t.Fatal(err)
		}
	}
	putBind(a.s, aKumo, b.s.self, bKumo)
	putBind(b.s, bKumo, a.s.self, aKumo)
	putBind(b.s, bKumo, c.s.self, cKumo)
	putBind(c.s, cKumo, b.s.self, bKumo)

	bCh := b.create(200, "web", api.NewSession{Agent: api.AgentClaude, Cwd: atHost(b.work)})
	bSID := b.agentOf(bCh)
	b.s.noteOrigin(caller{Identity: b.s.webWho(bKumo, "kumo")}, bSID, "")

	// b/kumo resolves a/kumo's GitHub via 1-hop binds lookup.
	if b.want(200, "agent-in:"+bSID, "GET", "/v1/internal/github/token", nil, &tok); tok.Token != "tok-a-kumo" || tok.Login != "a-kumo-gh" {
		t.Fatalf("cross-node binds lookup = %+v, want tok-a-kumo", tok)
	}
	var bList api.GitHubList
	b.want(200, "agent-in:"+bSID, "GET", "/v1/internal/github", nil, &bList)
	if len(bList.Bindings) != 1 || bList.Bindings[0].Login != "a-kumo-gh" || bList.Bindings[0].Node == "" {
		t.Fatalf("cross-node list = %+v", bList)
	}

	// Strictly 1-hop: c/kumo (bound to b/kumo, which is bound to a/kumo) does NOT hop to a.
	cCh := c.create(200, "web", api.NewSession{Agent: api.AgentClaude, Cwd: atHost(c.work)})
	cSID := c.agentOf(cCh)
	c.s.noteOrigin(caller{Identity: c.s.webWho(cKumo, "kumo")}, cSID, "")
	c.want(204, "agent-in:"+cSID, "GET", "/v1/internal/github/token", nil, nil)

	// Local binding on b takes priority over a's binding.
	bind(b.s, bKumo, "b-local-gh", "tok-b-local", 21)
	if b.want(200, "agent-in:"+bSID, "GET", "/v1/internal/github/token", nil, &tok); tok.Token != "tok-b-local" {
		t.Fatalf("local priority = %+v, want tok-b-local", tok)
	}

	// Unbound remote speaker a/unbound on b: refused before peerActs -> 503 (never silent 204 fallback, Eito #675).
	b.s.noteOrigin(caller{Identity: gate.Identity{App: a.s.self, Node: true, Login: aUnbound, Name: "unbound"}}, bSID, "")
	var lookupErr api.Error
	b.want(503, "agent-in:"+bSID, "GET", "/v1/internal/github/token", nil, &lookupErr)
	if lookupErr.Code != "github_lookup_failed" || !strings.Contains(lookupErr.Message, "refused") {
		t.Fatalf("refused peer lookup = %+v, want 503 github_lookup_failed", lookupErr)
	}
	bList = api.GitHubList{}
	b.want(200, "agent-in:"+bSID, "GET", "/v1/internal/github", nil, &bList)
	if len(bList.Warnings) == 0 || bList.Turn != "" {
		t.Fatalf("list warnings when peer refused = %+v", bList)
	}
	// With 1 local bound holder (bKumo) and 1 refused remote holder (aUnbound), unspecified returns
	// 503, while explicitly naming bKumo via ?user still succeeds.
	b.s.noteOrigin(caller{Identity: b.s.webWho(bKumo, "kumo")}, bSID, "")
	inID := "00000000-0000-4000-8000-0000000000f1"
	b.s.noteInput(bSID, inID, gate.Identity{App: a.s.self, Node: true, Login: aUnbound, Name: "unbound"})
	b.s.turns.mu.Lock()
	b.s.turns.init()
	b.s.turns.turn[bSID] = &turnOf{base: ptr(b.s.webWho(bKumo, "kumo")), inputs: []string{inID}}
	b.s.turns.mu.Unlock()
	lid, ok := b.s.linkc.Of(a.s.self)
	if !ok {
		t.Fatal("missing link to a")
	}
	if err := b.s.st.ChangeAccess("link:"+lid, ident.PersonOf(a.s.self, aUnbound), "", &store.Access{Admin: true, Bash: true, All: true}); err != nil {
		t.Fatal(err)
	}
	lookupErr = api.Error{}
	b.want(503, "agent-in:"+bSID, "GET", "/v1/internal/github/token", nil, &lookupErr)
	if lookupErr.Code != "github_lookup_failed" || !strings.Contains(lookupErr.Message, "@b-local-gh") {
		t.Fatalf("mixed local + refused lookup = %+v, want 503 listing @b-local-gh", lookupErr)
	}
	if b.want(200, "agent-in:"+bSID, "GET", "/v1/internal/github/token?user=@b-local-gh", nil, &tok); tok.Token != "tok-b-local" {
		t.Fatalf("explicit local holder while peer refused = %+v", tok)
	}
	b.s.turns.mu.Lock()
	delete(b.s.turns.turn, bSID)
	b.s.turns.mu.Unlock()

	// Offline/unreachable peer also returns 503 naming the peer (never silent 204 fallback).
	b.s.noteOrigin(caller{Identity: gate.Identity{App: "offline-peer-id", Node: true, Login: "ghost", Name: "ghost"}}, bSID, "")
	lookupErr = api.Error{}
	b.want(503, "agent-in:"+bSID, "GET", "/v1/internal/github/token", nil, &lookupErr)
	if lookupErr.Code != "github_lookup_failed" || !strings.Contains(lookupErr.Message, "offline") {
		t.Fatalf("offline peer lookup = %+v, want 503 offline", lookupErr)
	}

	b.s.noteOrigin(caller{Identity: gate.Identity{App: a.s.self, Node: true, Login: aUnbound, Name: "unbound"}}, bSID, "")
	a.s.peerActs.Store(b.s.self+"\x00"+a.s.personID(aUnbound), struct{}{})
	if b.want(200, "agent-in:"+bSID, "GET", "/v1/internal/github/token", nil, &tok); tok.Token != "tok-a-unbound" {
		t.Fatalf("peerActs lookup = %+v, want tok-a-unbound", tok)
	}

	// PeerGitHub RPC path (used for one-way links without outbound linkc): returns token for b, 403 for c.
	if res, found, status, err := a.s.lookupGitHubForPeer(b.s.self, aUnbound, true); err != nil || !found || status != 200 || res.Token != "tok-a-unbound" {
		t.Fatalf("lookupGitHubForPeer b = %+v found=%v status=%d err=%v", res, found, status, err)
	}
	if _, _, status, err := a.s.lookupGitHubForPeer(c.s.self, aUnbound, true); err == nil || status != http.StatusForbidden {
		t.Fatalf("unauthorized peer c status=%d err=%v, want 403", status, err)
	}
	if _, _, status, err := a.s.lookupGitHubForPeer(b.s.self, aSecret, true); err == nil || status != http.StatusForbidden {
		t.Fatalf("unlinked user secret status=%d err=%v, want 403", status, err)
	}
	// Non-node caller (web/agent) cannot hit /v1/internal/link/github.
	a.want(403, "web", "GET", "/v1/internal/link/github?login="+url.QueryEscape(aKumo), nil, nil)
	a.want(403, "socket", "GET", "/v1/internal/link/github?login="+url.QueryEscape(aKumo), nil, nil)

	// One-way PeerGitHub RPC when b calls a.s.far or a calls b: check c's direct Link token to a gets 403.
	if lid, ok := c.s.linkc.Of(a.s.self); ok {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/internal/link/github?login="+url.QueryEscape(aUnbound)+"&token=1", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := c.s.linkc.Send(t.Context(), lid, nil, req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("c bare link token -> a /link/github = %d, want 403", resp.StatusCode)
		}
	}
	if rm := b.s.far.Remote(a.s.self); rm.Online() {
		res, err := rm.PeerGitHub(t.Context(), aUnbound, false)
		if err != nil || res.Login != "a-unbound-gh" || res.Token != "" {
			t.Fatalf("PeerGitHub RPC without token = %+v err=%v", res, err)
		}
		res, err = rm.PeerGitHub(t.Context(), aUnbound, true)
		if err != nil || res.Token != "tok-a-unbound" {
			t.Fatalf("PeerGitHub RPC with token = %+v err=%v", res, err)
		}
	}
}

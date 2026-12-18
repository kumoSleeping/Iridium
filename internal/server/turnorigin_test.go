package server

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/gate"
	"github.com/kumoSleeping/iridium/internal/session"
	"github.com/kumoSleeping/iridium/internal/store"
)

// A turn an agent begins itself is whose input it was given last, after a restart too (kept, not
// its opener's: #1164, another Iridium's agent here became that Iridium's own).
func TestSelfBegunKept(t *testing.T) {
	t.Parallel()
	l := start(t)
	ch := l.create(200, "web", api.NewSession{Agent: api.AgentClaude, Cwd: atHost(l.work), Text: "first"}) // opened by one person
	l.waitReply("web", ch, "ok: first")
	id := l.agentOf(ch)
	other := l.s.webWho(l.addPanel("other"), "other")
	l.s.noteInput(id, "", other) // given input by another, last
	l.s.turns.mu.Lock()
	delete(l.s.turns.last, id) // as after a restart
	l.s.turns.mu.Unlock()
	if o, ok := l.s.selfBegun(id); !ok || o.App != other.App || o.Login != other.Login {
		t.Fatalf("its own turn after a restart: %+v, not %+v", o, other)
	}
}

// A turn it begins itself (a background task's end) goes on with the turn before it: whose that
// one was, not whose words only joined it (StarFreedomX, 2026-12-14), after a restart too; a turn
// another one began is that one's, and so is the one it begins itself after.
func TestSelfBegunGoesOnWithTheTurn(t *testing.T) {
	t.Parallel()
	l := start(t)
	ch := l.create(200, "web", api.NewSession{Agent: api.AgentClaude, Cwd: atHost(l.work), Text: "first"})
	l.waitReply("web", ch, "ok: first")
	id := l.agentOf(ch)
	s := l.s
	a := s.webWho(l.addPanel("alice"), "alice")
	b := s.webWho(l.addGuest("bob"), "bob")
	n := 0
	give := func(o gate.Identity) string {
		n++
		in := fmt.Sprintf("00000000-0000-4000-8000-%012d", n)
		s.noteInput(id, in, o)
		s.originNotice(session.Notice{Session: id, Kind: session.NoticeTaken, Text: in})
		return in
	}
	begin := func(input string) {
		s.originNotice(session.Notice{Session: id, Kind: session.NoticeTurnStart, Input: input})
	}
	end := func() { s.originNotice(session.Notice{Session: id, Kind: session.NoticeTurnEnd}) }
	is := func(what string, o gate.Identity, ok bool, want gate.Identity) {
		t.Helper()
		if !ok || o.App != want.App || o.Login != want.Login {
			t.Fatalf("%s: %+v %v, want %s", what, o, ok, want.Login)
		}
	}

	begin(give(a))
	give(b)
	o, ok := s.originOf(id)
	is("a's turn, b's words joining it", o, ok, a)
	end()
	o, ok = s.selfBegun(id)
	is("the turn it begins itself after", o, ok, a)
	s.turns.mu.Lock()
	delete(s.turns.last, id) // as after a restart
	s.turns.mu.Unlock()
	o, ok = s.selfBegun(id)
	is("…after a restart", o, ok, a)

	begin(give(b))
	end()
	o, ok = s.selfBegun(id)
	is("after b's own turn", o, ok, b)

	// A privileged caller's queued or rejected input must not lend its permissions
	// to background work that continues the guest's turn.
	queued := session.NewInputID()
	s.noteInput(id, queued, a)
	begin("")
	o, ok = s.actsAs(id)
	is("background turn while another input is queued", o, ok, b)
	// A credential alice uses, bob does not.
	l.want(200, "socket", "PUT", "/v1/internal/secrets/LENT", api.SetSecret{Value: "lent-fixture-value"}, nil)
	l.want(200, "socket", "PUT", grantPath("secret:LENT", a.ID()), api.MachineGrant{}, nil)
	var listed api.Secrets
	l.want(200, "agent-in:"+id, "GET", "/v1/internal/secrets", nil, &listed)
	if len(listed.Secrets) != 0 {
		t.Fatalf("a guest's turn lent another's credentials: %+v", listed.Secrets)
	}
	s.unnoteInput(queued)
	end()
	o, ok = s.selfBegun(id)
	is("after the new input is rejected", o, ok, b)
}

// Verifies Step 3b (#253, #277, #320): interjecting Members add permissions as a union, Restricted
// interjections add no permission and produce a soft-constraint line, self-revoke removes only the
// caller's own permission (others cannot revoke someone else), agents cannot call revoke, and
// revoking the last holder blocks machine access with 403 without stopping the turn.
func TestTurnPermissionUnionAndSelfRevoke(t *testing.T) {
	t.Parallel()
	l := start(t)
	ch := l.create(200, "web", api.NewSession{Agent: api.AgentClaude, Cwd: atHost(l.work), Text: "hello"})
	l.waitReply("web", ch, "ok: hello")
	sid := l.agentOf(ch)
	s := l.s

	aliceLogin := l.addPanel("alice")
	bobLogin := l.addPanel("bob")
	carolLogin := l.addPanel("carol")
	guestLogin := l.addGuest("guest")
	if err := s.setHostAccess(guestLogin, store.Access{All: true}); err != nil {
		t.Fatal(err)
	}
	alice := s.webWho(aliceLogin, "alice")
	bob := s.webWho(bobLogin, "bob")
	guest := s.webWho(guestLogin, "guest")

	take := func(o gate.Identity) string {
		in := session.NewInputID()
		s.noteInput(sid, in, o)
		s.originNotice(session.Notice{Session: sid, Kind: session.NoticeTaken, Turn: "t1", Text: in})
		return in
	}

	// 1. Guest starts a turn -> cannot touch host; alice (Member) interjects -> union grants host access.
	inG := take(guest)
	s.originNotice(session.Notice{Session: sid, Kind: session.NoticeTurnStart, Turn: "t1", Input: inG})
	agentCaller := caller{Identity: guest, agent: true, session: sid}
	if err := s.checkMachine(agentCaller, store.Host); err == nil {
		t.Fatal("guest-only turn unexpectedly allowed host access")
	}
	if line := s.turnPermLine(sid, guest); line != "" {
		t.Fatalf("expected no perm line on guest-only turn, got %q", line)
	}
	take(alice)
	holders, rev := s.turnHolderInfos(sid)
	if rev || len(holders) != 2 || holders[0].Who != guest.ID() || !holders[0].Initiator || holders[1].Who != alice.ID() {
		t.Fatalf("holders after alice interject = %+v rev=%v", holders, rev)
	}
	if err := s.checkMachine(agentCaller, store.Host); err != nil {
		t.Fatalf("turn with interjecting Member denied host access: %v", err)
	}
	// Restricted interjection line names active holders when a Member is present.
	if line := s.turnPermLine(sid, guest); !strings.Contains(line, "alice") || !strings.Contains(line, "restricted") {
		t.Fatalf("unexpected turnPermLine: %q", line)
	}
	// Bob also joins; carol (not a holder) cannot revoke anyone; agent itself gets 403.
	take(bob)
	l.want(403, "agent-in:"+sid, "DELETE", "/v1/internal/sessions/"+sid+"/turn/permission", nil, nil)
	var resp struct {
		OK          bool             `json:"ok"`
		Changed     bool             `json:"changed"`
		TurnHolders []api.TurnHolder `json:"turnHolders"`
		TurnRevoked bool             `json:"turnRevoked"`
	}
	if code := l.asLogin(s.webToken, carolLogin, "DELETE", "/v1/internal/sessions/"+sid+"/turn/permission", nil, &resp); code != 200 || resp.Changed || len(resp.TurnHolders) != 3 {
		t.Fatalf("non-holder revoke = %d %+v", code, resp)
	}
	// Alice revokes -> bob remains; bob revokes -> only guest (restricted) remains -> host denied.
	if code := l.asLogin(s.webToken, aliceLogin, "DELETE", "/v1/internal/sessions/"+sid+"/turn/permission", nil, &resp); code != 200 || !resp.Changed || len(resp.TurnHolders) != 2 || resp.TurnRevoked {
		t.Fatalf("alice revoke = %d %+v", code, resp)
	}
	if err := s.checkMachine(agentCaller, store.Host); err != nil {
		t.Fatalf("turn with bob remaining denied host access: %v", err)
	}
	if code := l.asLogin(s.webToken, bobLogin, "DELETE", "/v1/internal/sessions/"+sid+"/turn/permission", nil, &resp); code != 200 || !resp.Changed || len(resp.TurnHolders) != 1 || resp.TurnRevoked {
		t.Fatalf("bob revoke = %d %+v", code, resp)
	}
	if err := s.checkMachine(agentCaller, store.Host); err == nil {
		t.Fatal("host access remained after both Members revoked")
	}
	// Guest revokes last holder -> TurnRevoked=true, turn stays alive (not deleted), machine denied with revocation reason.
	if code := l.asLogin(s.webToken, guestLogin, "DELETE", "/v1/internal/sessions/"+sid+"/turn/permission", nil, &resp); code != 200 || !resp.Changed || len(resp.TurnHolders) != 0 || !resp.TurnRevoked {
		t.Fatalf("guest revoke = %d %+v", code, resp)
	}
	if err := s.checkMachine(agentCaller, store.Host); err == nil || !strings.Contains(err.Error(), "revoked") {
		t.Fatalf("expected revoked error, got %v", err)
	}
	s.turns.mu.Lock()
	_, stillLive := s.turns.turn[sid]
	s.turns.mu.Unlock()
	if !stillLive {
		t.Fatal("turn was dropped instead of continuing with no permission")
	}
	s.originNotice(session.Notice{Session: sid, Kind: session.NoticeTurnEnd, Turn: "t1"})

	// 2. Member starts a turn; Restricted interjection is NOT added to holders.
	inA := session.NewInputID()
	s.noteInput(sid, inA, alice)
	s.originNotice(session.Notice{Session: sid, Kind: session.NoticeTurnStart, Turn: "t2", Input: inA})
	inG2 := session.NewInputID()
	s.noteInput(sid, inG2, guest)
	s.originNotice(session.Notice{Session: sid, Kind: session.NoticeTaken, Turn: "t2", Text: inG2})
	holders, rev = s.turnHolderInfos(sid)
	if rev || len(holders) != 1 || holders[0].Who != alice.ID() {
		t.Fatalf("restricted interjection leaked into holders: %+v rev=%v", holders, rev)
	}
	// Once alice revokes, turnRevoked=true (guest was not a holder) and actsAs returns unknownOrigin.
	if code := l.asLogin(s.webToken, aliceLogin, "DELETE", "/v1/internal/sessions/"+sid+"/turn/permission", nil, &resp); code != 200 || !resp.TurnRevoked || len(resp.TurnHolders) != 0 {
		t.Fatalf("alice-only revoke = %d %+v", code, resp)
	}
	if o, ok := s.actsAs(sid); !ok || o.Login != unknownOrigin {
		t.Fatalf("actsAs after full revoke = %+v %v, want unknownOrigin", o, ok)
	}
	s.originNotice(session.Notice{Session: sid, Kind: session.NoticeTurnEnd, Turn: "t2"})
}

// Verifies Genta #359/#369 & Tsutomu #357/#361: originNow promotes an interjecting Member for
// host-level routes, turnMay evaluates disjoint computers and credentials per resource across
// active non-revoked holders (never stale request-start callers), and downgrading an interjecting
// Member pushes an updated SessionState to online watchers.
func TestTurnPermissionsDisjointResourcesAndDowngradePush(t *testing.T) {
	t.Parallel()
	boxA := startBoxNamed(t, "box-a")
	boxA.computer()
	l := boxA.l
	s := l.s
	master := l.s.meID()
	alice := l.addPanel("alice")
	bob := l.addPanel("bob")
	guest := l.addGuest("guest")
	if err := s.setHostAccess(guest, store.Access{All: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.gate().SetOwner(boxA.id, master); err != nil {
		t.Fatal(err)
	}
	if err := s.st.ChangeAccess(boxA.id, s.personID(alice), s.personID(master), &store.Access{Bash: true}); err != nil {
		t.Fatal(err)
	}
	l.want(200, "socket", "PUT", "/v1/internal/secrets/SEC_A", api.SetSecret{Value: "val-a-fixture"}, nil)
	l.want(200, "socket", "PUT", grantPath("secret:SEC_A", s.personID(alice)), api.MachineGrant{}, nil)
	l.want(200, "socket", "PUT", "/v1/internal/secrets/SEC_B", api.SetSecret{Value: "val-b-fixture"}, nil)
	l.want(200, "socket", "PUT", grantPath("secret:SEC_B", s.personID(bob)), api.MachineGrant{}, nil)

	ch := l.create(200, "web", api.NewSession{Agent: api.AgentClaude, Cwd: atHost(l.work)})
	id := l.agentOf(ch)
	states := l.watchTurn(id)
	l.speakTo(guest, ch, id, "need help BUSY")
	wantRunningHolders(t, states, s.personID(guest))
	// Non-checkMachine host route (GET /v1/internal/actors) starts 403 for Restricted initiator.
	l.want(403, "agent-in:"+id, "GET", "/v1/internal/actors", nil, nil)

	l.speakTo(alice, ch, id, "use box-a and sec-a")
	wantRunningHolders(t, states, s.personID(guest), s.personID(alice))
	// Single-path actsAs promotion lets non-checkMachine host routes see the interjecting Member,
	// while attribution (originOf, turnBy, askOriginOf, scriptCaller) stays with guest (#388).
	l.want(200, "agent-in:"+id, "GET", "/v1/internal/actors", nil, nil)
	if o, ok := s.actsAs(id); !ok || o.ID() != s.personID(alice) {
		t.Fatalf("actsAs after alice interject = %+v %v, want %s", o, ok, s.personID(alice))
	}
	if o, ok := s.originOf(id); !ok || o.ID() != s.personID(guest) {
		t.Fatalf("originOf shifted to interjector = %+v %v, want %s", o, ok, s.personID(guest))
	}
	if o, ok := s.turnBy(id, nil); !ok || o.ID() != s.personID(guest) {
		t.Fatalf("turnBy shifted to interjector = %+v %v, want %s", o, ok, s.personID(guest))
	}
	if o, ok := s.askOriginOf(id, "no-such-req"); !ok || o.ID() != s.personID(guest) {
		t.Fatalf("askOriginOf shifted to interjector = %+v %v, want %s", o, ok, s.personID(guest))
	}
	if sc := s.scriptCaller(store.Script{Changed: fmt.Sprintf(`{"session":%q}`, id)}); sc.ID() != s.personID(guest) {
		t.Fatalf("scriptCaller shifted to interjector = %+v, want %s", sc, s.personID(guest))
	}

	l.speakTo(bob, ch, id, "use sec-b too")
	wantRunningHolders(t, states, s.personID(guest), s.personID(alice), s.personID(bob))
	var listed api.Secrets
	l.want(200, "agent-in:"+id, "GET", "/v1/internal/secrets", nil, &listed)
	if len(listed.Secrets) != 2 {
		t.Fatalf("expected disjoint secrets SEC_A and SEC_B via union, got %+v", listed.Secrets)
	}
	staleAlice := caller{Identity: s.webWho(alice, "alice"), agent: true, session: id}
	if err := s.checkMachine(staleAlice, boxA.id); err != nil {
		t.Fatalf("box-a denied while alice active: %v", err)
	}

	// Alice revokes: stale request-start alice caller immediately loses box-a and SEC_A, while bob keeps SEC_B.
	l.withdraw(alice, id, true, false)
	wantRunningHolders(t, states, s.personID(guest), s.personID(bob))
	if err := s.checkMachine(staleAlice, boxA.id); err == nil {
		t.Fatal("stale alice caller unexpectedly kept box-a access after self-revoke")
	}
	l.want(200, "agent-in:"+id, "GET", "/v1/internal/secrets", nil, &listed)
	if len(listed.Secrets) != 1 || listed.Secrets[0].Name != "SEC_B" {
		t.Fatalf("expected only SEC_B after alice revoked, got %+v", listed.Secrets)
	}

	// Downgrading bob from Member to Restricted pushes updated SessionState dropping bob.
	if err := s.setHostAccess(bob, store.Access{All: true}); err != nil {
		t.Fatal(err)
	}
	wantRunningHolders(t, states, s.personID(guest))
	l.want(403, "agent-in:"+id, "GET", "/v1/internal/actors", nil, nil)

	l.want(200, "web", "POST", "/v1/internal/sessions/"+id+"/interrupt", nil, nil)
	l.idle(id)

	// When the initiator itself revokes (#397), attribution (originOf, turnBy, askOriginOf) stays
	// on the initiator, while actsAs, originFor, and GitHub follow the remaining active holders (#649).
	if err := s.setHostAccess(bob, store.Access{Admin: true, Bash: true, All: true}); err != nil {
		t.Fatal(err)
	}
	l.speakTo(alice, ch, id, "alice starts BUSY")
	wantRunningHolders(t, states, s.personID(alice))
	l.speakTo(bob, ch, id, "bob joins as member")
	wantRunningHolders(t, states, s.personID(alice), s.personID(bob))
	l.withdraw(alice, id, true, false)
	if o, ok := s.originOf(id); !ok || o.ID() != s.personID(alice) {
		t.Fatalf("originOf after initiator revoke = %+v %v, want %s", o, ok, s.personID(alice))
	}
	if o, ok := s.turnBy(id, nil); !ok || o.ID() != s.personID(alice) {
		t.Fatalf("turnBy after initiator revoke = %+v %v, want %s", o, ok, s.personID(alice))
	}
	if o, ok := s.askOriginOf(id, "no-such-req"); !ok || o.ID() != s.personID(alice) {
		t.Fatalf("askOriginOf after initiator revoke = %+v %v, want %s", o, ok, s.personID(alice))
	}
	if o, ok := s.actsAs(id); !ok || o.ID() != s.personID(bob) {
		t.Fatalf("actsAs after initiator revoke = %+v %v, want %s", o, ok, s.personID(bob))
	}
	if o := s.originFor(caller{Identity: s.webWho(bob, "bob"), agent: true, session: id}, id); o.ID() != s.personID(bob) {
		t.Fatalf("originFor after initiator revoke = %+v, want %s", o, s.personID(bob))
	}
	if err := s.st.PutGitHub(store.GitHub{Member: s.personID(alice), Login: "alice-gh", ID: 101}, "tok-alice"); err != nil {
		t.Fatal(err)
	}
	if err := s.st.PutGitHub(store.GitHub{Member: s.personID(bob), Login: "bob-gh", ID: 102}, "tok-bob"); err != nil {
		t.Fatal(err)
	}
	l.want(403, "agent-in:"+id, "GET", "/v1/internal/github/token?user=@alice-gh", nil, nil)
	var bobTok api.GitHubToken
	if l.want(200, "agent-in:"+id, "GET", "/v1/internal/github/token", nil, &bobTok); bobTok.Token != "tok-bob" {
		t.Fatalf("github token after initiator revoke = %+v, want tok-bob", bobTok)
	}
	l.withdraw(bob, id, true, true)
	l.want(403, "agent-in:"+id, "GET", "/v1/internal/github/token", nil, nil)
	if o, ok := s.originOf(id); !ok || o.ID() != s.personID(alice) {
		t.Fatalf("originOf after full revoke = %+v %v, want %s", o, ok, s.personID(alice))
	}
	if o, ok := s.turnBy(id, nil); !ok || o.ID() != s.personID(alice) {
		t.Fatalf("turnBy after full revoke = %+v %v, want %s", o, ok, s.personID(alice))
	}
	if o, ok := s.askOriginOf(id, "no-such-req"); !ok || o.ID() != s.personID(alice) {
		t.Fatalf("askOriginOf after full revoke = %+v %v, want %s", o, ok, s.personID(alice))
	}
	if o, ok := s.actsAs(id); !ok || o.Login != unknownOrigin {
		t.Fatalf("actsAs after full revoke = %+v %v, want unknownOrigin", o, ok)
	}
	// Even with a stale HostIdentity caller, originFor returns explicit noOne (never HostIdentity
	// or empty) so a downstream agent whose selfBegun is alice cannot inherit host/alice rights (#422).
	downOrigin := s.originFor(caller{Identity: gate.HostIdentity, agent: true, session: id}, id)
	if downOrigin.Host() || downOrigin.Login != unknownOrigin {
		t.Fatalf("originFor after full revoke = %+v, want non-host unknownOrigin", downOrigin)
	}
	downCh := l.create(200, "web", api.NewSession{Agent: api.AgentClaude, Cwd: atHost(l.work)})
	downID := l.agentOf(downCh)
	s.noteInput(downID, "", s.webWho(alice, "alice"))
	downIn := session.NewInputID()
	s.noteInput(downID, downIn, downOrigin)
	s.originNotice(session.Notice{Session: downID, Kind: session.NoticeTurnStart, Turn: "down-t1", Input: downIn})
	if o, ok := s.actsAs(downID); !ok || o.Host() || o.Login != unknownOrigin {
		t.Fatalf("downstream actsAs after upstream full revoke = %+v %v, want non-host unknownOrigin", o, ok)
	}
	l.turnFiles(downID, 403)
	s.originNotice(session.Notice{Session: downID, Kind: session.NoticeTurnEnd, Turn: "down-t1"})
	l.turnFiles(id, 403)
	l.want(200, "web", "POST", "/v1/internal/sessions/"+id+"/interrupt", nil, nil)
	l.idle(id)
}

// Verifies turnstate persists interjecting holders across restart, survives a re-emitted
// NoticeTurnStart for the same turn ID, and is cleared on NoticeTurnEnd.
func TestTurnStatePersistsInterjectionAndClearsOnEnd(t *testing.T) {
	t.Parallel()
	rig := newRestartRig(t)
	l, stop := rig.up()
	defer func() { stop() }()
	s := l.s
	alice := s.webWho(l.addPanel("alice"), "alice")
	guest := s.webWho(l.addGuest("guest"), "guest")
	const sid = "persist-sid"
	inG := session.NewInputID()
	inA := session.NewInputID()
	s.noteInput(sid, inG, guest)
	s.originNotice(session.Notice{Session: sid, Kind: session.NoticeTurnStart, Turn: "t1", Input: inG})
	s.noteInput(sid, inA, alice)
	s.originNotice(session.Notice{Session: sid, Kind: session.NoticeTaken, Turn: "t1", Text: inA})

	// Restart sharing the same store (no in-memory s.turns).
	stop()
	l, stop = rig.up()
	restarted := l.s
	holders, rev := restarted.turnHolderInfos(sid)
	if rev || len(holders) != 2 || holders[0].Who != guest.ID() || !holders[0].Initiator || holders[1].Who != alice.ID() {
		t.Fatalf("after restart with interjection: %+v rev=%v", holders, rev)
	}
	if o, ok := restarted.originOf(sid); !ok || o.ID() != guest.ID() {
		t.Fatalf("originOf after restart = %+v %v, want %s", o, ok, guest.ID())
	}
	if o, ok := restarted.actsAs(sid); !ok || o.ID() != alice.ID() {
		t.Fatalf("actsAs after restart = %+v %v, want %s", o, ok, alice.ID())
	}
	// Revoke after restart (when s.turns.turn[sid] is nil) and ensure re-emitted NoticeTurnStart keeps it.
	keys, _, _ := restarted.prepareTurnRevoke(sid, caller{Identity: alice})
	if !restarted.recordTurnRevoke(sid, keys) {
		t.Fatal("expected post-restart revoke to change persisted turnstate")
	}
	restarted.originNotice(session.Notice{Session: sid, Kind: session.NoticeTurnStart, Turn: "t1", Input: inG})
	holders, rev = restarted.turnHolderInfos(sid)
	if rev || len(holders) != 1 || holders[0].Who != guest.ID() {
		t.Fatalf("re-emitted NoticeTurnStart lost revocation: %+v rev=%v", holders, rev)
	}
	// Ending t1 clears turnstate so a fresh turn t2 for alice starts clean.
	restarted.originNotice(session.Notice{Session: sid, Kind: session.NoticeTurnEnd, Turn: "t1"})
	if _, has := restarted.keptTurnStateOf(sid); has {
		t.Fatal("turnstate lingered after NoticeTurnEnd")
	}
	inA2 := session.NewInputID()
	restarted.noteInput(sid, inA2, alice)
	restarted.originNotice(session.Notice{Session: sid, Kind: session.NoticeTurnStart, Turn: "t2", Input: inA2})
	holders, rev = restarted.turnHolderInfos(sid)
	if rev || len(holders) != 1 || holders[0].Who != alice.ID() {
		t.Fatalf("fresh turn t2 did not start clean: %+v rev=%v", holders, rev)
	}
}

// Verifies that when the remote execution node A is offline, B refuses the revocation request
// instead of falsely clearing the holder bar while A may still hold permissions.
func TestTurnPermissionsFarOfflineKeepsHolder(t *testing.T) {
	t.Parallel()
	rig := newRestartRig(t)
	a, stop := rig.up()
	aNode := a.s.self
	r := newFarRigAt(t, a)
	r.b.speakTo(r.kumo, r.ch, r.far, "start BUSY")
	r.waitTurn()
	wantRunningHolders(t, r.b.watchTurn(r.far), r.b.s.personID(r.kumo))
	stop()
	deadline := time.Now().Add(5 * time.Second)
	for r.b.s.far.Remote(aNode).Online() && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	code := asWeb(r.b, r.kumo, http.MethodDelete, "/v1/internal/sessions/"+r.far+"/turn/permission", nil, nil)
	if code == http.StatusOK {
		t.Fatal("expected non-200 when remote executor is offline")
	}
	holders, rev := r.b.s.turnHolderInfos(r.far)
	if rev || len(holders) != 1 || holders[0].Who != r.b.s.personID(r.kumo) {
		t.Fatalf("holder cleared despite offline executor: %+v rev=%v", holders, rev)
	}
}

//go:build linux || darwin

package server

import (
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/kumoSleeping/iridium/internal/access"
	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/cli"
	"github.com/kumoSleeping/iridium/internal/config"
	"github.com/kumoSleeping/iridium/internal/ctx/ledger"
	"github.com/kumoSleeping/iridium/internal/gate"
	"github.com/kumoSleeping/iridium/internal/satori"
	"github.com/kumoSleeping/iridium/internal/session"
	"github.com/kumoSleeping/iridium/internal/store"
	"github.com/kumoSleeping/iridium/internal/term"
)

// A runs B's agent. In a turn called by B's person, run ir on B's host
// and ask A to open a terminal. A grants Bash only to that person.
func TestNestedTurnCommand(t *testing.T) {
	if args := flag.Args(); len(args) > 0 && args[0] == "nested-ir" {
		os.Exit(cli.Main(args[1:]))
	}
	t.Parallel()
	a := start(t)
	a.s.linkOrigin = a.base
	r := newFarRigAt(t, a)
	waitFarBack(t, r)
	b := r.b
	link, _ := a.s.links.Of(b.s.self)
	grant := func(login string, bash bool) {
		t.Helper()
		a.want(200, "socket", "PUT", grantPath("link:"+link, b.s.personID(login)), api.MachineGrant{All: true, Admin: bash, Bash: bash}, nil)
	}
	grant(gate.HostID, false)
	grant(b.s.meID(), false)
	r.call(r.kumo)

	// Use the real CLI on B's socket, with no saved local login.
	line := fmt.Sprintf("unset IRIDIUM_URL DSH_IRIDIUM_URL; test \"$IRIDIUM_SOCKET\" = %q && HOME=%q %q -test.run=^%s$ -- nested-ir sh host@%s -- 'echo nested-ok'",
		b.cfg.SocketPath(), b.work, os.Args[0], t.Name(), b.s.nodeName(a.s.self))
	run := func() api.TermScreen {
		t.Helper()
		var screen api.TermScreen
		a.want(200, "agent-in:"+r.far, "POST", "/v1/internal/terms/run", api.TermRun{Computer: "host@Bravo", Line: line}, &screen)
		return screen
	}
	sc := run()
	if sc.Exit == nil || *sc.Exit != 0 || !strings.Contains(sc.Text, "nested-ok") {
		t.Fatalf("nested command as the turn login: %+v", sc)
	}
	// Keep another terminal of the same turn open across a change of turn.
	info := b.s.terms.Get(sc.Term).Info
	info.ID = b.s.terms.NewID()
	b.s.terms.Add(info, term.AgentCols, term.AgentRows)
	defer b.s.terms.Drop(info.ID)
	r.done(r.kumo)
	grant(r.kumo, false)
	r.call(r.kumo)
	defer r.done(r.kumo)
	if code := b.doWith("agent-in:"+r.far, "GET", "/v1/internal/me", nil, nil, http.Header{HeaderTerm: {info.ID}, HeaderTurn: {info.Turn}}); code != http.StatusForbidden {
		t.Errorf("previous turn's command still active: %d", code)
	}
	if sc := run(); sc.Exit == nil || *sc.Exit == 0 || !strings.Contains(sc.Text, "Member") {
		t.Fatalf("after revoking Bash: %+v", sc)
	}
}

// An agent of B's, in a turn B's own person called, runs a command line at the host of A, an
// Iridium linked with B (kumo, 2026-12-09, #4334: every host of a Link): sent on by B's link to
// A as the person's login there, A deciding as for its host; the terminal is A's, named at B
// "<A>/<id>" and read, typed into and ended by that. A person's shell there and its bytes go
// the same way. A computer at A is not opened from B.
func TestNodeHostTerm(t *testing.T) {
	t.Parallel()
	b, a := start(t), start(t)
	_, node := pairBoth(t, a, b)
	ch := b.create(200, "web", api.NewSession{Agent: api.AgentClaude, Cwd: atHost(b.work), Text: "first"})
	b.waitReply("web", ch, "ok: first")
	own := "agent-in:" + b.agentOf(ch)
	host := "host@" + b.s.nodeName(node)

	var sc api.TermScreen
	b.want(200, own, "POST", "/v1/internal/terms/run", api.TermRun{Computer: host, Cwd: a.work, Line: `echo there > ran-at-a; printf 'go on? '; read x; echo "got $x"`}, &sc)
	there, named := strings.CutPrefix(sc.Term, node+"/")
	if !named || !term.IsID(sc.Term) || !sc.Running || !strings.Contains(sc.Text, "go on?") {
		t.Fatalf("run at %s: %+v", host, sc)
	}
	if _, err := os.Stat(filepath.Join(a.work, "ran-at-a")); err != nil {
		t.Fatalf("the line did not run at A: %v", err)
	}
	at := a.s.terms.Get(there)
	if at == nil || len(b.s.terms.List()) != 0 {
		t.Fatalf("the terminal is A's: at A %v, at B %d", at != nil, len(b.s.terms.List()))
	}
	// At A it is the agent's own login of B's app there, as its words in A's channels are; no
	// session of A's.
	whose := a.s.links.List()[0].App
	if at.Session != "" || at.Opener != whose+"/agent:"+b.agentOf(ch) {
		t.Fatalf("opened at A by %q (session %q), want %s/agent:%s", at.Opener, at.Session, whose, b.agentOf(ch))
	}
	// Read, typed into, from B, by its ID there (the slash escaped, as ir sh sends it).
	id := url.PathEscape(sc.Term)
	sc = api.TermScreen{}
	b.want(200, own, "GET", "/v1/internal/terms/"+id+"/screen?now", nil, &sc)
	if sc.Term != node+"/"+there || !sc.Running {
		t.Fatalf("read from B: %+v", sc)
	}
	sc = api.TermScreen{}
	b.want(200, own, "POST", "/v1/internal/terms/"+id+"/input", api.TermType{Text: "yes", Wait: 5}, &sc)
	if sc.Refused || !strings.Contains(sc.Text, "got yes") {
		t.Fatalf("typed from B: %+v", sc)
	}
	// A linked agent has no local session but can reread the final screen.
	sc = api.TermScreen{}
	b.want(200, own, "GET", "/v1/internal/terms/"+id+"/screen?full", nil, &sc)
	if sc.Running || !strings.Contains(sc.Text, "got yes") {
		t.Fatalf("last screen from B: %+v", sc)
	}
	// Ended from B.
	b.want(200, own, "POST", "/v1/internal/terms/run", api.TermRun{Computer: host, Line: `printf 'w? '; read x`}, &sc)
	there = strings.TrimPrefix(sc.Term, node+"/")
	sc = api.TermScreen{}
	b.want(200, own, "DELETE", "/v1/internal/terms/"+url.PathEscape(node+"/"+there), nil, &sc)
	if a.s.terms.Get(there) != nil || sc.Running || sc.Term != node+"/"+there {
		t.Fatalf("ended from B: %+v", sc)
	}
	// None there: A's answer.
	var raw string
	if code := b.do(own, "GET", "/v1/internal/terms/"+url.PathEscape(node+"/t-0000")+"/screen", nil, &raw); code != 422 || !strings.Contains(raw, "no_such_terminal") {
		t.Fatalf("no such terminal: %d %s", code, raw)
	}
	// A computer at A is forwarded and resolved live by A (#295, #300): A has no "box", so 422 no_such_computer.
	if code := b.do(own, "POST", "/v1/internal/terms/run", api.TermRun{Computer: "box@" + b.s.nodeName(node), Line: "true"}, &raw); code != 422 || !strings.Contains(raw, "no_such_computer") {
		t.Fatalf("a computer at A: %d %s", code, raw)
	}
	// A person's shell at A's host, from B's page: opened there, drawn and typed into here. An
	// agent opens none, there as here.
	// The words a local agent gets for a shell here; A says the same to the agent's login, asked
	// by B's TOKEN there.
	const noShell = "an agent runs a command line (ir sh)"
	if code := b.do(own, "POST", "/v1/internal/terms", api.NewTerm{Computer: atRef("")}, &raw); code != 403 || !strings.Contains(raw, noShell) {
		t.Fatalf("an agent's shell at B: %d %s", code, raw)
	}
	if code := b.do(own, "POST", "/v1/internal/terms", api.NewTerm{Computer: host}, &raw); code != 403 || !strings.Contains(raw, noShell) {
		t.Fatalf("an agent's shell at A: %d %s", code, raw)
	}
	var tok string
	for _, x := range b.s.links.Tokens() {
		tok = x
	}
	as := http.Header{satori.HeaderPlatform: {satori.Platform}, satori.HeaderUser: {"agent:" + b.agentOf(ch)}}
	if code := a.doWith(tok, "POST", "/v1/internal/terms", api.NewTerm{}, &raw, as); code != 403 || !strings.Contains(raw, noShell) {
		t.Fatalf("an agent's login's shell, at A: %d %s", code, raw)
	}
	// What a long one says to read it all by names it as here.
	b.want(200, own, "POST", "/v1/internal/terms/run", api.TermRun{Computer: host, Line: `seq 1 1000; printf 'q? '; read x`}, &sc)
	if !strings.HasPrefix(sc.Term, node+"/") || !strings.Contains(sc.Text, "ir sh "+sc.Term+" --full") {
		t.Fatalf("its hint: %q of %s", sc.Text, sc.Term)
	}
	long := sc.Term
	// Listed at B, asked for A by itself: those the agent opened at A, by their IDs here, at A's
	// host; no one else's. B's own list has none of them, and asks A nothing.
	other := b.create(200, "web", api.NewSession{Agent: api.AgentClaude, Cwd: atHost(b.work), Text: "second"})
	b.waitReply("web", other, "ok: second")
	var ts, none, local []api.Term
	b.want(200, own, "GET", "/v1/internal/terms?node="+node, nil, &ts)
	b.want(200, "agent-in:"+b.agentOf(other), "GET", "/v1/internal/terms?node="+url.QueryEscape(b.s.nodeName(node)), nil, &none)
	if i := slices.IndexFunc(ts, func(x api.Term) bool { return x.ID == long }); i < 0 || ts[i].Computer != node || ts[i].Ended != 0 || len(none) != 0 {
		t.Fatalf("listed at B: %+v; to another agent: %+v", ts, none)
	}
	began := time.Now()
	b.want(200, own, "GET", "/v1/internal/terms", nil, &local)
	healthy := time.Since(began)
	if len(local) != 0 {
		t.Fatalf("B's own list: %+v", local)
	}
	b.want(200, own, "DELETE", "/v1/internal/terms/"+url.PathEscape(long), nil, nil)
	var sh api.Term
	b.want(200, "web", "POST", "/v1/internal/terms", api.NewTerm{Computer: host, Cwd: a.work}, &sh)
	there, named = strings.CutPrefix(sh.ID, node+"/")
	if !named || sh.Computer != node || a.s.terms.Get(there) == nil {
		t.Fatalf("a shell at A: %+v", sh)
	}
	b.want(200, "web", "DELETE", "/v1/internal/terms/"+url.PathEscape(sh.ID), nil, nil)
	// A terminal there drawn on B's page from its bytes, typed into from it.
	b.want(200, own, "POST", "/v1/internal/terms/run", api.TermRun{Computer: host, Line: `printf 'name? '; read n; echo "hi $n"`}, &sc)
	p, code := dialTerm(t, b.base, url.PathEscape(sc.Term), &websocket.DialOptions{HTTPClient: b.web})
	if code != 101 {
		t.Fatalf("its socket by B: %d", code)
	}
	p.until("name? ")
	p.typeIn("kumo\n")
	p.until("hi kumo")
	// B's guests have nothing of a link (readsShared), an agent of a guest's turn neither.
	guest, err := b.s.gate().CreateWebLogin("visitor")
	if err != nil {
		t.Fatal(err)
	}
	if err := b.s.readsShared(caller{Identity: b.s.webWho(guest.ID, ""), agent: true, session: b.agentOf(ch)}, node); !access.IsDenied(err) {
		t.Fatal("an agent of a guest's turn reads what A shares")
	}
	// A gone: B's own list as fast, waiting on nothing; A's, asked for, is not connected, A not
	// asked at all.
	a.stop()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if id, _ := b.s.linkc.Of(node); !b.s.linkc.Online(id) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("B's link to A still up")
		}
	}
	began = time.Now()
	b.want(200, own, "GET", "/v1/internal/terms", nil, &local)
	gone := time.Since(began)
	began = time.Now()
	code = b.do(own, "GET", "/v1/internal/terms?node="+node, nil, &raw)
	asked := time.Since(began)
	t.Logf("GET internal/terms at B: %v with A up, %v with A gone; ?node=A with A gone: %d in %v", healthy, gone, code, asked)
	if gone > remoteWait/3 || healthy > remoteWait/3 || code != 409 || !strings.Contains(raw, "offline") || asked > remoteWait/3 {
		t.Fatalf("with A gone: own list %v (up: %v), ?node %d %s in %v", gone, healthy, code, raw, asked)
	}
}

// B's own agent, in B's channel shared with A, woken there by A's person over the Link, runs a
// command line at A's host (kumo, 2026-12-09, #4334: every host of a Link, whoever's turn it
// is): sent on as the agent's login there, run at A.
func TestNodeHostTermTheirTurn(t *testing.T) {
	t.Parallel()
	a := start(t)
	var pc, mio string
	tok := session.IRTokenPrefix + randHex(16)
	b := startWith(t, func(s *Server, _ config.Config, _ string) {
		s.tokenFor = func(got string) (string, string, bool) { return pc, mio, got == tok && mio != "" }
	})
	machine, _, err := b.s.gate().CreateApp("pc", api.TypeComputer)
	if err != nil {
		t.Fatal(err)
	}
	pc = machine.ID
	node, room, whose := remoteRoom(t, b, a) // B's room, shared with A: node B at A, whose A at B
	var ms api.ChannelMembers
	b.want(200, "web", "POST", "/v1/internal/channels/"+room+"/members", api.NewMember{Agent: api.AgentClaude, Nick: "Mio"}, &ms)
	i := slices.IndexFunc(ms.Members, func(m api.ChannelMember) bool { return m.Shown == "Mio" })
	if i < 0 {
		t.Fatalf("members: %+v", ms.Members)
	}
	mio = ms.Members[i].Session
	// A's person speaks in B's room through the link: the agent's turn is theirs.
	a.wantSat(200, "web", "message.create", map[string]any{"channel_id": node + "/" + room, "content": "@Mio HOLD"}, nil)
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if o, ok := b.s.actsAs(mio); ok && o.App == whose && o.Login == a.s.meID() {
			break
		}
		if time.Now().After(deadline) {
			o, _ := b.s.actsAs(mio)
			t.Fatalf("the turn at B is %+v, not %s/%s", o, whose, a.s.meID())
		}
	}
	var sc api.TermScreen
	b.want(200, "agent-in:"+mio, "POST", "/v1/internal/terms/run", api.TermRun{Computer: "host@" + b.s.nodeName(whose), Cwd: a.work, Line: `echo there > ran-at-a`, Wait: 5}, &sc)
	there, named := strings.CutPrefix(sc.Term, whose+"/")
	if _, err := os.Stat(filepath.Join(a.work, "ran-at-a")); err != nil || !named {
		t.Fatalf("the line did not run at A: %v, %+v", err, sc)
	}
	if at := a.s.terms.Get(there); at == nil || at.Opener != node+"/agent:"+mio {
		t.Fatalf("at A: %+v", at)
	}
	// The same turn through B's Computer session credential can reach
	// the visitor's terminal too, with the same agent identity.
	var screen api.TermScreen
	if code := b.doWith("", "GET", "/v1/internal/terms/"+url.PathEscape(sc.Term)+"/screen?now", nil, &screen, http.Header{"Authorization": {"Bearer " + tok}}); code != 200 || screen.Term != sc.Term {
		t.Fatalf("Computer session returning to visitor: %d, terminal %q", code, screen.Term)
	}
	// A shell: none for an agent, as here.
	var raw string
	if code := b.do("agent-in:"+mio, "POST", "/v1/internal/terms", api.NewTerm{Computer: "host@" + b.s.nodeName(whose)}, &raw); code != 403 || !strings.Contains(raw, "an agent runs a command line (ir sh)") {
		t.Fatalf("its shell at A: %d %s", code, raw)
	}
}

// A command left running on a Link must wake the turn that started it.
func TestTerminalContinuationAcrossLink(t *testing.T) {
	if args := flag.Args(); len(args) > 0 && args[0] == "continuation-ir" {
		os.Exit(cli.Main(args[1:]))
	}
	b, a := start(t), start(t)
	_, node := pairBoth(t, a, b)
	ch := b.create(200, "web", api.NewSession{Agent: api.AgentClaude, Cwd: atHost(b.work), Text: "please ASK"})
	id := b.agentOf(ch)
	waitFor := func(desc string, ready func() bool) {
		t.Helper()
		deadline := time.Now().Add(15 * time.Second)
		for !ready() {
			if time.Now().After(deadline) {
				t.Fatalf("waiting for %s", desc)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	var ask *api.Ask
	waitFor("the starting turn", func() bool {
		var approvals api.Approvals
		b.want(200, "web", "GET", "/v1/internal/approvals", nil, &approvals)
		for _, pending := range approvals.Pending {
			if pending.Session == id && pending.Ask != nil && pending.Ask.Card != nil {
				ask = pending.Ask
				_, inTurn := b.s.route.WorkChannel(id)
				return inTurn
			}
		}
		return false
	})
	agent := "agent-in:" + id
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^"+t.Name()+"$", "--", "continuation-ir",
		"sh", "host@"+b.s.nodeName(node), "--wait", "1", "--", "printf 'waiting'; read answer; echo \"$answer\"")
	cmd.Env = append(os.Environ(), "IRIDIUM_URL=", "DSH_IRIDIUM_URL=", "IRIDIUM_TOKEN=", "IRIDIUM_SOCKET="+b.cfg.SocketPath(), "IRIDIUM_SESSION="+id)
	if out, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("ir sh ended with success for a running terminal: %s", out)
	} else if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 75 {
		t.Fatalf("expected exit 75: %v %s", err, out)
	}
	l, _ := b.s.st.SessionLedger(id)
	if l.Back == nil || !strings.HasPrefix(l.Back.Terminal, node+"/") || l.Back.Channel != ch {
		t.Fatal("terminal was not associated with its task")
	}
	var screen api.TermScreen
	input := l.Back.ResumeInput
	if code := b.answer("web", api.CardAnswer{Card: ask.Card.ID, Option: session.OptionAllow}); code != 200 {
		t.Fatalf("answering the agent's ask: %d", code)
	}
	waitFor("the original turn to finish", func() bool { return b.s.route.Now(id) == "" })
	if _, _, accepted := b.s.st.InputOf(input); accepted {
		t.Fatal("the terminal is still running")
	}
	path := "/v1/internal/terms/" + url.PathEscape(l.Back.Terminal)
	b.want(200, agent, "GET", path+"/screen?now", nil, &screen)
	b.want(200, agent, "POST", path+"/input", api.TermType{Text: "finished", Wait: 1}, &screen)
	waitFor("the original task to resume", func() bool {
		sessionID, state, accepted := b.s.st.InputOf(input)
		return accepted && sessionID == id && state == "sent"
	})
}

// A runs the agent and command while B owns the channel and caller. A later
// speaker in B's channel cannot take ownership of either continuation.
func TestContinuationReturnsToChannelHost(t *testing.T) {
	t.Parallel()
	box := startBoxNamed(t, "runner-box")
	a := box.l
	a.s.linkOrigin = a.base
	if err := a.s.st.Keep(serverNameKey, "Runner"); err != nil {
		t.Fatal(err)
	}
	r := newFarRigAt(t, a)
	waitFarBack(t, r)
	waitResume := func(input string) {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			sid, state, accepted := a.s.st.InputOf(input)
			if accepted && sid == r.far && state == "sent" {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("original task did not resume: input %s, executor ledger %+v", input, continuationHead(a, r.far))
			}
		}
		if c, ok := r.b.s.st.InputCall(r.far, input); !ok || c.Channel != r.ch || c.Ir != "" {
			t.Fatalf("resumed in the wrong channel: %+v", c)
		}
		if o, ok := (relayHost{a.s}).OriginOfInput(r.far, input, ""); !ok || o.App != r.b.s.self || o.Login != r.kumo {
			t.Fatalf("resumed as %+v, want the original caller from B", o)
		}
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			if r.seen(false) && a.s.route.Now(r.far) == "" {
				return
			}
			if time.Now().After(deadline) {
				t.Fatal("continued turn did not end")
			}
		}
	}
	agent := "agent-in:" + r.far
	r.call(r.kumo)
	var screen api.TermScreen
	a.want(200, agent, "POST", "/v1/internal/terms/run", api.TermRun{
		Computer: "host@Runner", Line: "printf 'waiting'; read answer; echo \"$answer\"", Wait: 1,
	}, &screen)
	back := continuationHead(a, r.far)
	if !screen.Running || back == nil || back.Ir == "" || back.Channel != r.ch || back.Terminal != screen.Term {
		t.Fatalf("running terminal was not associated with the peer channel: %+v, %+v", screen, back)
	}
	termID, input := screen.Term, back.ResumeInput
	r.done(r.other)
	if _, _, accepted := a.s.st.InputOf(input); accepted {
		t.Fatal("the terminal is still running")
	}
	path := "/v1/internal/terms/" + url.PathEscape(termID)
	a.want(200, "socket", "GET", path+"/screen?now", nil, &screen)
	a.want(200, "socket", "POST", path+"/input", api.TermType{Text: "finished", Wait: 1}, &screen)
	if screen.Refused || screen.Exit == nil || *screen.Exit != 0 || !strings.Contains(screen.Text, "finished") {
		t.Fatalf("expected the command to finish: %+v", screen)
	}
	waitResume(input)

	r.call(r.kumo)
	var pending api.Pending
	a.want(202, agent, "PUT", "/v1/internal/secrets/CONTINUATION_FIXTURE", api.SetSecret{Note: ptr("test approval")}, &pending)
	need, ok := a.s.asks.lookup(pending.Need.ID, false)
	if !ok || need.ResumeID == "" || need.GrantInput == "" {
		t.Fatal("approval was not associated with the peer task")
	}
	r.done(r.other)
	a.want(200, "socket", "POST", "/v1/internal/needs/"+need.ID, api.NeedAnswer{Allow: true, Value: "fixture-only"}, nil)
	waitResume(need.ResumeID)

	owner := a.addPanel("pc-owner")
	if _, err := a.s.gate().SetOwner(box.id, owner); err != nil {
		t.Fatal(err)
	}
	if err := a.s.st.PutBind(store.Bind{Here: a.s.personID(owner), Peer: r.b.s.self, There: r.b.s.personID(r.kumo), State: store.BindBound}); err != nil {
		t.Fatal(err)
	}
	r.call(r.kumo)
	if code, raw := r.ir("POST", "/v1/internal/terms/run", api.TermRun{Computer: "runner-box@Runner", Line: "true"}); code != 403 || !strings.Contains(raw, "no_shell") {
		t.Fatalf("expected a Computer approval at the execution node: %d %s", code, raw)
	}
	var requests api.Needs
	if code := a.asLogin(a.s.webToken, owner, "GET", "/v1/internal/needs", nil, &requests); code != 200 {
		t.Fatalf("the Computer's owner could not list approvals: %d", code)
	}
	i := slices.IndexFunc(requests.Pending, func(n api.Need) bool { return n.Kind == api.NeedComputerGrant && n.Computer == box.id })
	if i < 0 {
		t.Fatal("the Computer's owner did not receive its approval card")
	}
	card, ok := a.s.asks.lookup(requests.Pending[i].ID, false)
	if !ok || card.Session != r.far || card.GrantInput == "" {
		t.Fatal("Computer approval was not associated with the peer task")
	}
	r.done(r.other)
	delivered := make(chan string, 1)
	a.s.ss.Watch(func(n session.Notice) {
		if n.Session == r.far && n.Kind == session.NoticeTaken {
			select {
			case delivered <- n.Text:
			default:
			}
		}
	})
	if code := a.asLogin(a.s.webToken, owner, "POST", "/v1/internal/needs/"+card.ID, api.NeedAnswer{Allow: true}, nil); code != 200 {
		t.Fatalf("the Computer's owner could not approve: %d", code)
	}
	select {
	case input := <-delivered:
		waitResume(input)
	case <-time.After(10 * time.Second):
		t.Fatal("Computer approval did not reach the original channel")
	}
}

func TestCredentialButtonContinuesOriginalLinkTask(t *testing.T) {
	t.Parallel()
	a := start(t)
	a.s.linkOrigin = a.base
	r := newFarRigAt(t, a)
	waitFarBack(t, r)
	b := r.b
	event := make(chan [2]string, 1)
	saved := b.s.relay.CredentialEvent
	b.s.relay.CredentialEvent = func(name, executor, channel string) string {
		text := saved(name, executor, channel)
		select {
		case event <- [2]string{name, text}:
		default:
		}
		return text
	}

	r.call(r.kumo)
	const key = "LINK_TASK_KEY"
	const button = "<button type=\"secret\" name=\"" + key + "\">Supply the fixture key</button>"
	b.wantSat(200, "agent-in:"+r.far, "message.create", map[string]any{
		"channel_id": r.ch,
		"_data":      map[string]any{"text": "A credential is needed.\n" + button + "\n" + button},
	}, nil)
	var approvals api.Needs
	b.want(200, "web", "GET", "/v1/internal/needs", nil, &approvals)
	var card api.Need
	count := 0
	for _, n := range approvals.Pending {
		if n.Kind == api.NeedSecretSet && n.Name == key && n.Session == r.far {
			card, _ = b.s.asks.lookup(n.ID, true)
			count++
		}
	}
	if count != 1 || card.ResumeID == "" || card.Origin != b.s.personID(r.kumo) {
		t.Fatalf("expected one approval tied to the original caller, got %d: %+v", count, card)
	}
	r.done(r.other)
	if code := b.asLogin(b.s.webToken, r.other, "PUT", "/v1/internal/secrets/"+key, api.SetSecret{
		Value: "existing-fixture-key",
	}, nil); code != 200 {
		t.Fatalf("the other login could not create the credential: %d", code)
	}
	approve := func(login string) int {
		t.Helper()
		return b.asLogin(b.s.webToken, login, "POST", "/v1/internal/needs/"+card.ID, api.NeedAnswer{
			Allow: true, Value: "fixture-only-key",
		}, nil)
	}
	var visible api.Needs
	if code := b.asLogin(b.s.webToken, r.kumo, "GET", "/v1/internal/needs", nil, &visible); code != 200 ||
		slices.ContainsFunc(visible.Pending, func(n api.Need) bool { return n.ID == card.ID }) {
		t.Fatal("the card must follow the current credential's roster")
	}
	if code := approve(r.kumo); code != http.StatusForbidden {
		t.Fatalf("the original task's caller cannot replace the credential: %d", code)
	}
	if code := approve(r.other); code != 200 {
		t.Fatalf("the credential's owner could not answer the original approval: %d", code)
	}
	select {
	case got := <-event:
		if got[0] != key || !strings.Contains(got[1], "host@Bravo") || strings.Contains(got[1], "fixture-only-key") {
			t.Fatalf("credential continuation should identify its location: %v", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the native approval did not resume the task")
	}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if sid, state, ok := a.s.st.InputOf(card.ResumeID); ok && sid == r.far && state == "sent" {
			o, _ := (relayHost{a.s}).OriginOfInput(r.far, card.ResumeID, "")
			if o.App != b.s.self || o.Login != r.kumo {
				t.Fatalf("credential continuation ran as %+v", o)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the approval was not delivered to the agent")
		}
	}
}

// The linked command uses a credential shared with its original person
// through the bound account. A per-use approval still governs the command.
func TestSharedCredentialOnLinkedHost(t *testing.T) {
	if args := flag.Args(); len(args) > 0 && args[0] == "linked-credential-ir" {
		os.Exit(cli.Main(args[1:]))
	}
	t.Parallel()
	runner, origin := start(t), start(t)
	_, node := pairBoth(t, runner, origin)
	person := origin.s.meID()
	recipient := runner.addGuest("recipient")
	if err := runner.s.st.PutBind(store.Bind{
		Here: runner.s.personID(recipient), Peer: origin.s.self,
		There: origin.s.personID(person), State: store.BindBound,
	}); err != nil {
		t.Fatal(err)
	}
	const key = "SHARED_LINK_KEY"
	const path = "/v1/internal/secrets/" + key
	runner.want(200, "web", "PUT", path, api.SetSecret{Value: "fixture-link-secret"}, nil)
	runner.want(200, "socket", "PUT", grantPath(store.SecretMachine(key), runner.s.personID(recipient)), api.MachineGrant{}, nil)
	ch := origin.create(200, "web", api.NewSession{Agent: api.AgentClaude, Cwd: atHost(origin.work), Text: "first"})
	origin.waitReply("web", ch, "ok: first")
	id := origin.agentOf(ch)
	origin.send("web", ch, api.Send{Text: "HOLD"})
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if c, ok := origin.s.route.WorkChannel(id); ok && c.Turn != "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the source turn did not start")
		}
	}

	ir := fmt.Sprintf("%q -test.run=^%s$ -- linked-credential-ir", os.Args[0], t.Name())
	line := fmt.Sprintf("unset IRIDIUM_URL DSH_IRIDIUM_URL IRIDIUM_TOKEN; %s api GET internal/me --pick app,login && %s run --secret %s -- sh -c 'test -n \"$%s\" && printf credential-used'", ir, ir, key, key)
	run := func() api.TermScreen {
		t.Helper()
		var sc api.TermScreen
		origin.want(200, "agent-in:"+id, "POST", "/v1/internal/terms/run", api.TermRun{
			Computer: "host@" + origin.s.nodeName(node), Line: line, Wait: 2,
		}, &sc)
		return sc
	}
	waitExit := func(terminal string) api.TermScreen {
		t.Helper()
		path := "/v1/internal/terms/" + url.PathEscape(terminal) + "/screen?full"
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			var sc api.TermScreen
			origin.want(200, "agent-in:"+id, "GET", path, nil, &sc)
			if sc.Exit != nil && !sc.Running {
				return sc
			}
			if time.Now().After(deadline) {
				t.Fatalf("command did not finish: %+v", sc)
			}
		}
	}
	sc := waitExit(run().Term)
	if *sc.Exit != 0 || !strings.Contains(sc.Text, origin.s.self) ||
		!strings.Contains(sc.Text, person) || !strings.Contains(sc.Text, "credential-used") ||
		strings.Contains(sc.Text, "fixture-link-secret") {
		t.Fatalf("expected shared credential execution as the Link caller: %+v", sc)
	}

	runner.want(200, "web", "PUT", path, api.SetSecret{Always: ptr(true)}, nil)
	sc = run()
	if !sc.Running {
		t.Fatalf("command did not wait for the required approval: %+v", sc)
	}
	_, localTerm, ok := strings.Cut(sc.Term, "/")
	if !ok {
		t.Fatalf("expected a Link terminal: %q", sc.Term)
	}
	local := runner.s.terms.Get(localTerm)
	if local == nil {
		t.Fatal("the live command is missing from the credential host")
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/internal/needs", runner.s.listNeeds)
	mux.HandleFunc("/v1/internal/bot-work", runner.s.botWorkList)
	mux.HandleFunc("/check-command-context", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	socket := runner.s.socketHandler(mux)
	check := func(path, proof string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set(HeaderTerm, local.ID)
		req.Header.Set(HeaderSession, id)
		req.Header.Set(HeaderTurn, proof)
		out := httptest.NewRecorder()
		socket.ServeHTTP(out, req)
		if out.Code != http.StatusForbidden {
			t.Fatalf("command access to %s: HTTP %d, want 403", path, out.Code)
		}
	}
	check("/v1/internal/needs", local.Turn)
	check("/v1/internal/bot-work", local.Turn)
	check("/check-command-context", "")
	var needID string
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		var approvals api.Needs
		runner.want(200, "web", "GET", "/v1/internal/needs", nil, &approvals)
		for _, n := range approvals.Pending {
			if n.Kind == api.NeedSecretUse && n.Session == id && n.Origin == origin.s.personID(person) {
				needID = n.ID
				break
			}
		}
		if needID != "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no credential-use card for the Link caller")
		}
	}
	origin.send("web", ch, api.Send{Text: "done"})
	origin.waitReply("web", ch, "ok: done")
	runner.want(200, "web", "POST", "/v1/internal/needs/"+needID, api.NeedAnswer{Allow: true}, nil)
	sc = waitExit(sc.Term)
	if *sc.Exit != 0 || !strings.Contains(sc.Text, "credential-used") {
		t.Fatalf("the approved command did not finish: %+v", sc)
	}
}

// One real approval belongs to the command that is waiting for it. The
// original task is resumed by that terminal's completion.
func TestWaitingCredentialCommandKeepsCaller(t *testing.T) {
	if args := flag.Args(); len(args) > 0 && args[0] == "waiting-credential-ir" {
		os.Exit(cli.Main(args[1:]))
	}
	t.Parallel()
	l := start(t)
	l.want(200, "web", "PUT", "/v1/internal/secrets/AWAITED_KEY", api.SetSecret{Value: "local-fixture", Always: ptr(true)}, nil)
	ch := l.create(200, "web", api.NewSession{Agent: api.AgentClaude, Cwd: atHost(l.work), Text: "first", Nick: "key-runner"})
	l.waitReply("web", ch, "ok: first")
	id := l.agentOf(ch)
	l.send("web", ch, api.Send{Text: "HOLD"})
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if call, ok := l.s.route.WorkChannel(id); ok && call.Turn != "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the source turn did not start")
		}
	}

	if raw := l.wantRaw(http.StatusForbidden, "agent-in:"+id, "GET", "/v1/internal/needs", nil); !strings.Contains(raw, "agent key-runner in a turn") {
		t.Fatalf("the refusal does not use the channel nickname: %s", raw)
	}
	line := fmt.Sprintf("%q -test.run=^%s$ -- waiting-credential-ir run --secret AWAITED_KEY -- sh -c 'test -n \"$AWAITED_KEY\" && printf approval-used'",
		os.Args[0], t.Name())
	var screen api.TermScreen
	l.want(200, "agent-in:"+id, "POST", "/v1/internal/terms/run", api.TermRun{Computer: atRef(""), Line: line, Wait: 1}, &screen)
	back := continuationHead(l, id)
	if !screen.Running || back == nil || back.Terminal != screen.Term {
		t.Fatalf("command was not tracked while it waited: %+v", screen)
	}
	var approvals api.Needs
	l.want(200, "web", "GET", "/v1/internal/needs", nil, &approvals)
	idx := slices.IndexFunc(approvals.Pending, func(n api.Need) bool {
		return n.Kind == api.NeedSecretUse && n.Session == id && n.Origin == l.s.personID(l.s.meID())
	})
	if idx < 0 {
		t.Fatal("the command did not raise a credential-use card")
	}
	n, _ := l.s.asks.lookup(approvals.Pending[idx].ID, true)
	if n.CommandTerm != screen.Term || n.ResumeID != "" || n.GrantInput != back.Input {
		t.Fatalf("the approval is not tied to the waiting command: %+v", n)
	}

	l.send("web", ch, api.Send{Text: "done"})
	l.waitReply("web", ch, "ok: done")
	for deadline := time.Now().Add(10 * time.Second); l.s.route.Now(id) != ""; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the source turn did not end")
		}
	}
	l.want(200, "web", "POST", "/v1/internal/needs/"+n.ID, api.NeedAnswer{Allow: true}, nil)
	terminal := "/v1/internal/terms/" + screen.Term + "/screen?full"
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		var sc api.TermScreen
		l.want(200, "web", "GET", terminal, nil, &sc)
		if sc.Exit != nil && !sc.Running {
			if *sc.Exit != 0 || !strings.Contains(sc.Text, "approval-used") {
				t.Fatalf("the awaiting command lost its caller: %+v", sc)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the approved terminal did not exit")
		}
	}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if sid, state, ok := l.s.st.InputOf(back.ResumeInput); ok && sid == id && state == "sent" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("terminal completion did not resume the original task")
		}
	}
}

func continuationHead(l *live, id string) *ledger.Back {
	s, _ := l.s.st.SessionLedger(id)
	return s.Back
}

// The executor already has the channel host's Link token even when the
// channel host has not connected a reciprocal Link.
func TestApprovalContinuationOnOneWayLink(t *testing.T) {
	t.Parallel()
	r := newFarRig(t)
	r.call(r.kumo)
	var pending api.Pending
	r.a.want(202, "agent-in:"+r.far, "PUT", "/v1/internal/secrets/ONE_WAY_FIXTURE", api.SetSecret{}, &pending)
	need, ok := r.a.s.asks.lookup(pending.Need.ID, false)
	if !ok || need.ResumeID == "" {
		t.Fatal("approval was not associated with its task")
	}
	r.done(r.other)
	r.a.want(200, "socket", "POST", "/v1/internal/needs/"+need.ID, api.NeedAnswer{}, nil)
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if id, state, ok := r.a.s.st.InputOf(need.ResumeID); ok && id == r.far && state == "sent" {
			if call, ok := r.b.s.st.InputCall(id, need.ResumeID); !ok || call.Channel != r.ch {
				t.Fatalf("resumed in the wrong channel: %+v", call)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("approval did not reach the channel through the existing Link")
		}
	}
}

// A human Link ir sh terminal on node 2 preserves <node1>/<person> identity for nested ir calls
// and 3-node hops (node1 -> otae -> sov8), and an agent 3-node turn reaches sov8 while refusing
// a 4th node.
func Test3HopLinkSh(t *testing.T) {
	if args := flag.Args(); len(args) > 0 && args[0] == "three-hop-ir" {
		os.Exit(cli.Main(args[1:]))
	}
	t.Parallel()
	kumoNode, otae, sov8, fourth := start(t), start(t), start(t), start(t)
	_, otaeAppAtKumo := pairBoth(t, otae, kumoNode)
	_, sov8AppAtOtae := pairBoth(t, sov8, otae)
	_, fourthAppAtSov8 := pairBoth(t, fourth, sov8)
	otaeLinkAtSov8, _ := sov8.s.links.Of(otae.s.self)
	sov8LinkAtFourth, _ := fourth.s.links.Of(sov8.s.self)

	person := kumoNode.s.meID()
	kumoPersonID := kumoNode.s.personID(person)

	// On sov8, revoke otae/host's default Bash and grant Member (Bash+Admin+All) specifically to <kumoNode>/<person>.
	sov8.want(200, "socket", "PUT", grantPath("link:"+otaeLinkAtSov8, otae.s.personID(gate.HostID)), api.MachineGrant{}, nil)
	sov8.want(200, "socket", "PUT", grantPath("link:"+otaeLinkAtSov8, kumoPersonID), api.MachineGrant{All: true, Admin: true, Bash: true}, nil)
	fourth.want(200, "socket", "PUT", grantPath("link:"+sov8LinkAtFourth, kumoPersonID), api.MachineGrant{All: true, Admin: true, Bash: true}, nil)

	ir := fmt.Sprintf("%q -test.run=^%s$ -- three-hop-ir", os.Args[0], t.Name())
	otaeHost := "host@" + kumoNode.s.nodeName(otaeAppAtKumo)
	sov8Host := "host@" + otae.s.nodeName(sov8AppAtOtae)
	fourthHost := "host@" + sov8.s.nodeName(fourthAppAtSov8)

	// 1. Human logged in on kumoNode runs ir sh host@otae, inside which ir api GET internal/me
	// and nested ir sh host@sov8 preserve <kumoNode>/<person> identity across 3 nodes.
	humanLine := fmt.Sprintf(
		"unset IRIDIUM_URL DSH_IRIDIUM_URL IRIDIUM_TOKEN; %s api GET internal/me --pick app,login && %s sh %s -- 'printf human-3hop-ok'",
		ir, ir, sov8Host,
	)
	var sc api.TermScreen
	kumoNode.want(200, "web", "POST", "/v1/internal/terms/run", api.TermRun{
		Computer: otaeHost, Line: humanLine, Wait: 10,
	}, &sc)
	if sc.Exit == nil || *sc.Exit != 0 || !strings.Contains(sc.Text, kumoNode.s.self) ||
		!strings.Contains(sc.Text, person) || !strings.Contains(sc.Text, "human-3hop-ok") {
		t.Fatalf("human nested ir sh across 3 nodes failed: %+v", sc)
	}

	// 2. Active agent turn on kumoNode runs ir sh host@otae -> nested ir sh host@sov8 (succeeds on 3rd node)
	// and verifies a 4th hop (sov8 -> fourth) is refused.
	ch := kumoNode.create(200, "web", api.NewSession{Agent: api.AgentClaude, Cwd: atHost(kumoNode.work), Text: "first"})
	kumoNode.waitReply("web", ch, "ok: first")
	sid := kumoNode.agentOf(ch)
	kumoNode.send("web", ch, api.Send{Text: "HOLD"})
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if call, ok := kumoNode.s.route.WorkChannel(sid); ok && call.Turn != "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("source turn did not start")
		}
	}
	defer func() {
		kumoNode.send("web", ch, api.Send{Text: "done"})
		kumoNode.waitReply("web", ch, "ok: done")
	}()

	agentLine := fmt.Sprintf(
		"unset IRIDIUM_URL DSH_IRIDIUM_URL IRIDIUM_TOKEN; %s sh %s -- %q",
		ir, sov8Host,
		fmt.Sprintf("printf agent-3hop-ok; unset IRIDIUM_URL DSH_IRIDIUM_URL IRIDIUM_TOKEN; if %s sh %s -- true; then printf ' UNEXPECTED_4HOP'; else printf ' 4hop-refused'; fi", ir, fourthHost),
	)
	sc = api.TermScreen{}
	kumoNode.want(200, "agent-in:"+sid, "POST", "/v1/internal/terms/run", api.TermRun{
		Computer: otaeHost, Line: agentLine, Wait: 10,
	}, &sc)
	if sc.Exit == nil || *sc.Exit != 0 || !strings.Contains(sc.Text, "agent-3hop-ok") ||
		!strings.Contains(sc.Text, "4hop-refused") || strings.Contains(sc.Text, "UNEXPECTED_4HOP") {
		t.Fatalf("agent 3-node hop / 4th-hop refusal failed: %+v", sc)
	}
}

func TestRoleAndNodeFaceCache(t *testing.T) {
	t.Parallel()
	l := start(t)

	// 1. Create role + persona + role/model avatars; verify Store.Role single-row lookup and rolesGet versioned faces.
	var created api.Role
	l.want(200, "web", "POST", "/v1/internal/roles", api.NewRole{
		Name: "Architect", Agent: api.AgentClaude, Persona: "Keep designs clean.",
	}, &created)
	pngBytes := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x06\x00\x00\x00\x1f\x15\xc4\x89\x00\x00\x00\nIDATx\x9cc\x00\x01\x00\x00\x05\x00\x01\r\n-\xb4\x00\x00\x00\x00IEND\xaeB`\x82")
	const roleVer = "rolever1"
	const modelVer = "modelver1"
	if err := l.s.st.PutAvatar(store.RoleProfileKey(created.ID), pngBytes, roleVer); err != nil {
		t.Fatal(err)
	}
	if err := l.s.st.PutAvatar("m:claude:claude-opus-4-6", pngBytes, modelVer); err != nil {
		t.Fatal(err)
	}
	if row, ok, err := l.s.st.Role(created.ID); err != nil || !ok || row.Name != "Architect" {
		t.Fatalf("Store.Role(%q) = %+v, ok=%v, err=%v", created.ID, row, ok, err)
	}
	if _, ok, err := l.s.st.Role("r-nonexistent"); err != nil || ok {
		t.Fatalf("Store.Role nonexistent = ok=%v, err=%v", ok, err)
	}

	var rolesOut []api.Role
	l.want(200, "web", "GET", "/v1/internal/roles", nil, &rolesOut)
	idx := slices.IndexFunc(rolesOut, func(r api.Role) bool { return r.ID == created.ID })
	if idx < 0 {
		t.Fatalf("created role missing from rolesGet: %+v", rolesOut)
	}
	gotRole := rolesOut[idx]
	if gotRole.Persona != "Keep designs clean." || !strings.HasSuffix(gotRole.Avatar, "?v="+roleVer) {
		t.Fatalf("rolesGet role = %+v, want persona and ?v=%s", gotRole, roleVer)
	}
	if u := l.s.modelFaceURL(api.AgentClaude, "claude-opus-4-6"); !strings.Contains(u, "v="+modelVer) {
		t.Fatalf("modelFaceURL(claude) = %q, want v=%s", u, modelVer)
	}

	// 2. nodeFace singleflight/freshness, If-None-Match 304 revalidation, and forgetApp pruning.
	peerNode := start(t)
	var peerRole api.Role
	peerNode.want(200, "web", "POST", "/v1/internal/roles", api.NewRole{
		Name: "PeerRole", Agent: api.AgentClaude, Persona: "Remote persona",
	}, &peerRole)
	const etagVer = "ebf4f635a17d"
	if err := peerNode.s.st.PutAvatar(store.RoleProfileKey(peerRole.ID), pngBytes, etagVer); err != nil {
		t.Fatal(err)
	}
	faceSrc := "/v1/internal/roles/" + peerRole.ID + "/avatar"

	var mu sync.Mutex
	upstreamGets := 0
	upstream200s := 0
	origCore := *peerNode.s.peerCore.Load()
	wrapped := http.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != faceSrc {
			origCore.ServeHTTP(w, r)
			return
		}
		rec := httptest.NewRecorder()
		origCore.ServeHTTP(rec, r)
		mu.Lock()
		upstreamGets++
		if rec.Code == http.StatusOK {
			upstream200s++
		}
		mu.Unlock()
		for k, vv := range rec.Header() {
			for _, v := range vv {
				w.Header().Add(k, v)
			}
		}
		w.WriteHeader(rec.Code)
		_, _ = w.Write(rec.Body.Bytes())
	}))
	peerNode.s.peerCore.Store(&wrapped)
	_, linkApp := pairBoth(t, peerNode, l)

	// Initial unversioned fetch populates SQLite cache.
	img, v, ok := l.s.nodeFace(t.Context(), linkApp, faceSrc)
	if !ok || v != etagVer || string(img) != string(pngBytes) {
		t.Fatalf("initial nodeFace: ok=%v v=%q len=%d", ok, v, len(img))
	}
	// Immediate repeat within nodeFaceFresh serves from SQLite without hitting upstream.
	img2, v2, ok2 := l.s.nodeFaceFor(t.Context(), linkApp, faceSrc, `"`+etagVer+`"`)
	if !ok2 || v2 != etagVer || len(img2) == 0 {
		t.Fatalf("fresh cached nodeFaceFor: ok=%v v=%q", ok2, v2)
	}
	mu.Lock()
	if upstreamGets != 1 || upstream200s != 1 {
		mu.Unlock()
		t.Fatalf("expected 1 upstream GET during fresh window, got gets=%d 200s=%d", upstreamGets, upstream200s)
	}
	mu.Unlock()

	// Expire freshness window -> nodeFace sends If-None-Match upstream, receives 304, and reuses cached bytes.
	cacheKey := "nodeface:" + linkApp + ":" + faceSrc + "?of=&src="
	l.s.nodeFaceChecked.Store(cacheKey, time.Now().Add(-2*nodeFaceFresh))
	img3, v3, ok3 := l.s.nodeFace(t.Context(), linkApp, faceSrc)
	if !ok3 || v3 != etagVer || string(img3) != string(pngBytes) {
		t.Fatalf("revalidated nodeFace: ok=%v v=%q", ok3, v3)
	}
	mu.Lock()
	if upstreamGets != 2 || upstream200s != 1 {
		mu.Unlock()
		t.Fatalf("expected conditional 304 upstream GET (gets=2, 200s=1), got gets=%d 200s=%d", upstreamGets, upstream200s)
	}
	mu.Unlock()

	// forgetApp prunes nodeface:<app>:* avatars from SQLite.
	if _, _, found, _ := l.s.st.Avatar(cacheKey); !found {
		t.Fatal("expected cached nodeface avatar in SQLite before forgetApp")
	}
	l.s.forgetApp(linkApp, "renamed-peer")
	if _, _, found, _ := l.s.st.Avatar(cacheKey); found {
		t.Fatal("expected nodeface:<app>:* avatar pruned after forgetApp")
	}
}

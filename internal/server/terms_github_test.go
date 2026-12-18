//go:build linux || darwin

package server

import (
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/cli"
	serverlink "github.com/kumoSleeping/iridium/internal/link"
	"github.com/kumoSleeping/iridium/internal/place"
	"github.com/kumoSleeping/iridium/internal/store"
)

func TestTermGitHubForwarding(t *testing.T) {
	if args := flag.Args(); len(args) > 0 && args[0] == "gh-ir" {
		os.Exit(cli.Main(args[1:]))
	}
	t.Parallel()

	a := start(t)
	b := start(t)
	pairBoth(t, a, b)

	aMe := a.s.personID(a.s.meID())
	bMe := b.s.personID(b.s.meID())
	bOtherLogin := b.addPanel("other")
	bOther := b.s.personID(bOtherLogin)
	if err := a.s.st.PutGitHub(store.GitHub{Member: aMe, Login: "a-hub", ID: 1}, "tok-a-never-leak"); err != nil {
		t.Fatal(err)
	}
	if err := b.s.st.PutGitHub(store.GitHub{Member: bMe, Login: "b-kumo-hub", ID: 2}, "tok-b-kumo"); err != nil {
		t.Fatal(err)
	}
	if err := b.s.st.PutGitHub(store.GitHub{Member: bOther, Login: "b-other-hub", ID: 3}, "tok-b-other"); err != nil {
		t.Fatal(err)
	}

	// Start a live agent turn on B belonging to B's primary web login.
	ch := b.create(200, "web", api.NewSession{Agent: api.AgentClaude, Cwd: atHost(b.work), Text: "first"})
	b.waitReply("web", ch, "ok: first")
	liveSID := b.agentOf(ch)
	b.send("web", ch, api.Send{Text: "BUSY"})
	for end := time.Now().Add(8 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if call, ok := b.s.route.WorkChannel(liveSID); ok && call.Turn != "" {
			break
		}
		if time.Now().After(end) {
			t.Fatal("turn did not start on B")
		}
	}
	defer func() {
		b.want(200, "web", "POST", "/v1/internal/sessions/"+liveSID+"/interrupt", nil, nil)
		b.idle(liveSID)
	}()

	irCmd := func(home, args string) string {
		return fmt.Sprintf("env -u IRIDIUM_URL -u DSH_IRIDIUM_URL -u IRIDIUM_TOKEN HOME=%q GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null %q -test.run=^%s$ -- gh-ir %s", home, os.Args[0], t.Name(), args)
	}
	runTermAny := func(on *live, as, computer, line string) api.TermScreen {
		t.Helper()
		var sc api.TermScreen
		on.want(200, as, "POST", "/v1/internal/terms/run", api.TermRun{Computer: computer, Line: line, Wait: 5}, &sc)
		for end := time.Now().Add(10 * time.Second); sc.Running; time.Sleep(20 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("term timed out: %+v", sc)
			}
			on.want(200, as, "GET", "/v1/internal/terms/"+url.PathEscape(sc.Term)+"/screen?full", nil, &sc)
		}
		return sc
	}
	runTerm := func(on *live, as, computer, line string) api.TermScreen {
		t.Helper()
		sc := runTermAny(on, as, computer, line)
		if sc.Exit == nil || *sc.Exit != 0 {
			t.Fatalf("term failed: exit=%v text=%s", sc.Exit, sc.Text)
		}
		return sc
	}
	hostAtBForA := place.At("", b.s.nodeName(a.s.self))

	// 1. Local ir sh terminal uses B's initiator GitHub token.
	sc := runTerm(b, "agent-in:"+liveSID, "", "printf 'protocol=https\\nhost=github.com\\n\\n' | "+irCmd(b.work, "github credential get"))
	if !strings.Contains(sc.Text, "password=tok-b-kumo") {
		t.Fatalf("local term credential = %q", sc.Text)
	}

	// 2. Link host terminal on A forwards GitHub lookup back to B via LinkCommand callback.
	sc = runTerm(b, "agent-in:"+liveSID, hostAtBForA, "printf 'protocol=https\\nhost=github.com\\n\\n' | "+irCmd(a.work, "github credential get"))
	if !strings.Contains(sc.Text, "password=tok-b-kumo") || strings.Contains(sc.Text, "tok-a-never-leak") {
		t.Fatalf("link term credential = %q", sc.Text)
	}

	// 3. GET internal/github inside A's Link terminal lists only B's active turn holders (never A's or non-holders).
	sc = runTerm(b, "agent-in:"+liveSID, hostAtBForA, irCmd(a.work, "api GET internal/github --json"))
	if !strings.Contains(sc.Text, "b-kumo-hub") || !strings.Contains(sc.Text, bMe) || strings.Contains(sc.Text, "a-hub") || strings.Contains(sc.Text, "b-other-hub") {
		t.Fatalf("link term github list = %q", sc.Text)
	}

	// 4. IR_GITHUB_USER refuses a non-holder on B (403); once bOther joins the turn, unspecified
	// returns 409 and IR_GITHUB_USER=b-other-hub selects bOther's token (then bOther revokes).
	sc = runTermAny(b, "agent-in:"+liveSID, hostAtBForA, "printf 'protocol=https\\nhost=github.com\\n\\n' | IR_GITHUB_USER=b-other-hub "+irCmd(a.work, "github credential get"))
	if sc.Exit == nil || *sc.Exit == 0 || strings.Contains(sc.Text, "tok-b-other") || !strings.Contains(sc.Text, "quit=true") {
		t.Fatalf("non-holder IR_GITHUB_USER unexpectedly allowed: exit=%v text=%q", sc.Exit, sc.Text)
	}
	b.speakTo(bOtherLogin, ch, liveSID, "joining turn")
	for end := time.Now().Add(8 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if hs, _ := b.s.liveTurnHolders(liveSID); len(hs) == 2 {
			break
		}
		if time.Now().After(end) {
			t.Fatal("bOther did not join turnHolders")
		}
	}
	sc = runTermAny(b, "agent-in:"+liveSID, hostAtBForA, "printf 'protocol=https\\nhost=github.com\\n\\n' | "+irCmd(a.work, "github credential get"))
	if sc.Exit == nil || *sc.Exit == 0 || !strings.Contains(sc.Text, "quit=true") || !strings.Contains(sc.Text, "b-kumo-hub") || !strings.Contains(sc.Text, "b-other-hub") {
		t.Fatalf("ambiguous multi-holder lookup: exit=%v text=%q", sc.Exit, sc.Text)
	}
	sc = runTerm(b, "agent-in:"+liveSID, hostAtBForA, "printf 'protocol=https\\nhost=github.com\\n\\n' | IR_GITHUB_USER=b-other-hub "+irCmd(a.work, "github credential get"))
	if !strings.Contains(sc.Text, "password=tok-b-other") {
		t.Fatalf("link term IR_GITHUB_USER = %q", sc.Text)
	}
	b.withdraw(bOtherLogin, liveSID, true, false)

	// 5. One-way sharing (B's return Link disabled): A's terminal still resolves B's token.
	if bToA, ok := b.s.links.Of(a.s.self); ok {
		off := false
		b.want(200, "socket", "PATCH", "/v1/internal/serverlinks/"+bToA, api.ServerLinkPatch{On: &off}, nil)
	}
	sc = runTerm(b, "agent-in:"+liveSID, hostAtBForA, "printf 'protocol=https\\nhost=github.com\\n\\n' | "+irCmd(a.work, "github credential get"))
	if !strings.Contains(sc.Text, "password=tok-b-kumo") {
		t.Fatalf("one-way link term credential = %q", sc.Text)
	}

	// 6. Forged X-Iridium-Link-Callback cannot read B's GitHub token for liveSID.
	linkBA, ok := a.s.linkc.Of(b.s.self)
	if !ok {
		t.Fatal("missing outbound Link from A to B")
	}
	forged, err := http.NewRequest(http.MethodGet, "/v1/internal/github/token", nil)
	if err != nil {
		t.Fatal(err)
	}
	forged.Header.Set(HeaderAgent, "1")
	forged.Header.Set(HeaderSession, liveSID)
	forged.Header.Set(serverlink.CallbackHeader, "forged-callback-secret")
	resp, err := a.s.linkc.Send(t.Context(), linkBA, nil, forged)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("forged callback status = %d, want 403", resp.StatusCode)
	}

	// 7. Unbound initiator on B yields 204 / empty output, never A's token.
	b.want(200, "web", "DELETE", "/v1/internal/github", nil, nil)
	sc = runTerm(b, "agent-in:"+liveSID, hostAtBForA, "printf 'protocol=https\\nhost=github.com\\n\\n' | "+irCmd(a.work, "github credential get"))
	if strings.Contains(sc.Text, "password=") || strings.Contains(sc.Text, "tok-a-never-leak") {
		t.Fatalf("unbound link term leaked credential = %q", sc.Text)
	}

	// 8. Three-node forwarding: hosted agent on r.a in r.b's channel runs ir sh host@Target -> gets r.b's token.
	r := newFarRig(t)
	waitFarBack(t, r)
	target := start(t)
	pairNamed(t, target, r.b, "Hub", "Target")
	tLid, ok := target.s.links.Of(r.b.s.self)
	if !ok {
		t.Fatal("missing target -> hub link")
	}
	grant := store.Access{Admin: true, Bash: true, All: true}
	if err := target.s.st.ChangeAccess("link:"+tLid, r.b.s.personID(r.kumo), "", &grant); err != nil {
		t.Fatal(err)
	}
	target.s.publishLinkAccess(tLid)
	waitLinkGrant(t, r.b, r.kumo, target.s.self)
	if err := target.s.st.PutGitHub(store.GitHub{Member: target.s.personID(target.s.meID()), Login: "target-hub", ID: 4}, "tok-target-never-leak"); err != nil {
		t.Fatal(err)
	}
	if err := r.b.s.st.PutGitHub(store.GitHub{Member: r.b.s.personID(r.kumo), Login: "hub-kumo", ID: 5}, "tok-hub-kumo"); err != nil {
		t.Fatal(err)
	}
	r.call(r.kumo)
	code, raw := r.ir("POST", "/v1/internal/terms/run", api.TermRun{
		Computer: place.At("", target.s.self),
		Line:     "printf 'protocol=https\\nhost=github.com\\n\\n' | " + irCmd(target.work, "github credential get"),
		Wait:     5,
	})
	if code != 200 {
		t.Fatalf("three-hop term run: HTTP %d %s", code, raw)
	}
	var sc3 api.TermScreen
	if err := json.Unmarshal([]byte(raw), &sc3); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(10 * time.Second); sc3.Running; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("three-hop term timed out: %+v", sc3)
		}
		code, raw = r.ir("GET", "/v1/internal/terms/"+url.PathEscape(sc3.Term)+"/screen?full", nil)
		if code != 200 || json.Unmarshal([]byte(raw), &sc3) != nil {
			t.Fatalf("three-hop screen: HTTP %d %s", code, raw)
		}
	}
	if sc3.Exit == nil || *sc3.Exit != 0 || !strings.Contains(sc3.Text, "password=tok-hub-kumo") || strings.Contains(sc3.Text, "tok-target-never-leak") {
		t.Fatalf("three-hop credential = exit=%v text=%q", sc3.Exit, sc3.Text)
	}
	r.done(r.kumo)

	// 9. CallbackHeader stripping: direct peer terminal opened from r.a (while r.b called r.a)
	// forwards Direct -> r.a (with CallbackHeader) -> r.b (stripped, resolved via farOf).
	direct := start(t)
	pairNamed(t, direct, r.a, "AgentNode", "Direct")
	dLid, ok := direct.s.links.Of(r.a.s.self)
	if !ok {
		t.Fatal("missing direct -> agentNode link")
	}
	if err := direct.s.st.ChangeAccess("link:"+dLid, r.a.s.personID(r.a.s.meID()), "", &grant); err != nil {
		t.Fatal(err)
	}
	direct.s.publishLinkAccess(dLid)
	waitLinkGrant(t, r.a, r.a.s.meID(), direct.s.self)
	bind := store.Bind{Here: r.a.s.personID(r.a.s.meID()), Peer: r.b.s.self, There: r.b.s.personID(r.kumo), State: store.BindBound}
	if err := r.a.s.st.PutBind(bind); err != nil {
		t.Fatal(err)
	}
	if err := direct.s.st.PutGitHub(store.GitHub{Member: direct.s.personID(direct.s.meID()), Login: "direct-hub", ID: 6}, "tok-direct-never-leak"); err != nil {
		t.Fatal(err)
	}
	r.call(r.kumo)
	code, raw = r.ir("POST", "/v1/internal/terms/run", api.TermRun{
		Computer: place.At("", r.a.s.nodeName(direct.s.self)),
		Line:     "printf 'protocol=https\\nhost=github.com\\n\\n' | " + irCmd(direct.work, "github credential get"),
		Wait:     5,
	})
	if code != 200 {
		t.Fatalf("direct-peer three-hop run: HTTP %d %s", code, raw)
	}
	var sc4 api.TermScreen
	if err := json.Unmarshal([]byte(raw), &sc4); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(10 * time.Second); sc4.Running; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("direct-peer three-hop timed out: %+v", sc4)
		}
		code, raw = r.ir("GET", "/v1/internal/terms/"+url.PathEscape(sc4.Term)+"/screen?full", nil)
		if code != 200 || json.Unmarshal([]byte(raw), &sc4) != nil {
			t.Fatalf("direct-peer three-hop screen: HTTP %d %s", code, raw)
		}
	}
	if sc4.Exit == nil || *sc4.Exit != 0 || !strings.Contains(sc4.Text, "password=tok-hub-kumo") || strings.Contains(sc4.Text, "tok-direct-never-leak") {
		t.Fatalf("direct-peer three-hop credential = exit=%v text=%q", sc4.Exit, sc4.Text)
	}
	r.done(r.kumo)
}

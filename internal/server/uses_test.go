//go:build linux || darwin

package server

import (
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/cli"
	"github.com/kumoSleeping/iridium/internal/folder"
	serverlink "github.com/kumoSleeping/iridium/internal/link"
	"github.com/kumoSleeping/iridium/internal/passthrough"
	"github.com/kumoSleeping/iridium/internal/place"
	"github.com/kumoSleeping/iridium/internal/store"
)

// TestMachineAccessConsistencyTable verifies that for the same person and target machine,
// command execution (sh), terminal screen/input, directory listing (ls), copy-read, and
// copy-write produce consistent allow/deny decisions across local, agent-in-turn, Link,
// bound-account (including multi-peer bindings), and nested ir inside a Link terminal.
func TestMachineAccessConsistencyTable(t *testing.T) {
	if args := flag.Args(); len(args) > 0 && args[0] == "uses-ir" {
		os.Exit(cli.Main(args[1:]))
	}
	t.Parallel()

	boxA := startBoxNamed(t, "alpha")
	boxA.computer()
	on := true
	boxA.l.want(200, "socket", "POST", "/v1/internal/computers/alpha/grant", api.ComputerGrant{Shell: &on}, nil)
	a := boxA.l

	boxC := startBoxNamed(t, "bravo")
	boxC.computer()
	boxC.l.want(200, "socket", "POST", "/v1/internal/computers/bravo/grant", api.ComputerGrant{Shell: &on}, nil)
	cNode := boxC.l

	b := start(t)
	pairBoth(t, b, a)
	aAtB := a.s.self
	_, cAtB := pairBoth(t, cNode, b)

	// Local logins on A: owner (meID, Master/Bash & owner of alpha), otherBash (Bash on host, not alpha owner), guestA (no Bash).
	ownerA := a.s.meID()
	otherA := a.addPanel("other-a")
	guestA := a.addGuest("guest-a")
	if _, err := a.s.gate().SetOwner(boxA.id, ownerA); err != nil {
		t.Fatal(err)
	}
	if _, err := cNode.s.gate().SetOwner(boxC.id, cNode.s.meID()); err != nil {
		t.Fatal(err)
	}

	// Bind B's primary user to BOTH A's ownerA and C's owner simultaneously (multi-peer pairPlaces).
	ownerB := b.s.meID()
	bindLogins(t, a, ownerA, b, ownerB)
	bindLogins(t, cNode, cNode.s.meID(), b, ownerB)
	waitPairRefresh(t, b)

	// Additional logins on B for Link tests to A:
	// - linkBashGuestB: guest on B (no host Bash on B), granted Bash on A's Link.
	// - linkEmptyGuestB: guest on B, no grant on A's Link.
	linkBashGuestB := b.addGuest("link-bash-b")
	linkEmptyGuestB := b.addGuest("link-empty-b")
	lidAB, ok := a.s.links.Of(b.s.self)
	if !ok {
		t.Fatal("missing Link at A for B")
	}
	a.want(200, "socket", "PUT", grantPath("link:"+lidAB, b.s.personID(linkBashGuestB)), api.MachineGrant{Admin: true, Bash: true}, nil)

	hostDirA := filepath.Join(a.work, "hostdir")
	if err := os.MkdirAll(hostDirA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hostDirA, "seed.txt"), []byte("host-a"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(boxA.root, "seed.txt"), []byte("box-a"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(boxC.root, "seed.txt"), []byte("box-c"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Open one long-lived waiting terminal on A's host and one on boxA so terminal read/input can
	// be probed for every caller without opening a new interactive shell per row.
	var hostWaitTerm, boxWaitTerm api.TermScreen
	a.want(200, "socket", "POST", "/v1/internal/terms/run", api.TermRun{
		Computer: place.At("", a.s.ownName()), Cwd: hostDirA, Line: "while read x; do echo ack:$x; done", Wait: 1,
	}, &hostWaitTerm)
	a.want(200, "socket", "POST", "/v1/internal/terms/run", api.TermRun{
		Computer: place.At("alpha", a.s.ownName()), Cwd: boxA.root, Line: "while read x; do echo ack:$x; done", Wait: 1,
	}, &boxWaitTerm)
	if hostWaitTerm.Term == "" || boxWaitTerm.Term == "" {
		t.Fatalf("waiting terms: host=%+v box=%+v", hostWaitTerm, boxWaitTerm)
	}
	t.Cleanup(func() {
		a.do("socket", "DELETE", "/v1/internal/terms/"+hostWaitTerm.Term, nil, nil)
		a.do("socket", "DELETE", "/v1/internal/terms/"+boxWaitTerm.Term, nil, nil)
	})

	seq := 0
	nextName := func(prefix string) string {
		seq++
		return fmt.Sprintf("%s-%d.txt", prefix, seq)
	}

	type probe struct {
		name               string
		srv                *live
		as                 string // "socket", "agent-in:<sid>", or "login:<id>"
		compRef            string
		termID             string
		targetDir          string
		stageDir           string // local staging place the caller already has Whole access to for cp counterpart
		wantAllow          bool
		localAgentHostFile bool // #82: an agent hosted on this machine can use host files in a guest turn while sh still needs Bash
	}

	doCall := func(srv *live, as, method, path string, body, out any) int {
		if login, ok := strings.CutPrefix(as, "login:"); ok {
			return srv.asLogin(srv.s.webToken, login, method, path, body, out)
		}
		return srv.do(as, method, path, body, out)
	}

	stagingA := filepath.Join(a.work, "stage")
	stagingB := filepath.Join(b.work, "stage")
	_ = os.MkdirAll(stagingA, 0o755)
	_ = os.MkdirAll(stagingB, 0o755)
	_ = os.WriteFile(filepath.Join(stagingA, "up.txt"), []byte("payload-a"), 0o600)
	_ = os.WriteFile(filepath.Join(stagingB, "up.txt"), []byte("payload-b"), 0o600)

	// Give guestA its own personal computer on A so guestA's agent has a legitimate staging place
	// to test copying against host@A and alpha@A.
	guestBoxID, guestBoxRoot := boxA.join("guestpc")
	a.mine(guestBoxID)
	a.want(200, "socket", "POST", "/v1/internal/computers/guestpc/grant", api.ComputerGrant{Shell: &on}, nil)
	a.mine(boxA.id)
	if _, err := a.s.gate().SetOwner(guestBoxID, guestA); err != nil {
		t.Fatal(err)
	}
	if err := a.s.st.ChangeAccess(guestBoxID, "", a.s.personID(guestA), nil); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(guestBoxRoot, "seed.txt"), []byte("box-guest"), 0o600)
	_ = os.WriteFile(filepath.Join(guestBoxRoot, "up.txt"), []byte("payload-guest"), 0o600)

	sidOwnerA := startAgentTurnFor(t, a, "sid-owner-a", ownerA)
	sidOtherA := startAgentTurnFor(t, a, "sid-other-a", otherA)
	sidGuestA := startAgentTurnFor(t, a, "sid-guest-a", guestA)
	sidOwnerB := startAgentTurnFor(t, b, "sid-owner-b", ownerB)
	sidBashGuestB := startAgentTurnFor(t, b, "sid-bash-guest-b", linkBashGuestB)
	sidEmptyGuestB := startAgentTurnFor(t, b, "sid-empty-guest-b", linkEmptyGuestB)

	hostRefA := place.At("", a.s.ownName())
	alphaRefA := place.At("alpha", a.s.ownName())
	guestPCRefA := place.At("guestpc", a.s.ownName())
	hostAtBForA := place.At("", b.s.nodeName(aAtB))
	hostRefB := place.At("", b.s.ownName())

	rows := []probe{
		// 1. Local entry & web logins on A (host@A and alpha@A).
		{"local-socket/hostA", a, "socket", hostRefA, hostWaitTerm.Term, hostDirA, place.Join(hostRefA, stagingA), true, false},
		{"web-ownerA/hostA", a, "login:" + ownerA, hostRefA, hostWaitTerm.Term, hostDirA, "", true, false},
		{"web-ownerA/alphaA", a, "login:" + ownerA, alphaRefA, boxWaitTerm.Term, boxA.root, "", true, false},
		{"web-otherA/alphaA", a, "login:" + otherA, alphaRefA, boxWaitTerm.Term, boxA.root, "", false, false},
		{"web-guestA/hostA", a, "login:" + guestA, hostRefA, hostWaitTerm.Term, hostDirA, "", false, false},
		{"web-guestA/guestpcA", a, "login:" + guestA, guestPCRefA, "", guestBoxRoot, "", true, false},

		// 2. Agent in turn on A (host@A and alpha@A).
		{"agent-ownerA/hostA", a, sidOwnerA, hostRefA, hostWaitTerm.Term, hostDirA, place.Join(hostRefA, stagingA), true, false},
		{"agent-ownerA/alphaA", a, sidOwnerA, alphaRefA, boxWaitTerm.Term, boxA.root, place.Join(hostRefA, stagingA), true, false},
		{"agent-otherA/hostA", a, sidOtherA, hostRefA, hostWaitTerm.Term, hostDirA, place.Join(hostRefA, stagingA), true, false},
		{"agent-otherA/alphaA", a, sidOtherA, alphaRefA, boxWaitTerm.Term, boxA.root, place.Join(hostRefA, stagingA), false, false},
		{"agent-guestA/hostA", a, sidGuestA, hostRefA, hostWaitTerm.Term, hostDirA, place.Join(guestPCRefA, guestBoxRoot), false, false},
		{"agent-guestA/alphaA", a, sidGuestA, alphaRefA, boxWaitTerm.Term, boxA.root, place.Join(guestPCRefA, guestBoxRoot), false, false},
		{"agent-guestA/guestpcA", a, sidGuestA, guestPCRefA, "", guestBoxRoot, place.Join(guestPCRefA, guestBoxRoot), true, false},

		// 3. Across Link from B to host@A.
		{"link-ownerB/hostA", b, sidOwnerB, hostAtBForA, aAtB + "/" + hostWaitTerm.Term, hostDirA, place.Join(hostRefB, stagingB), true, false},
		{"link-bashGuestB/hostA", b, sidBashGuestB, hostAtBForA, aAtB + "/" + hostWaitTerm.Term, hostDirA, "", true, false},
		{"link-emptyGuestB/hostA", b, sidEmptyGuestB, hostAtBForA, aAtB + "/" + hostWaitTerm.Term, hostDirA, place.Join(hostRefB, stagingB), false, false},
	}

	for _, tc := range rows {
		t.Run(tc.name, func(t *testing.T) {
			isWebPerson := strings.HasPrefix(tc.as, "login:")
			// (a) sh
			shCode := doCall(tc.srv, tc.as, "POST", "/v1/internal/terms/run", api.TermRun{
				Computer: tc.compRef, Cwd: tc.targetDir, Line: "true",
			}, nil)
			if (shCode == http.StatusOK) != tc.wantAllow {
				t.Fatalf("sh: HTTP %d, want allow=%t", shCode, tc.wantAllow)
			}

			// (b) terminal screen & input
			if tc.termID != "" {
				ep := "/v1/internal/terms/" + url.PathEscape(tc.termID)
				scCode := doCall(tc.srv, tc.as, "GET", ep+"/screen?now", nil, nil)
				inCode := doCall(tc.srv, tc.as, "POST", ep+"/input", api.TermType{Text: "ping", Wait: 1}, nil)
				if (scCode == http.StatusOK) != tc.wantAllow || (inCode == http.StatusOK) != tc.wantAllow {
					t.Fatalf("terminal screen=%d input=%d, want allow=%t", scCode, inCode, tc.wantAllow)
				}
			}

			// File routes (/v1/internal/files and /v1/internal/files/copy) are ir-socket/agent routes;
			// for web logins we test /v1/internal/web/files (browser ls) & /v1/internal/web/files/content (read).
			if isWebPerson {
				lsCode := doCall(tc.srv, tc.as, "GET", "/v1/internal/web/files?path="+url.QueryEscape(place.Join(tc.compRef, tc.targetDir)), nil, nil)
				if (lsCode == http.StatusOK) != tc.wantAllow {
					t.Fatalf("web/files ls: HTTP %d, want allow=%t", lsCode, tc.wantAllow)
				}
				return
			}

			wantFile := tc.wantAllow || tc.localAgentHostFile
			// (c) ls
			targetPlace := place.Join(tc.compRef, tc.targetDir)
			lsCode := doCall(tc.srv, tc.as, "GET", "/v1/internal/files?path="+url.QueryEscape(targetPlace), nil, nil)
			if (lsCode == http.StatusOK) != wantFile {
				t.Fatalf("ls: HTTP %d, want allow=%t", lsCode, wantFile)
			}
			// Agents inherit only their triggering user's rights (#150, #198, #208, #230):
			// files/tool on the host is refused in a guest turn just like ls and sh.
			if tc.name == "agent-guestA/hostA" {
				toolCode := doCall(tc.srv, tc.as, "POST", "/v1/internal/files/tool", passthrough.FileRequest{
					Path: "/@ir/" + tc.compRef + "/" + strings.TrimPrefix(filepath.Join(tc.targetDir, "seed.txt"), "/"),
				}, nil)
				if toolCode != http.StatusForbidden {
					t.Fatalf("files/tool for local agent on guest turn: HTTP %d, want 403", toolCode)
				}
			}

			if tc.stageDir == "" {
				return
			}
			// (d) cp read
			var rawRead string
			cpReadCode := doCall(tc.srv, tc.as, "POST", "/v1/internal/files/copy", api.Copy{
				From: place.Join(tc.compRef, filepath.Join(tc.targetDir, "seed.txt")),
				To:   tc.stageDir + "/" + nextName("pulled"),
			}, &rawRead)
			cpReadOK := cpReadCode == http.StatusOK && !strings.Contains(rawRead, `"error"`)
			if cpReadOK != wantFile {
				t.Fatalf("cp read: HTTP %d body=%s, want allow=%t", cpReadCode, strings.TrimSpace(rawRead), wantFile)
			}

			// (e) cp write
			var rawWrite string
			cpWriteCode := doCall(tc.srv, tc.as, "POST", "/v1/internal/files/copy", api.Copy{
				From: tc.stageDir + "/up.txt",
				To:   place.Join(tc.compRef, filepath.Join(tc.targetDir, nextName("pushed"))),
			}, &rawWrite)
			cpWriteOK := cpWriteCode == http.StatusOK && !strings.Contains(rawWrite, `"error"`)
			if cpWriteOK != wantFile {
				t.Fatalf("cp write: HTTP %d body=%s, want allow=%t", cpWriteCode, strings.TrimSpace(rawWrite), wantFile)
			}
		})
	}

	// 4. Bound account terminals & multi-peer pairPlaces:
	// Both alpha@A and bravo@C are usable by ownerB's agent AND ownerB in person (screen/input/list),
	// routed through nodeTermSend so session attribution is preserved.
	t.Run("bound-account-terminals-and-multi-peer", func(t *testing.T) {
		alphaAtB := place.At("alpha", b.s.nodeName(aAtB))
		bravoAtB := place.At("bravo", b.s.nodeName(cAtB))
		_, comps, ok := relayFacts{b.s}.Computers("sid-owner-b", b.s.webWho(ownerB, meName))
		if !ok {
			t.Fatal("missing computers for ownerB")
		}
		names := make([]string, 0, len(comps))
		for _, x := range comps {
			names = append(names, x.Name)
		}
		if !slices.Contains(names, alphaAtB) || !slices.Contains(names, bravoAtB) {
			t.Fatalf("multi-peer bound computers missing from prompt: %v, want %s and %s", names, alphaAtB, bravoAtB)
		}

		var sc api.TermScreen
		b.want(200, sidOwnerB, "POST", "/v1/internal/terms/run", api.TermRun{
			Computer: alphaAtB, Cwd: boxA.root, Line: "printf ready; read v; printf got-$v", Wait: 1,
		}, &sc)
		if sc.Term == "" || !sc.Running {
			t.Fatalf("bound computer terminal did not stay open: %+v", sc)
		}
		ep := "/v1/internal/terms/" + url.PathEscape(sc.Term)
		// Both the opening agent session and the bound person can read screen and send input.
		b.want(200, sidOwnerB, "GET", ep+"/screen?full", nil, nil)
		b.want(200, "web", "GET", ep+"/screen?full", nil, nil)
		var listed []api.Term
		b.want(200, sidOwnerB, "GET", "/v1/internal/terms?mine&node="+aAtB, nil, &listed)
		if !slices.ContainsFunc(listed, func(x api.Term) bool { return x.ID == sc.Term }) {
			t.Fatalf("agent's bound terminal missing from ?mine: %+v", listed)
		}
		var out api.TermScreen
		b.want(200, sidOwnerB, "POST", ep+"/input", api.TermType{Text: "ok", Wait: 2}, &out)
		if !strings.Contains(out.Text, "got-ok") {
			t.Fatalf("bound terminal input: %+v", out)
		}

		// Bravo on second peer C works too, and unbinding C leaves alpha on A intact.
		b.want(200, sidOwnerB, "POST", "/v1/internal/terms/run", api.TermRun{
			Computer: bravoAtB, Cwd: boxC.root, Line: "true",
		}, nil)
		b.want(204, "web", "DELETE", "/v1/internal/binds?there="+url.QueryEscape(cNode.s.personID(cNode.s.meID())), nil, nil)
		waitPairRefresh(t, b)
		b.want(200, sidOwnerB, "POST", "/v1/internal/terms/run", api.TermRun{
			Computer: alphaAtB, Cwd: boxA.root, Line: "true",
		}, nil)
	})

	// 5. Nested ir inside a Link terminal on A (both local host@A and reverse callback to host@B).
	t.Run("nested-ir-in-link-terminal", func(t *testing.T) {
		ch := b.create(200, "web", api.NewSession{Agent: api.AgentClaude, Cwd: atHost(b.work), Text: "first"})
		b.waitReply("web", ch, "ok: first")
		liveSID := b.agentOf(ch)
		b.send("web", ch, api.Send{Text: "HOLD"})
		for end := time.Now().Add(8 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			if call, ok := b.s.route.WorkChannel(liveSID); ok && call.Turn != "" {
				break
			}
			if time.Now().After(end) {
				t.Fatal("turn did not start on B")
			}
		}
		defer func() {
			b.send("web", ch, api.Send{Text: "done"})
			b.waitReply("web", ch, "ok: done")
		}()

		cliPrefix := fmt.Sprintf("unset IRIDIUM_URL DSH_IRIDIUM_URL IRIDIUM_TOKEN; HOME=%q %q -test.run=^%s$ -- uses-ir ", a.work, os.Args[0], t.Name())
		backToB := place.At("", a.s.nodeName(b.s.self))
		srcOnB := filepath.Join(stagingB, "up.txt")
		dstLocalA := filepath.Join(hostDirA, "nested-local.txt")
		dstRevA := filepath.Join(hostDirA, "nested-from-b.txt")
		dstRevB := filepath.Join(stagingB, "nested-to-b.txt")

		for _, cmd := range []struct {
			name, args string
		}{
			{"local-ls", "api internal/files path==" + place.Join(hostRefA, hostDirA)},
			{"local-cp", "cp " + place.Join(hostRefA, filepath.Join(hostDirA, "seed.txt")) + " " + place.Join(hostRefA, dstLocalA)},
			{"reverse-ls", "api internal/files path==" + place.Join(backToB, stagingB)},
			{"reverse-cp-read", "cp " + place.Join(backToB, srcOnB) + " " + place.Join(hostRefA, dstRevA)},
			{"reverse-cp-write", "cp " + place.Join(hostRefA, filepath.Join(hostDirA, "seed.txt")) + " " + place.Join(backToB, dstRevB)},
		} {
			var sc api.TermScreen
			b.want(200, "agent-in:"+liveSID, "POST", "/v1/internal/terms/run", api.TermRun{
				Computer: hostAtBForA, Line: cliPrefix + cmd.args, Wait: 5,
			}, &sc)
			for deadline := time.Now().Add(10 * time.Second); sc.Running; time.Sleep(20 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatalf("%s timed out: %+v", cmd.name, sc)
				}
				b.want(200, "agent-in:"+liveSID, "GET", "/v1/internal/terms/"+url.PathEscape(sc.Term)+"/screen?full", nil, &sc)
			}
			if sc.Exit == nil || *sc.Exit != 0 {
				t.Fatalf("%s failed: exit=%v text=%s", cmd.name, sc.Exit, sc.Text)
			}
		}
		if got, err := os.ReadFile(dstLocalA); err != nil || string(got) != "host-a" {
			t.Fatalf("nested local cp: %q %v", got, err)
		}
		if got, err := os.ReadFile(dstRevA); err != nil || string(got) != "payload-b" {
			t.Fatalf("nested reverse cp read: %q %v", got, err)
		}
		if got, err := os.ReadFile(dstRevB); err != nil || string(got) != "host-a" {
			t.Fatalf("nested reverse cp write: %q %v", got, err)
		}
		// Forged or expired X-Iridium-Link-Callback with B's live session ID must not adopt liveSID's turn (#76 item 1).
		linkBA, ok := a.s.linkc.Of(b.s.self)
		if !ok {
			t.Fatal("missing outbound Link from A to B")
		}
		forgedReq, err := http.NewRequest(http.MethodGet, "/v1/internal/files?path="+url.QueryEscape(place.Join(hostRefB, stagingB)), nil)
		if err != nil {
			t.Fatal(err)
		}
		forgedReq.Header.Set(HeaderAgent, "1")
		forgedReq.Header.Set(HeaderSession, liveSID)
		forgedReq.Header.Set(serverlink.CallbackHeader, "forged-callback-secret")
		resp, err := a.s.linkc.Send(t.Context(), linkBA, nil, forgedReq)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("forged Link callback got HTTP %d, want 403", resp.StatusCode)
		}
	})

	// 6. Far agent on A in B's guest turn can read its own host A (#82) while B denies B's host.
	t.Run("far-agent-caller-host-consistency", func(t *testing.T) {
		r := newFarRig(t)
		srcA := filepath.Join(r.a.work, "a.txt")
		_ = os.WriteFile(srcA, []byte("from-a"), 0o600)
		for _, tc := range []struct {
			who   string
			allow bool
		}{{r.kumo, true}, {r.guest, false}} {
			r.call(tc.who)
			comps := r.b.s.callComputers(r.far, tc.who)
			hasHost := slices.ContainsFunc(comps, func(x api.CallComputer) bool { return x.Name == "" })
			if hasHost != tc.allow {
				t.Fatalf("who=%s callComputers hasHost=%t, want %t (%+v)", tc.who, hasHost, tc.allow, comps)
			}
			shCode, _ := r.ir("POST", "/v1/internal/terms/run", api.TermRun{Computer: "host@Bravo", Line: "true"})
			lsCode, _ := r.ir("GET", "/v1/internal/files?path="+url.QueryEscape(place.Join("host@Bravo", r.b.work)), nil)
			dstOnB := filepath.Join(r.b.work, nextName("farhost"))
			cpCode, cpRaw := r.ir("POST", "/v1/internal/files/copy", api.Copy{
				From: r.atA(srcA),
				To:   place.Join("host@Bravo", dstOnB),
			})
			cpOK := cpCode == http.StatusOK && !strings.Contains(cpRaw, `"error"`)
			if (shCode == http.StatusOK) != tc.allow || (lsCode == http.StatusOK) != tc.allow || cpOK != tc.allow {
				t.Fatalf("who=%s sh=%d ls=%d cp=%d (%s), want allow=%t", tc.who, shCode, lsCode, cpCode, strings.TrimSpace(cpRaw), tc.allow)
			}
			r.done(tc.who)
		}
	})
}

// TestMidTransferRevocationLeavesNoFile verifies that revoking machine access while a multi-piece
// (> 8 MB across 4 MB checkQuantum boundaries) copy is in flight aborts the transfer via
// folder.Checked and leaves neither destination file nor resumable .part artifact on disk.
func TestMidTransferRevocationLeavesNoFile(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"roster", "withdraw", "withdraw-with-another-member"} {
		t.Run(change, func(t *testing.T) { midTransferRevocation(t, change) })
	}
}

func midTransferRevocation(t *testing.T, change string) {
	ready, resume := make(chan struct{}), make(chan struct{})
	var pause, release sync.Once
	unpause := func() { release.Do(func() { close(resume) }) }
	defer unpause()

	box := startBoxNamed(t, "vault")
	box.computer()
	on := true
	box.l.want(200, "socket", "POST", "/v1/internal/computers/vault/grant", api.ComputerGrant{Shell: &on}, nil)
	l := box.l
	l.s.copies.Piece = func(done int64) {
		if done >= folder.FarPiece {
			pause.Do(func() {
				close(ready)
				<-resume
			})
		}
	}

	master := l.addPanel("master")
	worker := l.addPanel("worker")
	l.want(200, "socket", "PUT", "/v1/internal/machines/host/master", api.SetMaster{Who: l.s.personID(master)}, nil)
	if _, err := l.s.gate().SetOwner(box.id, master); err != nil {
		t.Fatal(err)
	}
	if err := l.s.st.ChangeAccess(box.id, l.s.personID(worker), l.s.personID(master), &store.Access{Bash: true}); err != nil {
		t.Fatal(err)
	}

	ch := l.create(200, "web", api.NewSession{Agent: api.AgentClaude, Cwd: atHost(l.work)})
	id := l.agentOf(ch)
	l.speakTo(worker, ch, id, "copy the file BUSY")
	states := l.watchTurn(id)
	wantRunningHolders(t, states, l.s.personID(worker))
	if change == "withdraw-with-another-member" {
		// The second member can use the host but not the source computer.
		helper := l.addPanel("helper")
		l.speakTo(helper, ch, id, "check the destination")
		wantRunningHolders(t, states, l.s.personID(worker), l.s.personID(helper))
	}
	asWorkerAgent := "agent-in:" + id

	src := filepath.Join(box.root, "big-src.bin")
	dst := filepath.Join(l.work, "big-dst.bin")
	data := make([]byte, 2*folder.FarPiece+37)
	for i := range data {
		data[i] = byte(i*13 + 5)
	}
	if err := os.WriteFile(src, data, 0o600); err != nil {
		t.Fatal(err)
	}

	vaultRef := place.At("vault", l.s.ownName())
	hostRef := place.At("", l.s.ownName())
	doneCh := make(chan string, 1)
	go func() {
		var raw string
		l.do(asWorkerAgent, "POST", "/v1/internal/files/copy", api.Copy{
			From: place.Join(vaultRef, src),
			To:   place.Join(hostRef, dst),
		}, &raw)
		doneCh <- raw
	}()

	select {
	case <-ready:
	case raw := <-doneCh:
		t.Fatalf("copy finished before pause: %s", raw)
	case <-time.After(15 * time.Second):
		t.Fatal("timed out waiting for first 4 MB piece")
	}

	// Revoke worker's access to vault while the resumable copy to host is paused at 4 MB.
	if change == "roster" {
		if code := asWeb(l, master, "DELETE", grantPath(box.id, l.s.personID(worker)), nil, nil); code != 200 {
			t.Fatalf("revoking the computer grant: HTTP %d", code)
		}
	} else {
		l.withdraw(worker, id, true, change == "withdraw")
	}
	unpause()

	var raw string
	select {
	case raw = <-doneCh:
	case <-time.After(15 * time.Second):
		t.Fatal("copy did not terminate after revocation")
	}

	var last api.CopyProgress
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		_ = json.Unmarshal([]byte(line), &last)
	}
	if last.Error == "" {
		t.Fatalf("expected revocation error in copy progress, got: %s", raw)
	}
	if _, err := os.Stat(dst); err == nil {
		t.Fatal("destination file was committed despite mid-transfer revocation")
	}
	if parts, _ := filepath.Glob(filepath.Join(l.work, ".big-dst.bin.*.part")); len(parts) != 0 {
		t.Fatalf("resumable part left behind after revocation: %v", parts)
	}
}

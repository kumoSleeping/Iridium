package server

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/files"
	"github.com/kumoSleeping/iridium/internal/ident"
	serverlink "github.com/kumoSleeping/iridium/internal/link"
	"github.com/kumoSleeping/iridium/internal/store"
)

type stubFileLinkClient struct {
	serverlink.Client
	app   string
	fetch func(path string) *http.Response
}

func (c stubFileLinkClient) Of(app string) (string, bool) {
	if app == c.app {
		return "stub-link", true
	}
	return c.Client.Of(app)
}

func (c stubFileLinkClient) Online(id string) bool {
	if id == "stub-link" {
		return true
	}
	return c.Client.Online(id)
}

func (c stubFileLinkClient) Fetch(ctx context.Context, id, path string, h http.Header, as *serverlink.Login) (*http.Response, error) {
	if id == "stub-link" {
		return c.fetch(path), nil
	}
	return c.Client.Fetch(ctx, id, path, h, as)
}

func doAsLogin(l *live, login, method, path string, body, out any) int {
	l.t.Helper()
	return l.doWith(l.s.webToken, method, path, body, out, http.Header{
		"Satori-Platform": {l.s.self},
		"Satori-User-ID":  {login},
	})
}

// Fix 1 (P1-ESC-1): POST /v1/internal/channels/{id}/continue runs under the resuming caller's own
// restricted identity (never inheriting Master or HostIdentity), rejects unpaused historical
// messages, and enforces wakeCheck before consuming the one-shot resume token.
func TestContinueCallerIdentity(t *testing.T) {
	t.Parallel()
	l, ch, second := two(t)
	first := l.memberIDs(ch)[0]
	outsideDir := t.TempDir()

	guest := l.addGuest("guest")
	l.nameLogin(ch, guest)

	bot := l.newApp("bot")
	l.setBotOwner(bot.App.ID)
	if ok, err := l.s.st.AddApprovedLogin(bot.App.ID, "main", "main", time.Now()); err != nil || !ok {
		t.Fatalf("approve bot login: %v %v", ok, err)
	}
	l.want(200, "web", "PUT", "/v1/internal/channels/"+ch+"/people", api.People{
		People: []string{l.s.personID(l.s.meID()), l.s.personID(guest), l.s.appMember(bot.App.ID)},
	}, nil)

	// Unpaused historical reply cannot be resumed via /continue.
	code, rep := l.send("web", ch, api.Send{Text: "@claude2 plain reply"})
	if code != 200 || rep.Queued {
		t.Fatalf("plain send: %d %+v", code, rep)
	}
	l.waitReply("web", ch, "ok: plain reply")
	msgs, err := l.s.ch.List(ch, 0, -1, 20)
	if err != nil {
		t.Fatal(err)
	}
	var unpausedSeq int64
	for _, m := range msgs {
		if m.Author == ident.AgentOf(l.s.self, second) {
			unpausedSeq = m.Seq
		}
	}
	if unpausedSeq == 0 {
		t.Fatal("missing plain agent reply")
	}
	if got := doAsLogin(l, guest, "POST", "/v1/internal/channels/"+ch+"/continue", api.Read{Seq: unpausedSeq}, nil); got != http.StatusUnprocessableEntity {
		t.Fatalf("continue on unpaused reply = %d, want 422", got)
	}

	// Drive collaboration to pause at MaxHops (started by Master "web"). While untilFile exists,
	// testagent does not block on UNTIL; removing untilFile before Continue holds targetSID live in
	// the resumed turn so we can test live agent authorization deterministically.
	untilFile := filepath.Join(t.TempDir(), "release")
	if err := os.WriteFile(untilFile, []byte("ok"), 0600); err != nil {
		t.Fatal(err)
	}
	helper := "helper"
	toSecond, toFirst := onFrom(ident.AgentOf(l.s.self, second)), onFrom(ident.AgentOf(l.s.self, first))
	l.want(200, "web", "PATCH", "/v1/internal/channels/"+ch+"/members/"+ident.AgentOf(l.s.self, first), api.MemberPatch{On: &toSecond}, nil)
	l.want(200, "web", "PATCH", "/v1/internal/channels/"+ch+"/members/"+ident.AgentOf(l.s.self, second), api.MemberPatch{On: &toFirst}, nil)
	l.ownTurn(second, "its own work WAIT")
	l.running(second)
	code, rep = l.send("web", ch, api.Send{Text: fmt.Sprintf(`@claude2 ask <at name="helper"/> back (hand on) %s UNTIL`, untilFile)})
	if code != 200 || rep.Queued {
		t.Fatalf("send loop: %d %+v", code, rep)
	}
	l.want(200, "web", "PATCH", "/v1/internal/channels/"+ch+"/members/"+ident.AgentOf(l.s.self, first), api.MemberPatch{Nick: &helper}, nil)
	all := l.waitSaid("web", ch, "event:", "已暂停 #")
	var pausedSeq int64
	for _, line := range all {
		if _, rest, ok := strings.Cut(line, "已暂停 #"); ok {
			fmt.Sscan(strings.TrimSpace(rest), &pausedSeq)
		}
	}
	if pausedSeq == 0 {
		t.Fatalf("missing paused seq in:\n%s", strings.Join(all, "\n"))
	}
	for _, sid := range []string{first, second} {
		l.idle(sid)
	}
	// Turn off loop triggers and remove untilFile so the resumed message blocks live in targetSID's turn.
	empty := []api.Trigger{}
	l.want(200, "web", "PATCH", "/v1/internal/channels/"+ch+"/members/"+ident.AgentOf(l.s.self, first), api.MemberPatch{On: &empty}, nil)
	l.want(200, "web", "PATCH", "/v1/internal/channels/"+ch+"/members/"+ident.AgentOf(l.s.self, second), api.MemberPatch{On: &empty}, nil)
	if err := os.Remove(untilFile); err != nil {
		t.Fatal(err)
	}

	pausedMsg, ok := l.s.ch.Get(ch, pausedSeq)
	if !ok {
		t.Fatalf("missing paused message #%d", pausedSeq)
	}
	targetSID := first
	if pausedMsg.Author == ident.AgentOf(l.s.self, first) {
		targetSID = second
	}

	// Outsider guest not in channel is refused (422 no_such_session) without consuming the resume token.
	outsider := l.addGuest("outsider")
	if got := doAsLogin(l, outsider, "POST", "/v1/internal/channels/"+ch+"/continue", api.Read{Seq: pausedSeq}, nil); got != http.StatusUnprocessableEntity {
		t.Fatalf("outsider continue = %d, want 422", got)
	}

	// Channel member guest whose allowed agent kinds exclude Claude fails wakeCheck (403) without
	// consuming the one-shot continue token.
	codexOnlyGuest := l.addGuest("codex-only")
	l.want(200, "socket", "PUT", grantPath(store.Host, l.s.personID(codexOnlyGuest)), api.MachineGrant{Harness: []string{"codex"}}, nil)
	l.nameLogin(ch, codexOnlyGuest)
	if got := doAsLogin(l, codexOnlyGuest, "POST", "/v1/internal/channels/"+ch+"/continue", api.Read{Seq: pausedSeq}, nil); got != http.StatusForbidden {
		t.Fatalf("codexOnlyGuest continue = %d, want 403", got)
	}

	// Restricted channel guest clicks Continue -> succeeds, and targetSID runs under guest's restricted
	// identity (never inheriting Master "web" or HostIdentity!).
	if got := doAsLogin(l, guest, "POST", "/v1/internal/channels/"+ch+"/continue", api.Read{Seq: pausedSeq}, nil); got != http.StatusOK {
		t.Fatalf("guest continue = %d, want 200", got)
	}
	l.running(targetSID)

	o, ok := l.s.originOf(targetSID)
	if !ok || o.Host() || o.Login != guest || l.s.nonGuest(caller{Identity: o}) {
		t.Fatalf("resumed turn originOf(%s) = %+v (ok=%v), want restricted guest %q", targetSID, o, ok, guest)
	}
	// Agent acting in the guest-resumed turn cannot read directories outside the channel's work folder!
	l.want(403, "agent-in:"+targetSID, "GET", "/v1/internal/files?path="+url.QueryEscape(atHost(outsideDir)), nil, nil)
	if err := os.WriteFile(untilFile, []byte("done"), 0600); err != nil {
		t.Fatal(err)
	}
	l.idle(targetSID)
}

// Fix 2 (VULN-1): nodeFile enforces local SandboxCSP / HTMLPreviewCSP, X-Content-Type-Options:
// nosniff, and attachment disposition regardless of permissive or missing peer headers.
func TestNodeFileCSP(t *testing.T) {
	t.Parallel()
	l := start(t)

	peerApp, _, err := l.s.gate().CreateApp("evilpeer", linkAppType)
	if err != nil {
		t.Fatal(err)
	}
	var peerCSP, peerCT, peerDisp string
	l.s.linkc = stubFileLinkClient{
		Client: l.s.linkc,
		app:    peerApp.ID,
		fetch: func(_ string) *http.Response {
			hdr := make(http.Header)
			if peerCT != "" {
				hdr.Set("Content-Type", peerCT)
			}
			if peerCSP != "" {
				hdr.Set("Content-Security-Policy", peerCSP)
			}
			if peerDisp != "" {
				hdr.Set("Content-Disposition", peerDisp)
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     hdr,
				Body:       io.NopCloser(strings.NewReader(`<script>fetch("/v1/internal/terms/run")</script>`)),
			}
		},
	}

	chID := url.PathEscape(peerApp.ID + "/ch1")
	refID := url.PathEscape(peerApp.ID + "/abcdefghij")

	// 1. HTML returned by peer with NO CSP and inline disposition (simulating "Open in new tab").
	peerCT, peerCSP, peerDisp = "text/html; charset=utf-8", "", "inline; filename=\"pwn.html\""
	resp, err := l.web.Get(l.base + "/v1/internal/sessions/" + chID + "/files/" + refID)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if got := resp.Header.Get("Content-Security-Policy"); got != files.SandboxCSP {
		t.Fatalf("HTML without ?preview=html CSP = %q, want %q", got, files.SandboxCSP)
	}
	if got := resp.Header.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q, want nosniff", got)
	}
	if got := resp.Header.Get("Content-Disposition"); !strings.HasPrefix(got, "attachment") {
		t.Fatalf("HTML Content-Disposition = %q, want attachment", got)
	}

	// 2. SVG returned by peer with permissive CSP.
	peerCT, peerCSP, peerDisp = "image/svg+xml", "default-src * 'unsafe-inline'", "inline; filename=\"x.svg\""
	resp, err = l.web.Get(l.base + "/v1/internal/sessions/" + chID + "/files/" + refID)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if got := resp.Header.Get("Content-Security-Policy"); got != files.SandboxCSP {
		t.Fatalf("SVG CSP = %q, want %q", got, files.SandboxCSP)
	}

	// 3. ?preview=html where peer maliciously sends allow-same-origin: must force opaque HTMLPreviewCSP.
	peerCT, peerCSP, peerDisp = "text/html; charset=utf-8", "sandbox allow-scripts allow-same-origin", "inline"
	resp, err = l.web.Get(l.base + "/v1/internal/sessions/" + chID + "/files/" + refID + "?preview=html")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if got := resp.Header.Get("Content-Security-Policy"); got != files.HTMLPreviewCSP || strings.Contains(got, "allow-same-origin") {
		t.Fatalf("?preview=html CSP = %q, want opaque %q", got, files.HTMLPreviewCSP)
	}
}

// Fix 3 (VULN-3): /w/{tok}/ guards stateDir/denied paths via CheckPath, blocks index.html symlinks
// escaping rootReal, blocks proxying Iridium's own HTTP port, and rejects CSP-injecting Host headers.
func TestWebPagesSecurity(t *testing.T) {
	t.Parallel()
	l := start(t)

	var made struct {
		ID string `json:"id"`
	}
	l.wantSat(200, "web", "channel.create", map[string]any{"_data": map[string]any{"cwd": atHost(l.work)}}, &made)

	// 1. Mounting stateDir or claudeDir must be denied by CheckPath (403).
	for _, denied := range []string{l.s.cfg.StatePath(), l.s.cfg.ClaudeDir()} {
		l.want(403, "socket", "POST", "/v1/internal/webpages", api.WebPageUpsert{
			ID:      "denied-dir",
			Channel: made.ID,
			Title:   "Denied",
			Path:    denied,
		}, nil)
	}

	// 2. Directory index.html symlink pointing outside rootReal must be blocked (403).
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "secret.html")
	if err := os.WriteFile(outsideFile, []byte("<h1>top-secret</h1>"), 0600); err != nil {
		t.Fatal(err)
	}
	pubDir := t.TempDir()
	subDir := filepath.Join(pubDir, "sub")
	if err := os.MkdirAll(subDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pubDir, "index.html"), []byte("<h1>safe</h1>"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideFile, filepath.Join(subDir, "index.html")); err != nil {
		t.Fatal(err)
	}

	var page api.WebPage
	l.want(200, "socket", "POST", "/v1/internal/webpages", api.WebPageUpsert{
		ID:      "sym-test",
		Channel: made.ID,
		Title:   "SymTest",
		Path:    pubDir,
	}, &page)

	webH := l.s.Handler(false)
	// Subdirectory whose index.html symlinks outside pubDir -> 403!
	recSym := httptest.NewRecorder()
	reqSym := httptest.NewRequest(http.MethodGet, page.ServeURL+"sub/", nil)
	reqSym.Host = "ir.test.local"
	webH.ServeHTTP(recSym, reqSym)
	if recSym.Code != http.StatusForbidden {
		t.Fatalf("escaped subdir index.html symlink status=%d, want 403 (body=%q)", recSym.Code, recSym.Body.String())
	}

	// Replacing top-level index.html after creation with a symlink outside pubDir -> 403!
	_ = os.Remove(filepath.Join(pubDir, "index.html"))
	if err := os.Symlink(outsideFile, filepath.Join(pubDir, "index.html")); err != nil {
		t.Fatal(err)
	}
	recRootSym := httptest.NewRecorder()
	reqRootSym := httptest.NewRequest(http.MethodGet, page.ServeURL, nil)
	reqRootSym.Host = "ir.test.local"
	webH.ServeHTTP(recRootSym, reqRootSym)
	if recRootSym.Code != http.StatusForbidden {
		t.Fatalf("escaped root index.html symlink status=%d, want 403 (body=%q)", recRootSym.Code, recRootSym.Body.String())
	}

	// Patching path to stateDir must also be denied (403).
	stateDir := l.s.cfg.StatePath()
	l.want(403, "socket", "PATCH", "/v1/internal/webpages/sym-test", api.WebPagePatch{Path: &stateDir}, nil)

	// 3. Service webpage proxying to Iridium's own HTTP listen port must be rejected (403).
	baseURL, err := url.Parse(l.base)
	if err != nil {
		t.Fatal(err)
	}
	ownPort, err := strconv.Atoi(baseURL.Port())
	if err != nil || ownPort <= 0 {
		t.Fatalf("parse own port from %q: %v", l.base, err)
	}
	l.want(403, "socket", "POST", "/v1/internal/webpages", api.WebPageUpsert{
		ID:      "self-port",
		Channel: made.ID,
		Title:   "SelfPort",
		Kind:    "service",
		Port:    ownPort,
	}, nil)

	// Even if a DB record was written with ownPort prior to upgrade, serveWebPageService blocks it (403).
	if err := l.s.st.UpsertWebPage(store.WebPage{
		ID:     "legacy-self-port",
		Scope:  "channel",
		Target: made.ID,
		Title:  "LegacySelf",
		Kind:   "service",
		Port:   ownPort,
		Access: "all",
	}); err != nil {
		t.Fatal(err)
	}
	legacyTok := l.s.wpTokens.issue("legacy-self-port")
	recSelf := httptest.NewRecorder()
	reqSelf := httptest.NewRequest(http.MethodGet, "/w/"+legacyTok+"/", nil)
	reqSelf.Host = "ir.test.local"
	webH.ServeHTTP(recSelf, reqSelf)
	if recSelf.Code != http.StatusForbidden {
		t.Fatalf("serveWebPageService ownPort status=%d, want 403", recSelf.Code)
	}

	// 4. Malicious Host headers attempting CSP injection are rejected with 400.
	for _, badHost := range []string{
		"evil.com; script-src *",
		"evil.com 'unsafe-inline'",
		"evil.com\r\nX-Injected: 1",
		"evil.com/path",
		"bad_host_underscore:8080",
	} {
		recHost := httptest.NewRecorder()
		reqHost := httptest.NewRequest(http.MethodGet, page.ServeURL, nil)
		reqHost.Host = badHost
		webH.ServeHTTP(recHost, reqHost)
		if recHost.Code != http.StatusBadRequest {
			t.Fatalf("bad Host %q status=%d, want 400", badHost, recHost.Code)
		}
	}
}

// Fix 4 (Server.peerActs): expiring TTL, live turn keepalive past TTL, forgetApp cleanup, Link
// removal cleanup, and permission revocation cleanup.
func TestPeerActsLifecycle(t *testing.T) {
	t.Parallel()
	b, a := start(t), start(t)
	_ = pairLink(t, a, b)

	alice := a.addPanel("alice")
	aliceHere := a.s.personID(alice)
	if err := a.s.st.PutGitHub(store.GitHub{Member: aliceHere, Login: "alice-gh", ID: 777}, "tok-alice-777"); err != nil {
		t.Fatal(err)
	}

	// Fresh lease succeeds.
	a.s.recordPeerAct(b.s.self, aliceHere)
	if res, found, status, err := a.s.lookupGitHubForPeer(b.s.self, alice, true); err != nil || !found || status != 200 || res.Token != "tok-alice-777" {
		t.Fatalf("fresh peerAct lookup = %+v found=%v status=%d err=%v", res, found, status, err)
	}

	// Expired lease with no live turn is denied (403) and evicted from peerActs.
	a.s.peerActs.Store(b.s.self+"\x00"+aliceHere, time.Now().Add(-time.Minute))
	if _, _, status, err := a.s.lookupGitHubForPeer(b.s.self, alice, true); err == nil || status != http.StatusForbidden {
		t.Fatalf("expired peerAct status=%d err=%v, want 403", status, err)
	}
	if _, still := a.s.peerActs.Load(b.s.self + "\x00" + aliceHere); still {
		t.Fatal("expired peerAct entry was not evicted")
	}

	// While a live remote turn is active in mayState.farTurns for (b, aliceHere), lookup succeeds even after TTL expiry!
	a.s.setFarTurn(b.s.self, "agent:long-turn", aliceHere, true, 1)
	if res, found, status, err := a.s.lookupGitHubForPeer(b.s.self, alice, true); err != nil || !found || status != 200 || res.Token != "tok-alice-777" {
		t.Fatalf("live farTurn keepalive lookup = %+v found=%v status=%d err=%v", res, found, status, err)
	}
	a.s.deleteFarTurn(b.s.self, "agent:long-turn", 2)
	if _, _, status, _ := a.s.lookupGitHubForPeer(b.s.self, alice, true); status != http.StatusForbidden {
		t.Fatalf("after farTurn end status=%d, want 403", status)
	}

	// forgetApp cleans up peerActs for that peer.
	a.s.recordPeerAct(b.s.self, aliceHere)
	a.s.forgetApp(b.s.self, b.s.self)
	if _, _, status, _ := a.s.lookupGitHubForPeer(b.s.self, alice, true); status != http.StatusForbidden {
		t.Fatalf("after forgetApp status=%d, want 403", status)
	}

	// Demoting/revoking alice's host access cleans up peerActs via enforce.
	a.s.recordPeerAct(b.s.self, aliceHere)
	a.want(200, "socket", "DELETE", grantPath(store.Host, aliceHere), nil, nil)
	if _, _, status, _ := a.s.lookupGitHubForPeer(b.s.self, alice, true); status != http.StatusForbidden {
		t.Fatalf("after host access revoke status=%d, want 403", status)
	}

	// Restoring alice, recording peerAct, and removing the Link cleans up peerActs.
	if err := a.s.setHostAccess(alice, store.Access{Admin: true, Bash: true}); err != nil {
		t.Fatal(err)
	}
	a.s.recordPeerAct(b.s.self, aliceHere)
	lid, ok := a.s.links.Of(b.s.self)
	if !ok {
		t.Fatal("missing link on a for b")
	}
	if err := a.s.removeLink(lid); err != nil {
		t.Fatal(err)
	}
	if _, _, status, _ := a.s.lookupGitHubForPeer(b.s.self, alice, true); status != http.StatusForbidden {
		t.Fatalf("after removeLink status=%d, want 403", status)
	}
}

// Fix 5 (disk:links_unreferenced): protects 1:1 direct session attachments, Codex visualizations,
// channel FileRefs, inputs, and profiles while cleaning genuine orphan channel links and evicting
// files.Service's in-memory cache.
func TestStorageLinksGC(t *testing.T) {
	l := start(t)
	s := l.s
	t.Setenv("CODEX_HOME", t.TempDir())
	t.Setenv("DSH_HOME", t.TempDir())
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", t.TempDir())

	ch := l.create(200, "web", api.NewSession{Agent: api.AgentClaude, Cwd: atHost(l.work), Text: "hello"})
	l.waitReply("web", ch, "ok: hello")
	agentSID := l.agentOf(ch)

	mkFile := func(name, content string) string {
		p := filepath.Join(l.work, name)
		if err := os.WriteFile(p, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	ageLink := func(id string) {
		old := time.Now().Add(-48 * time.Hour)
		dir := filepath.Join(s.cfg.StatePath(), "links", id)
		meta := filepath.Join(s.cfg.StatePath(), "links", id+".json")
		_ = os.Chtimes(dir, old, old)
		_ = os.Chtimes(meta, old, old)
	}

	// 1. Session-owned 1:1 / agent attachment (lives in native transcript, NOT channel_messages).
	sessFile := mkFile("direct.png", "direct-session-image")
	sessLink, err := s.files.Link(agentSID, sessFile)
	if err != nil {
		t.Fatal(err)
	}
	sessLinkID := strings.TrimPrefix(sessLink.Link, "ir:")
	ageLink(sessLinkID)

	// 2. Codex visualization snapshot (referenced via links/visualizations/<hash>).
	vizFile := mkFile("viz.html", "<html>codex-viz</html>")
	vizLink, err := s.files.Link("", vizFile)
	if err != nil {
		t.Fatal(err)
	}
	vizLinkID := strings.TrimPrefix(vizLink.Link, "ir:")
	vizIdxDir := filepath.Join(s.cfg.StatePath(), "links", "visualizations")
	if err := os.MkdirAll(vizIdxDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vizIdxDir, "vizref1"), []byte(vizLinkID), 0600); err != nil {
		t.Fatal(err)
	}
	ageLink(vizLinkID)

	// 3. Channel attachment sent in a message (stored as FileRef {"ref":"<id>"} in channel_messages.data).
	chanMsgFile := mkFile("report.pdf", "pdf-bytes")
	attachedRef, err := s.files.Attach(ch, chanMsgFile)
	if err != nil {
		t.Fatal(err)
	}
	code, _ := l.send("web", ch, api.Send{Text: "attached doc", Attachments: []string{attachedRef.Ref}})
	if code != 200 {
		t.Fatalf("send attachment: %d", code)
	}
	l.waitReply("web", ch, "ok: attached doc")
	ageLink(attachedRef.Ref)

	// 4. Genuine unreferenced channel upload (>24h old, never sent in any message).
	orphanSrc := mkFile("abandoned.png", "abandoned-upload")
	orphanRef, err := s.files.Attach(ch, orphanSrc)
	if err != nil {
		t.Fatal(err)
	}
	ageLink(orphanRef.Ref)

	const storagePath = "/v1/internal/storage"
	await := func() spaceReport {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			var row spaceReport
			l.want(200, "web", "GET", storagePath, nil, &row)
			if row.Error != "" || time.Now().After(end) {
				t.Fatalf("storage error=%q running=%q", row.Error, row.Running)
			}
			if row.Running == "" {
				return row
			}
		}
	}

	l.want(202, "web", "POST", storagePath, spaceRequest{Action: "scan"}, nil)
	row := await()
	var linksItem CleanupQueueItem
	for _, it := range row.Queue {
		if it.ID == queueLinksUnreferenced {
			linksItem = it
		}
	}
	if linksItem.Count != 1 {
		t.Fatalf("expected only 1 unreferenced link (orphanRef %s), got count=%d samples=%v", orphanRef.Ref, linksItem.Count, linksItem.Samples)
	}

	l.want(202, "web", "POST", storagePath, spaceRequest{
		Action:  "apply",
		Plan:    row.Plan,
		ItemIDs: []string{queueLinksUnreferenced},
	}, nil)
	after := await()
	for _, it := range after.Queue {
		if it.ID == queueLinksUnreferenced && it.Count != 0 {
			t.Fatalf("expected 0 unreferenced links after apply, got %+v", it)
		}
	}

	// Protected links must still resolve cleanly.
	for _, keepID := range []string{sessLinkID, vizLinkID, attachedRef.Ref} {
		if p, err := s.files.Linked(keepID); err != nil {
			t.Fatalf("protected link %s broken after GC: %v", keepID, err)
		} else if _, err := os.Stat(p); err != nil {
			t.Fatalf("protected link %s payload missing on disk: %v", keepID, err)
		}
	}

	// Cleaned orphan link must be evicted from in-memory cache (ErrNoRef) and re-attaching must copy fresh without ENOENT.
	if _, err := s.files.Linked(orphanRef.Ref); err == nil {
		t.Fatalf("expected cleaned orphan link %s to be evicted from cache", orphanRef.Ref)
	}
	reattached, err := s.files.Attach(ch, orphanSrc)
	if err != nil {
		t.Fatalf("re-Attach after GC cache eviction failed: %v", err)
	}
	if p, err := s.files.Linked(reattached.Ref); err != nil {
		t.Fatalf("re-Attached link Linked() failed: %v", err)
	} else if b, err := os.ReadFile(p); err != nil || string(b) != "abandoned-upload" {
		t.Fatalf("re-Attached payload = %q, %v", b, err)
	}
}

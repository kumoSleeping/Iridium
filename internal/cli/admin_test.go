package cli

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/kumoSleeping/iridium/internal/agents"
	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/config"
	"github.com/kumoSleeping/iridium/internal/hub"
	"github.com/kumoSleeping/iridium/internal/platform"
	"github.com/kumoSleeping/iridium/internal/server"
	"github.com/kumoSleeping/iridium/internal/session"
	"github.com/kumoSleeping/iridium/internal/store"
	"github.com/kumoSleeping/iridium/internal/store/storetest"
	"github.com/kumoSleeping/iridium/internal/testagent"
)

// daemonFor runs a test daemon; person and agent are ir as run by a person at a terminal and by
// an agent.
func daemonFor(t *testing.T) (person, agent adminEnv) {
	t.Helper()
	// Not the session these tests run in (an agent's): ir api would say it runs there.
	for _, k := range append(agents.SessionVars(), "CLAUDECODE") {
		t.Setenv(k, "")
	}
	root := t.TempDir()
	bin := filepath.Join(root, "bin")
	os.MkdirAll(bin, 0o700)
	cfg := config.Default()
	cfg.Listen = "127.0.0.1:0"
	cfg.StateDir = filepath.Join(root, "state")
	cfg.Socket = filepath.Join(root, "run", "ir.sock")
	cfg.ClaudeHome = filepath.Join(root, "claude")
	cfg.Programs = testagent.Programs(t, bin)
	os.MkdirAll(cfg.StateDir, 0o700)
	st, err := store.Open(storetest.Seeded(t, filepath.Join(cfg.StateDir, "iridium.db")))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	h := hub.New()
	m, err := session.New(session.Options{Config: cfg, Store: st, Hub: h, Launcher: &platform.Direct{}, Exe: os.Args[0], UnitPrefix: "iridium-test-", Logf: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	srv := server.New(cfg, m, h, t.Logf)
	t.Cleanup(srv.Close)
	tcp, sock, err := srv.Listen()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx, tcp, sock) }()
	t.Cleanup(func() { cancel(); <-done })
	person = adminEnv{cfg: cfg, tty: true, stdin: strings.NewReader(""), client: socketClient(cfg.SocketPath())}
	agent = person
	agent.agent, agent.tty, agent.session = true, false, "the-calling-session"
	return person, agent
}

// apiAs runs ir api as e: a person, or an agent (X-Iridium-Agent).
func apiAs(as adminEnv, args ...string) (int, string, string) {
	var out, errs bytes.Buffer
	e := &env{out: &out, err: &errs, sock: as.cfg.SocketPath(), hc: as.client, agent: as.agent}
	code := cmdAPI(e, args)
	return code, out.String(), errs.String()
}

// apiRun runs ir api as e in the background, while the test plays the panel.
func apiRun(e adminEnv, args ...string) chan [3]string {
	got := make(chan [3]string, 1)
	go func() {
		code, out, errs := apiAs(e, args...)
		got <- [3]string{string(rune('0' + code)), out, errs}
	}()
	return got
}

func runAs(e adminEnv, args ...string) (int, string, string) {
	var out, errs bytes.Buffer
	code := adminCommands[args[0]](e, args[1:], &out, &errs)
	return code, out.String(), errs.String()
}

// approve answers the one pending confirmation as a panel would, and gives what that panel sees.
func approve(t *testing.T, as adminEnv, allow bool) string {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		var cs api.Needs
		as.call("GET", "/v1/internal/needs", nil, &cs)
		if len(cs.Pending) == 1 {
			var raw json.RawMessage
			if _, err := as.call("POST", "/v1/internal/needs/"+cs.Pending[0].ID, api.NeedAnswer{Allow: allow}, &raw); err != nil {
				t.Fatal(err)
			}
			return string(raw)
		}
		if time.Now().After(deadline) {
			t.Fatalf("no confirmation pending: %+v", cs)
		}
	}
}

// agentRun runs ir as an agent in the background, while the test plays the panel.
func agentRun(e adminEnv, args ...string) chan [3]string {
	got := make(chan [3]string, 1)
	go func() {
		code, out, errs := runAs(e, args...)
		got <- [3]string{string(rune('0' + code)), out, errs}
	}()
	return got
}

// pairApp makes app name by pairing, the one way an app comes in (POST /v1/internal/pair), allowed by the
// person: its TOKEN.
func pairApp(t *testing.T, person adminEnv, name string) string {
	t.Helper()
	var p api.Pairing
	if _, err := person.call("POST", "/v1/internal/pair", api.PairRequest{Name: name}, &p); err != nil {
		t.Fatal(err)
	}
	var cs api.Needs
	person.call("GET", "/v1/internal/needs", nil, &cs)
	for _, c := range cs.Pending {
		if c.Code == p.Code {
			if _, err := person.call("POST", "/v1/internal/needs/"+c.ID, api.NeedAnswer{Allow: true}, nil); err != nil {
				t.Fatal(err)
			}
		}
	}
	var st api.PairState
	if _, err := person.call("GET", "/v1/internal/pair/"+p.Request, nil, &st); err != nil || st.Status != "allowed" {
		t.Fatalf("pairing %s: %+v %v", name, st, err)
	}
	return st.Token
}

func TestAdmin(t *testing.T) {
	person, agent := daemonFor(t)

	// ir token is gone: an app comes by pairing. So are the commands ir api covers.
	for _, gone := range []string{"token", "apps", "profile", "secret", "usage", "needs", "allow", "deny"} {
		if _, ok := adminCommands[gone]; ok {
			t.Errorf("ir %s is still there", gone)
		}
	}
	pairApp(t, person, "bot")
	pairApp(t, person, "bot2")

	// Invites need a public origin; then a person gets the link and an agent does not: its asks a
	// person, and --wait hears only how it went.
	if code, _, errs := apiAs(agent, "POST", "internal/invites", "name=pad"); code != 1 || !strings.Contains(errs, "ir public") {
		t.Fatalf("invite without external access: %d %q", code, errs)
	}
	if _, err := person.call("PUT", "/v1/internal/public", api.SetPublic{Origin: "https://ir.example.com"}, nil); err != nil {
		t.Fatal(err)
	}
	if code, out, _ := apiAs(person, "POST", "internal/invites", "name=pad"); code != 0 || !strings.Contains(out, "https://ir.example.com/_ir/join#") {
		t.Fatalf("invite: %d %q", code, out)
	}
	got := apiRun(agent, "POST", "internal/invites", "name=tab", "--wait")
	panel := approve(t, person, true)
	r := <-got
	if r[0] != "0" || !strings.Contains(r[1], "state: allowed") || strings.Contains(r[1]+r[2], "/_ir/join") || !strings.Contains(panel, "/_ir/join#") {
		t.Fatalf("agent invite: %q / %s", r, panel)
	}
	got = apiRun(agent, "POST", "internal/invites", "name=tab2", "--wait")
	approve(t, person, false)
	if r := <-got; r[0] != "1" || !strings.Contains(r[1], "state: denied") {
		t.Fatalf("denied: %q", r)
	}
	if code, _, errs := apiAs(person, "POST", "internal/invites", "name=a/b"); code != 1 || errs == "" {
		t.Fatalf("a bad name: %d %q", code, errs)
	}

	// The list: the host, this node's app, the apps, their logins. No secrets in it.
	code, out, _ := apiAs(agent, "internal/apps", "--json")
	if code != 0 || !strings.Contains(out, `"bot2"`) || regexp.MustCompile(`ir_[A-Za-z0-9_-]{43}`).MatchString(out) || strings.Contains(out, "#") {
		t.Fatalf("apps: %d\n%s", code, out)
	}
	var as api.Apps
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &as); err != nil {
		t.Fatal(err)
	}
	idOf := func(name string) string {
		for _, a := range as.Apps {
			if a.Name == name {
				return a.ID
			}
		}
		t.Fatalf("no app %s", name)
		return ""
	}
	bot := idOf("bot")

	// Rename, avatar, device.
	if code, out, errs := apiAs(agent, "PUT", "internal/apps/"+bot+"/profile", "name=robot"); code != 0 || !strings.Contains(out, "robot") {
		t.Fatalf("rename: %d %q %q", code, out, errs)
	}
	for name, why := range map[string]string{"bot2": "taken", "x": "letter", "主机": "reserved", "a/b": "invalid"} {
		if code, _, errs := apiAs(agent, "PUT", "internal/apps/"+bot+"/profile", "name="+name); code != 1 || !strings.Contains(errs, why) {
			t.Fatalf("rename to %s: %d %q", name, code, errs)
		}
	}
	var img bytes.Buffer
	png.Encode(&img, image.NewRGBA(image.Rect(0, 0, 40, 30)))
	if code, out, errs := apiAs(agent, "PUT", "internal/apps/"+bot+"/profile", "avatar="+base64.StdEncoding.EncodeToString(img.Bytes())); code != 0 || !strings.Contains(out, "avatar") {
		t.Fatalf("avatar: %d %q %q", code, out, errs)
	}
	if code, _, errs := apiAs(agent, "PUT", "internal/apps/"+bot+"/device", "device=phone"); code != 1 || !strings.Contains(errs, "device") {
		t.Fatalf("an app's device (it has none): %d %q", code, errs)
	}
	if code, _, _ := apiAs(agent, "PUT", "internal/apps/"+bot+"/device", "device=tablet"); code != 1 {
		t.Fatal("a device that is none")
	}

	// Remove: an app, by a person only; the host and ir_web are built in.
	if code, _, errs := apiAs(agent, "DELETE", "internal/apps/"+bot); code != 1 || errs == "" {
		t.Fatalf("an agent's rm: %d %q", code, errs)
	}
	if code, _, errs := apiAs(person, "DELETE", "internal/apps/"+bot); code != 0 {
		t.Fatalf("rm: %q", errs)
	}
	if _, out, _ := apiAs(agent, "internal/apps", "--json"); strings.Contains(out, `"robot"`) {
		t.Fatalf("removed, still listed:\n%s", out)
	}
	for _, ref := range []string{"nobody", "local", "ir_web"} {
		if code, _, _ := apiAs(person, "DELETE", "internal/apps/"+ref); code != 1 {
			t.Fatalf("removed %s", ref)
		}
	}

	// ir public: looking is anyone's; turning it on or off the daemon decides (an agent as its
	// turn's person; this one's turn is not known); choosing how, at a terminal. A person's also
	// gets this machine's one-time link; an agent's not.
	for _, e := range []adminEnv{agent, func() adminEnv { p := person; p.tty = false; return p }()} {
		code, out, _ := runAs(e, "public")
		if code != 0 || !strings.Contains(out, "地址      https://ir.example.com") {
			t.Fatalf("public's state without a terminal: %d %q", code, out)
		}
		if strings.Contains(out, "/_ir/local?code=") == e.agent {
			t.Fatalf("this machine's link (agent %v): %q", e.agent, out)
		}
		if e.agent {
			for _, args := range [][]string{{"public", "off"}, {"public", "url", "https://x.example"}, {"public", "cloudflare"}} {
				if code, _, errs := runAs(e, args...); code != 1 || !strings.Contains(errs, "in person") {
					t.Fatalf("%v by an agent of no known turn: %d %q", args, code, errs)
				}
			}
		} else if code, out, errs := runAs(e, "public", "listen", "local"); code != 0 || !strings.Contains(out, "监听      127.0.0.1") {
			t.Fatalf("public listen without a terminal: %d %q %q", code, out, errs)
		}
	}
	// What the daemon's steps work with: Iridium's own directories.
	o, err := publicOptions(person.cfg)
	if err != nil || o.Dir != filepath.Join(person.cfg.StatePath(), "cloudflared") || !strings.HasSuffix(o.UnitDir, filepath.Join("systemd", "user")) {
		t.Fatalf("public options: %+v %v", o, err)
	}
	if _, err := person.call("PUT", "/v1/internal/public", api.SetPublic{Origin: ""}, nil); err != nil {
		t.Fatal(err)
	}
	// No updater in this daemon.
	if code, _, _ := apiAs(person, "POST", "internal/update/check"); code != 1 {
		t.Fatal("update without an updater")
	}
}

// The system GitHub login is a default only for a confirmed absence of
// a binding. A refusal or an unavailable caller must not switch accounts.
func TestGitHubBindingLookup(t *testing.T) {
	t.Setenv("IR_GITHUB_USER", "")
	for _, status := range []int{http.StatusNoContent, http.StatusForbidden, http.StatusServiceUnavailable} {
		client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: status, Body: http.NoBody, Status: http.StatusText(status)}, nil
		})}
		e := adminEnv{client: client, session: "work", agent: true, stdin: strings.NewReader("")}
		if status == http.StatusNoContent {
			if _, bound, err := githubToken(e); bound || err != nil {
				t.Fatalf("missing binding: %t %v", bound, err)
			}
			continue
		}
		var out, stderr bytes.Buffer
		code := githubCredential(e, []string{"get"}, &out, &stderr)
		if code == 0 || !strings.Contains(out.String(), "quit=true") || !strings.Contains(stderr.String(), http.StatusText(status)) {
			t.Fatalf("HTTP %d: lookup failure not reported", status)
		}
	}
}

// ir in a web terminal says which (IRIDIUM_TERM): the Iridium whose terminal it is changes not
// its public address from there (kumo #73).
func TestCallSaysItsTerminal(t *testing.T) {
	for _, term := range []string{"t-abcd", ""} {
		t.Setenv("IRIDIUM_TERM", term)
		var got string
		client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			got = r.Header.Get(headerTerm)
			return &http.Response{StatusCode: 200, Body: http.NoBody}, nil
		})}
		e := adminEnv{cfg: config.Default(), client: client, tty: true, stdin: strings.NewReader("")}
		if _, err := e.call("GET", "/v1/internal/public", nil, nil); err != nil || got != term {
			t.Fatalf("IRIDIUM_TERM %q: sent %q %v", term, got, err)
		}
	}
}

// Each admin command's -h is its help, never an argument (kumo #76): ir master -h sets no Master.
func TestAdminHelp(t *testing.T) {
	person, _ := daemonFor(t)
	for _, args := range [][]string{{"invite", "-h"}, {"invite", "--help"}, {"master", "-h"}, {"master", "--help"}, {"public", "-h"}, {"login", "-h"}, {"login", "link", "-h"}, {"logout", "--help"}} {
		if r := ir(args...); r.code != 0 || !strings.Contains(r.out, "ir "+args[0]) {
			t.Errorf("ir %s: %+v", strings.Join(args, " "), r)
		}
	}
	for _, args := range [][]string{{"run", "-h"}, {"github", "-h"}} {
		if code, out, _ := runAs(person, args...); code != 0 || !strings.Contains(out, "ir "+args[0]) {
			t.Errorf("ir %s: %d %q", strings.Join(args, " "), code, out)
		}
	}
	var m api.MachineAccess
	if _, err := person.call("GET", "/v1/internal/machines/host/access", nil, &m); err != nil || m.Master != "" {
		t.Fatalf("a Master after ir master -h: %+v %v", m, err)
	}
}

// ir master with no login says who it is; ir login link gives a device link for a login, said
// plainly without the public address, never to an agent.
func TestMasterAndLoginLink(t *testing.T) {
	person, agent := daemonFor(t)
	// A login here (ir login), then this terminal as the host again.
	t.Setenv("IRIDIUM_SOCKET", person.cfg.SocketPath())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("LOCALAPPDATA", os.Getenv("XDG_STATE_HOME"))
	var out, errs bytes.Buffer
	if code := localLoginCmd("", &out, &errs); code != 0 {
		t.Fatalf("ir login: %d %s", code, errs.String())
	}
	l, ok := keptLocal(person.cfg.SocketPath())
	if !ok {
		t.Fatal("no login kept")
	}
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("LOCALAPPDATA", os.Getenv("XDG_STATE_HOME"))

	link := func(e adminEnv) (int, string, string) {
		var out, errs bytes.Buffer
		code := loginLink(e, []string{l.Name}, &out, &errs)
		return code, out.String(), errs.String()
	}
	if code, _, errs := link(agent); code != 1 || !strings.Contains(errs, "终端") {
		t.Fatalf("by an agent: %d %q", code, errs)
	}
	if code, _, errs := link(person); code != 1 || !strings.Contains(errs, "没有公网地址") {
		t.Fatalf("no public address: %d %q", code, errs)
	}
	if _, err := person.call("PUT", "/v1/internal/public", api.SetPublic{Origin: "https://ir.example.com"}, nil); err != nil {
		t.Fatal(err)
	}
	if code, out, errs := link(person); code != 0 || !strings.Contains(out, "https://ir.example.com/_ir/join#") || !strings.Contains(out, "用一次") {
		t.Fatalf("link: %d %q %q", code, out, errs)
	}

	if code, out, _ := runAs(person, "master"); code != 0 || !strings.Contains(out, "Master  none") || !strings.Contains(out, "ir master <login>") {
		t.Fatalf("ir master, none: %d %q", code, out)
	}
	if code, _, errs := runAs(person, "master", l.Name); code != 0 {
		t.Fatalf("ir master %s: %d %s", l.Name, code, errs)
	}
	var me api.Me
	if _, err := person.call("GET", "/v1/internal/me", nil, &me); err != nil {
		t.Fatal(err)
	}
	if code, out, _ := runAs(person, "master"); code != 0 || !strings.Contains(out, l.Name+" ("+me.Node+"/"+l.Login+")") {
		t.Fatalf("ir master: %d %q", code, out)
	}
}

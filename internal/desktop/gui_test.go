package desktop

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/kumoSleeping/iridium/internal/version"
)

// A plain restart is local even from a remote server page. It must not apply an
// update or change the local server setting, and a stale click must not interrupt a download.
func TestAppRestart(t *testing.T) {
	t.Setenv("IR_APP_CONFIG", filepath.Join(t.TempDir(), "app.json"))
	const server = "https://ir.example"
	if err := saveConfig(Config{NoServer: true, Servers: []Server{{URL: server}}}); err != nil {
		t.Fatal(err)
	}
	restarts := 0
	u := &ui{upd: &selfUpdate{relaunch: func() { restarts++ }}}
	u.message(nil, "ir:restart", "https://unknown.example", t.Logf)
	if restarts != 0 {
		t.Fatal("unregistered server restarted app")
	}
	u.message(nil, "ir:restart", server, t.Logf)
	if c, err := loadConfig(); err != nil || !c.NoServer || restarts != 1 {
		t.Fatalf("plain restart: starts=%d, server off=%v, error=%v", restarts, c.NoServer, err)
	}
	u.upd.st.Phase = "downloading"
	u.message(nil, "ir:restart", server, t.Logf)
	if restarts != 1 {
		t.Fatal("restart interrupted a download")
	}
}

func TestAppBetaChannel(t *testing.T) {
	t.Setenv("IR_APP_CONFIG", filepath.Join(t.TempDir(), "app.json"))
	old := version.Version
	t.Cleanup(func() { version.Version = old })
	const server = "https://ir.example"
	if err := saveConfig(Config{NoServer: true, Servers: []Server{{URL: server}}}); err != nil {
		t.Fatal(err)
	}
	u := &ui{upd: &selfUpdate{onDisk: func() string { return "" }}}
	check := func(build, choice string, want bool) {
		t.Helper()
		version.Version = build
		if choice != "" {
			u.message(nil, "ir:beta:"+choice, server, t.Logf)
		}
		c, err := loadConfig()
		if err != nil {
			t.Fatal(err)
		}
		if !c.NoServer || c.betaOn() != want || u.hello(c, server)["beta"] != want {
			t.Fatalf("build %s, choice %q: want beta %v with the local server off, got %+v", build, choice, want, c)
		}
	}
	check("v1.2.3", "", false)
	check("b.1234567", "", true)
	check("b.1234567", "off", false)
	check("v1.2.3", "on", true)

	version.Version = "dev"
	if _, ok := u.hello(Config{}, server)["beta"]; ok {
		t.Fatal("source build offered an update channel")
	}
}

func TestIsServer(t *testing.T) {
	c := Config{Servers: []Server{{URL: "https://ir.kumo.ltd"}, {URL: "http://127.0.0.1:7811"}}}
	for o, want := range map[string]bool{
		"https://ir.kumo.ltd": true, "https://IR.kumo.ltd": true, "http://ir.kumo.ltd": false, "https://ir.kumo.ltd.evil.com": false,
		"http://127.0.0.1:7811": true, "http://127.0.0.1:7810": false, "mygo://localhost": false, "": false, "null": false,
	} {
		if got := isServer(c, o); got != want {
			t.Errorf("isServer(%q) = %v", o, got)
		}
	}
}

// A link to an Iridium in the rail is that Iridium's (shown in the main window); one to any other
// site, or to this computer's when hidden from the rail, is none.
func TestRailServerOf(t *testing.T) {
	c := Config{Servers: []Server{{URL: "http://127.0.0.1:7810", Local: true}, {URL: "https://ir.kumo.ltd"}, {URL: "http://127.0.0.1:7811"}}}
	for raw, want := range map[string]string{
		"https://ir.kumo.ltd/_ir/link?code=abc":   "https://ir.kumo.ltd",
		"https://IR.kumo.ltd/#/settings/requests": "https://ir.kumo.ltd",
		"http://127.0.0.1:7811/s/1?x=1#y":         "http://127.0.0.1:7811",
		"http://127.0.0.1:7810/":                  "http://127.0.0.1:7810",
		"http://ir.kumo.ltd/":                     "",
		"https://ir.kumo.ltd.evil.com/":           "",
		"https://example.com/":                    "",
		"mygo://localhost/":                       "",
		"":                                        "",
	} {
		if got := railServerOf(c, raw); got != want {
			t.Errorf("railServerOf(%q) = %q, want %q", raw, got, want)
		}
	}
	c.NoServer = true
	if got := railServerOf(c, "http://127.0.0.1:7810/"); got != "" {
		t.Errorf("stopped local: %q", got)
	}
}

// An Iridium's page loads with the app's theme, 风味装饰, language and sidebar width (otae-c, 2026-12-07); no
// language chosen: none said, the page its own.
func TestThemedLook(t *testing.T) {
	t.Setenv("IR_APP_CONFIG", filepath.Join(t.TempDir(), "app.json"))
	if got := themed("https://ir.example.com/#/s/1"); got != "https://ir.example.com/?theme=auto&fun=0#/s/1" {
		t.Fatalf("none: %s", got)
	}
	saveConfig(Config{Theme: "dark", Fun: true, Lang: "en", SidebarW: 300})
	if got := themed("https://ir.example.com/?a=1"); got != "https://ir.example.com/?a=1&theme=dark&fun=1&lang=en&sw=300" {
		t.Fatalf("set: %s", got)
	}
}

// paneIn picks the pane each window with a rail shows (home or an Iridium's), each window its own,
// instead of always returning the first server added.
func TestPaneIn(t *testing.T) {
	oneW, twoW, otherW := &mygo.Window{}, &mygo.Window{}, &mygo.Window{}
	home, home2 := &pane{name: homeName, win: oneW}, &pane{name: homeName, win: twoW}
	first := &pane{name: "w1", win: oneW}
	second := &pane{name: "w2", win: oneW}
	there := &pane{name: "w3", win: twoW}
	one := &mainWin{win: oneW, home: home, panes: map[string]*pane{"https://a.example": first, "https://b.example": second}, shown: "https://b.example"}
	two := &mainWin{win: twoW, home: home2, panes: map[string]*pane{"https://a.example": there}, shown: "https://a.example"}
	u := &ui{main: one, mains: []*mainWin{one, two}, panes: []*pane{first, second, there}}
	if got := u.paneIn(oneW); got != second {
		t.Fatalf("shown second: got %v, want second", got)
	}
	one.shown = ""
	if got := u.paneIn(oneW); got != home {
		t.Fatalf("shown home: got %v, want home", got)
	}
	if got := u.paneIn(twoW); got != there {
		t.Fatalf("another window: got %v", got)
	}
	if got := u.paneIn(otherW); got != nil {
		t.Fatalf("other window: got %v, want nil", got)
	}
}

func TestHomeHelloRestoresConsoleInItsWindow(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", home)
	t.Setenv("LOCALAPPDATA", home)
	t.Setenv("IR_APP_CONFIG", filepath.Join(home, "app.json"))
	const target = "https://beta.example"
	c := Config{Theme: "dark", Lang: "en", Servers: []Server{{URL: target}}}
	front := &mainWin{win: &mygo.Window{}, home: &pane{}, shown: target, view: "console"}
	m := &mainWin{win: &mygo.Window{}, home: &pane{}, view: "console", focusServer: target}
	m.home.loading.Store(true)
	u := &ui{main: front, mains: []*mainWin{front, m}, upd: &selfUpdate{}}

	msg := u.homeHello(m.win, c)
	st, ok := msg["console"].(ConsoleState)
	if !ok || msg["view"] != "console" || msg["focusServer"] != target || len(st.Peers) != 1 || st.Peers[0].URL != target {
		t.Fatalf("missing console or requested peer on first load: %v", msg)
	}
	m.view = "prefs"
	if msg := u.homeHello(m.win, c); msg["view"] != "prefs" || msg["console"] == nil || msg["focusServer"] != nil {
		t.Fatalf("reload must restore preferences without reopening the peer: %v", msg)
	}
	if msg := u.homeHello(front.win, c); msg["view"] != nil || msg["console"] != nil {
		t.Fatalf("hidden home page reopened the console: %v", msg)
	}
}

func findMenuItem(items []*mygo.MenuItem, accel string) *mygo.MenuItem {
	for _, it := range items {
		if it.Accelerator == accel {
			return it
		}
		if sub := findMenuItem(it.Submenu, accel); sub != nil {
			return sub
		}
	}
	return nil
}

// Zoom menu shortcuts apply the same zoom factor to every open server pane (and home),
// regardless of which server is currently shown, and persist the updated zoom.
func TestZoomMenuAllPanes(t *testing.T) {
	t.Setenv("IR_APP_CONFIG", filepath.Join(t.TempDir(), "app.json"))
	home := &pane{name: homeName}
	first := &pane{name: "w1"}
	second := &pane{name: "w2"}
	away := &pane{name: "w3"} // another window's
	m := &mainWin{
		home:  home,
		panes: map[string]*pane{"https://a.example": first, "https://b.example": second},
		shown: "https://b.example",
	}
	u := &ui{main: m, mains: []*mainWin{m}, panes: []*pane{first, second, away}}

	type call struct {
		pane *pane
		zoom float64
	}
	ch := make(chan call, 16)
	was := zoomPane
	zoomPane = func(p *pane, z float64) { ch <- call{p, z} }
	t.Cleanup(func() { zoomPane = was })

	menu := u.menuBar()
	trigger := func(accel string, want float64) {
		t.Helper()
		it := findMenuItem(menu.Items(), accel)
		if it == nil || it.Click == nil {
			t.Fatalf("missing menu item for %s", accel)
		}
		it.Click(it, nil)
		seen := map[*pane]float64{}
		for range 4 {
			select {
			case c := <-ch:
				seen[c.pane] = c.zoom
			case <-time.After(2 * time.Second):
				t.Fatalf("%s: timed out waiting for all panes (got %d)", accel, len(seen))
			}
		}
		for _, p := range []*pane{home, first, second, away} {
			if got := seen[p]; got != want {
				t.Fatalf("%s: pane %s zoom = %v, want %v", accel, p.name, got, want)
			}
		}
		c, err := loadConfig()
		if err != nil || c.Zoom != want {
			t.Fatalf("%s: saved zoom = %v (err %v), want %v", accel, c.Zoom, err, want)
		}
	}

	trigger("CmdOrCtrl+=", 1.1)
	trigger("CmdOrCtrl+Plus", 1.2)
	trigger("CmdOrCtrl+-", 1.1)
	trigger("CmdOrCtrl+0", 1.0)
}

// A Mac's main window shows the system's three buttons at its top left, across the rail (lit,
// kumo, 2026-12-15); its other windows hide them (bare); Windows and Linux are frameless as before.
func TestWindowKeys(t *testing.T) {
	var o mygo.WindowOptions
	m := litOn("darwin", o)
	if m.TitleBarStyle != mygo.TitleBarHidden || m.HideWindowButtons || m.Frameless || m.TrafficLightPosition != nil {
		t.Fatalf("mac main: %+v", m)
	}
	if b := bareOn("darwin", o); b.TitleBarStyle != mygo.TitleBarHidden || !b.HideWindowButtons || b.TrafficLightPosition != nil {
		t.Fatalf("mac other: %+v", b)
	}
	for _, goos := range []string{"windows", "linux"} {
		if m := litOn(goos, o); !m.Frameless || m.TitleBarStyle != "" || m.HideWindowButtons || m.TrafficLightPosition != nil {
			t.Fatalf("%s: %+v", goos, m)
		}
		if railWidth(goos) != 60 {
			t.Fatalf("%s rail %v", goos, railWidth(goos))
		}
	}
}

func TestAppLogBoundedRotationAndGatewayDetectionJS(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "app.log")
	logf, closer := openAppLog(logPath)
	if closer == nil {
		t.Fatal("expected bounded writer closer")
	}
	defer closer.Close()

	// Write > 5 MiB across many calls: disk usage of app.log + app.log.1 must stay <= 8 MiB.
	chunk := strings.Repeat("x", 64<<10)
	for range 96 {
		logf("%s", chunk)
	}
	st0, err := os.Stat(logPath)
	if err != nil {
		t.Fatalf("stat app.log: %v", err)
	}
	st1, err := os.Stat(logPath + ".1")
	if err != nil {
		t.Fatalf("expected rotated app.log.1: %v", err)
	}
	if st0.Size() > appLogMaxBytes || st1.Size() > appLogMaxBytes || st0.Size()+st1.Size() > 2*appLogMaxBytes {
		t.Fatalf("unbounded log sizes: app.log=%d app.log.1=%d", st0.Size(), st1.Size())
	}

	// Verify pageJS detects missing #root (gateway 502/503 HTML) while respecting ir-starting and /_ir/ or /v1/.
	for _, want := range []string{`meta[name="ir-starting"]`, `!r){`, `/^\/(_ir|v1)(\/|$)/`, `empty page: `} {
		if !strings.Contains(pageJS, want) {
			t.Errorf("pageJS missing %q", want)
		}
	}
}

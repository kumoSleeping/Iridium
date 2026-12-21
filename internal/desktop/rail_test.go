package desktop

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	mui "github.com/egoist/mygo/ui"
)

// railTester draws m's rail of items alone, 400 by 600.
func railTester(m *mainWin, u *ui, items ...railItem) *mui.Tester {
	r := &railState{items: items, pal: railDay, zoom: 1}
	return mui.NewTester(func(c *mui.Context) {
		mui.Row(c).Fill().Children(func() { m.railView(c, u, r, false) })
	}, 400, 600)
}

// An icon dragged out of the rail and let go outside the window opens another window on it
// (kumo #185); let go inside, on nothing, nothing opens. Its menu has no 在新窗口打开 any more.
func TestRailTearOut(t *testing.T) {
	t.Setenv("IR_APP_CONFIG", filepath.Join(t.TempDir(), "app.json"))
	var torn []string
	m := &mainWin{panes: map[string]*pane{}, torn: func(a string, _ mui.Point) { torn = append(torn, a) }}
	u := &ui{}
	tt := railTester(m, u,
		railItem{url: "https://a.example", label: "a", letter: "A", loggedIn: true},
		railItem{url: "https://b.example", label: "b", letter: "B", loggedIn: true})
	tt.Frame()
	a, ok := tt.Find("a")
	if !ok {
		t.Fatalf("no icon: %v", tt.Texts())
	}
	drag := func(x, y float32) {
		tt.Press(a.X+10, a.Y+10)
		tt.Move(a.X+30, a.Y+30)
		tt.Move(x, y)
		tt.Release(x, y)
		tt.Frame()
		tt.Frame()
	}
	drag(300, 500) // inside, on nothing
	if len(torn) != 0 {
		t.Fatalf("let go inside: %v", torn)
	}
	drag(600, 200) // past the right edge
	if !slices.Equal(torn, []string{"https://a.example"}) {
		t.Fatalf("let go outside: %v", torn)
	}
	if err := tt.RightClick("a"); err != nil {
		t.Fatal(err)
	}
	if menu := strings.Join(tt.Menu(), "|"); !strings.Contains(menu, say("改名")) || strings.Contains(menu, say("在新窗口打开")) || strings.Contains(menu, say("合回主窗口")) {
		t.Fatalf("menu: %s", menu)
	}
}

// A press that activates the window can still be dragging when the page asks
// for focus. Keep the release on the rail even when the pointer has left it.
func TestRailDragOnActivation(t *testing.T) {
	t.Setenv("IR_APP_CONFIG", filepath.Join(t.TempDir(), "app.json"))
	var torn []string
	m := &mainWin{torn: func(a string, _ mui.Point) { torn = append(torn, a) }}
	m.draw.rail = &railState{pal: railDay, zoom: 1, items: []railItem{
		{url: "https://a.example", label: "a", letter: "A", loggedIn: true},
		{url: "https://b.example", label: "b", letter: "B", loggedIn: true},
	}}
	u := &ui{}
	tt := mui.NewTester(func(c *mui.Context) { m.drawIn(c, u) }, 400, 600)
	tt.SetFocused(false)
	tt.SetFocused(true)
	a, ok := tt.Find("a")
	if !ok {
		t.Fatalf("no icon: %v", tt.Texts())
	}
	tt.Press(a.X+10, a.Y+10)
	m.focusPage = true
	tt.Frame()
	if !m.focusPage {
		t.Fatal("page took focus before the press became a drag")
	}
	tt.Move(500, 200)
	if !m.focusPage {
		t.Fatal("page took focus while dragging outside the rail")
	}
	tt.Release(500, 200)
	if m.focusPage || !slices.Equal(torn, []string{"https://a.example"}) {
		t.Fatalf("after release: focus pending %v, torn %v", m.focusPage, torn)
	}
}

// Windows of one Iridium alone are gone: what an app of before kept open (away) is dropped from
// its file, those Iridiums in the window with the rail as any other.
func TestAwayDropped(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.json")
	t.Setenv("IR_APP_CONFIG", path)
	old := `{"servers":[{"url":"https://a.example"}],"away":[{"url":"https://a.example","frame":{"X":1,"Y":2,"W":800,"H":600}}]}`
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := updateConfig(func(c *Config) {}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if strings.Contains(string(b), "away") {
		t.Fatalf("kept: %s", b)
	}
}

// The rail where the app's setting has it (kumo #185, #303): down the left (the default) or along
// the top, its Iridiums in a row there; one kept at the right (no more) is at the left.
func TestRailAt(t *testing.T) {
	t.Setenv("IR_APP_CONFIG", filepath.Join(t.TempDir(), "app.json"))
	if got := (Config{}).railAt(); got != "left" {
		t.Fatalf("default: %s", got)
	}
	if got := (Config{RailAt: "sideways"}).railAt(); got != "left" {
		t.Fatalf("unknown: %s", got)
	}
	path := filepath.Join(t.TempDir(), "app.json")
	t.Setenv("IR_APP_CONFIG", path)
	if err := os.WriteFile(path, []byte(`{"servers":[],"railAt":"right"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if c, _ := loadConfig(); c.RailAt != "" || c.railAt() != "left" {
		t.Fatalf("right of before: %q", c.RailAt)
	}
	u := &ui{}
	for _, at := range []string{"left", "top"} {
		m := &mainWin{panes: map[string]*pane{}}
		m.draw = mainDraw{rail: &railState{at: at, pal: railDay, zoom: 1, items: []railItem{
			{url: "https://a.example", label: "a", letter: "A", loggedIn: true},
			{url: "https://b.example", label: "b", letter: "B", loggedIn: true}}}}
		tt := mui.NewTester(func(c *mui.Context) { m.drawIn(c, u) }, 800, 600)
		tt.Frame()
		a, okA := tt.Find("a")
		b, okB := tt.Find("b")
		if !okA || !okB {
			t.Fatalf("%s: %v", at, tt.Texts())
		}
		switch at {
		case "left":
			if a.X > 100 || b.Y <= a.Y || b.X != a.X {
				t.Fatalf("left: %+v %+v", a, b)
			}
		case "top":
			if a.Y > 50 || b.X <= a.X || b.Y != a.Y {
				t.Fatalf("top: %+v %+v", a, b)
			}
		}
	}
}

// Where a window's keys are (kumo #185): as the system has them, a Mac's at its top left in the
// portrait layout too (kumo #427); the rail hidden, its key at the top left; at the top and hidden
// in the portrait layout, that key and close alone.
func TestChromeFor(t *testing.T) {
	type c = winChrome
	for _, x := range []struct {
		goos, at         string
		hidden, portrait bool
		want             winChrome
	}{
		{"darwin", "left", false, false, c{Lights: 3}},
		{"darwin", "left", false, true, c{Lights: 3}},
		{"darwin", "top", false, false, c{Lights: 3}},
		{"darwin", "top", false, true, c{Lights: 3}},
		{"darwin", "left", true, false, c{Lights: 3, OverPage: true, Expand: true}},
		{"darwin", "left", true, true, c{Lights: 3, OverPage: true, Expand: true}},
		{"darwin", "top", true, false, c{Lights: 3, OverPage: true, Expand: true}},
		{"darwin", "top", true, true, c{Lights: 1, OverPage: true, Expand: true}},
		{"windows", "left", false, false, c{Keys: "right"}},
		{"windows", "left", false, true, c{Keys: "right"}},
		{"windows", "top", false, true, c{Keys: "right"}},
		{"linux", "left", true, true, c{Keys: "right", Expand: true}},
		{"linux", "top", true, false, c{Keys: "right", Expand: true}},
		{"linux", "top", true, true, c{Keys: "close", Expand: true}},
	} {
		if got := chromeFor(x.goos, x.at, x.hidden, x.portrait); got != x.want {
			t.Errorf("%s rail %s hidden %v portrait %v: %+v, want %+v", x.goos, x.at, x.hidden, x.portrait, got, x.want)
		}
	}
	// web/src/ui.tsx PHONE.
	for _, x := range []struct {
		w, h float32
		want bool
	}{{519, 300, true}, {520, 300, false}, {700, 900, true}, {700, 800, false}, {768, 2000, false}} {
		if got := portrait(x.w, x.h); got != x.want {
			t.Errorf("portrait %v×%v: %v", x.w, x.h, got)
		}
	}
	if lightsRoom(3, mui.TitleBar{}) != 0 || lightsRoom(3, mui.TitleBar{Left: 61}) != 68 || lightsRoom(1, mui.TitleBar{Left: 61}) != 28 {
		t.Error("lights' room")
	}
}

// A window tells its pages where their keys go and the room at their top bar's left end; the rail
// hidden, its key stands there instead of the rail.
func TestRailHiddenAndChrome(t *testing.T) {
	t.Setenv("IR_APP_CONFIG", filepath.Join(t.TempDir(), "app.json"))
	u := &ui{}
	items := []railItem{{url: "https://a.example", label: "a", letter: "A", loggedIn: true}}
	draw := func(at string, hidden bool, w, h int) (*mainWin, *mui.Tester) {
		m := &mainWin{panes: map[string]*pane{}}
		m.draw = mainDraw{zoom: 1, rail: &railState{at: at, hidden: hidden, pal: railDay, zoom: 1, items: items}}
		tt := mui.NewTester(func(c *mui.Context) { m.drawIn(c, u) }, w, h)
		tt.Frame()
		return m, tt
	}
	m, tt := draw("left", true, 1000, 700)
	if _, ok := tt.Find("a"); ok {
		t.Fatal("hidden: its icons drawn")
	}
	key, ok := tt.Find(say("展开服务器栏"))
	if !ok || key.X > 20 || key.Y > 20 {
		t.Fatalf("hidden: its key %+v %v", key, ok)
	}
	if m.told != (pageChrome{Keys: "right", Inset: 48}) {
		t.Fatalf("hidden: told %+v", m.told)
	}
	m, tt = draw("left", false, 1000, 700)
	if _, ok := tt.Find(say("展开服务器栏")); ok {
		t.Fatal("shown: the key to bring it back")
	}
	if m.told != (pageChrome{Keys: "right"}) {
		t.Fatalf("shown: told %+v", m.told)
	}
	// Narrow, the rail at the left: the page's keys at its right (Windows, Linux).
	m, _ = draw("left", false, 420, 800)
	if m.told != (pageChrome{Keys: "right"}) {
		t.Fatalf("portrait, rail left: told %+v", m.told)
	}
}

// The windows with a rail left open are kept, each its own frame and the Iridium it shows, and
// opened again at the next start; not as the app quits (its windows closing then), nor as the
// last is closed. The one frame of before is the first window's.
func TestKeepWindows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.json")
	t.Setenv("IR_APP_CONFIG", path)
	old := `{"servers":[{"url":"https://a.example"}],"current":"https://a.example","frame":{"X":10,"Y":20,"W":900,"H":700}}`
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	c, _ := loadConfig()
	if want := []WinPlace{{Frame: Frame{X: 10, Y: 20, W: 900, H: 700}, Server: "https://a.example"}}; !slices.Equal(c.Windows, want) || c.Frame != (Frame{}) {
		t.Fatalf("from before: %+v %+v", c.Windows, c.Frame)
	}
	one := &mainWin{frame: Frame{X: 1, Y: 2, W: 800, H: 600}, shown: "https://a.example"}
	two := &mainWin{frame: Frame{X: 300, Y: 40, W: 500, H: 900}, shown: "https://b.example"}
	u := &ui{mains: []*mainWin{one, two}}
	u.keepWindows()
	c, _ = loadConfig()
	if want := []WinPlace{{Frame: one.frame, Server: one.shown}, {Frame: two.frame, Server: two.shown}}; !slices.Equal(c.Windows, want) {
		t.Fatalf("kept: %+v", c.Windows)
	}
	b, _ := os.ReadFile(path)
	var top map[string]json.RawMessage
	if err := json.Unmarshal(b, &top); err != nil || top["frame"] != nil {
		t.Fatalf("the frame of before kept: %s", b)
	}
	// Quitting: the windows closing are not taken out.
	u.quitting, u.mains = true, []*mainWin{one}
	u.keepWindows()
	if c, _ = loadConfig(); len(c.Windows) != 2 {
		t.Fatalf("quitting: %+v", c.Windows)
	}
	// The last closed: kept as it was.
	u.quitting, u.mains = false, nil
	u.keepWindows()
	if c, _ = loadConfig(); len(c.Windows) != 2 {
		t.Fatalf("last closed: %+v", c.Windows)
	}
	// One closed of two: the other alone.
	u.mains = []*mainWin{two}
	u.keepWindows()
	if c, _ = loadConfig(); len(c.Windows) != 1 || c.Windows[0].Server != "https://b.example" {
		t.Fatalf("one closed: %+v", c.Windows)
	}
	if (Frame{W: 100, H: 100}).or(defaultFrame) != defaultFrame || (Frame{W: 900, H: 700}).or(defaultFrame) != (Frame{W: 900, H: 700}) {
		t.Fatal("or")
	}
}

// The portrait layout is the pages' (web/src/ui.tsx PHONE): read from there, the rule here
// agrees at its edges; the query changed in its form fails here, to be changed with it.
func TestPortraitIsPhone(t *testing.T) {
	b, err := os.ReadFile("../../web/src/ui.tsx")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`export const PHONE = "\(max-width: (\d+)px\), \(max-width: (\d+)px\) and \(max-aspect-ratio: (\d+)/(\d+)\)";`).FindStringSubmatch(string(b))
	if m == nil {
		t.Fatal("web/src/ui.tsx PHONE is not the query portrait() follows: change both")
	}
	n := func(i int) float32 { v, _ := strconv.Atoi(m[i]); return float32(v) }
	narrow, mid, rw, rh := n(1), n(2), n(3), n(4)
	for _, x := range []struct {
		w, h float32
		want bool
	}{
		{narrow, 10, true}, {narrow + 1, 10, false},
		{mid, mid * rh / rw, true}, {mid, mid*rh/rw - 1, false},
		{mid + 1, 10000, false}, {narrow + 1, 10000, true},
	} {
		if got := portrait(x.w, x.h); got != x.want {
			t.Errorf("%v×%v: portrait %v, PHONE says %v", x.w, x.h, got, x.want)
		}
	}
}

// Two starts in a row open the windows kept in their order, each where it was and on its own
// Iridium, the one used last in front; what is kept after is what was kept before.
func TestRestoreWindowsTwice(t *testing.T) {
	t.Setenv("IR_APP_CONFIG", filepath.Join(t.TempDir(), "app.json"))
	kept := []WinPlace{
		{Frame: Frame{X: 10, Y: 20, W: 900, H: 700}, Server: "https://a.example"},
		{Frame: Frame{X: 400, Y: 60, W: 600, H: 800}, Server: "https://b.example"},
		{Frame: Frame{X: 50, Y: 500, W: 1000, H: 600}, Server: "https://c.example"},
	}
	if err := saveConfig(Config{RailMixed: true, Current: "https://a.example", Windows: kept, FrontWindow: 1}); err != nil {
		t.Fatal(err)
	}
	for start := range 2 {
		u := &ui{}
		open := func(f Frame) *mainWin {
			m := &mainWin{frame: f}
			u.mu.Lock()
			u.mains, u.main = append(u.mains, m), m // as newMain: the one made last in front
			u.mu.Unlock()
			return m
		}
		show := func(m *mainWin, address string) {
			u.mu.Lock()
			m.shown = address
			u.mu.Unlock()
		}
		c, _ := loadConfig()
		u.restoreWindows(c, open, show)
		if u.main != u.mains[1] {
			t.Fatalf("start %d: in front %+v", start, u.main)
		}
		u.keepWindows()
		c, _ = loadConfig()
		if !slices.Equal(c.Windows, kept) || c.FrontWindow != 1 {
			t.Fatalf("start %d: kept %+v front %d", start, c.Windows, c.FrontWindow)
		}
	}
}

// keepWindows run at once: one that looked at the windows before more were opened does not write
// its list over a later one's (kumo #185 review): the latest is kept.
func TestKeepWindowsRace(t *testing.T) {
	t.Setenv("IR_APP_CONFIG", filepath.Join(t.TempDir(), "app.json"))
	one := &mainWin{frame: Frame{W: 800, H: 600}, shown: "https://a.example"}
	u := &ui{mains: []*mainWin{one}, main: one}
	looked, goOn := make(chan struct{}), make(chan struct{})
	first := true
	keptHook = func() {
		if first { // the first to look waits, as one descheduled
			first = false
			close(looked)
			<-goOn
		}
	}
	t.Cleanup(func() { keptHook = nil })
	done := make(chan struct{})
	go func() { u.keepWindows(); done <- struct{}{} }()
	<-looked
	// Two more opened while it waits; another keeps them.
	u.mu.Lock()
	two := &mainWin{frame: Frame{X: 40, W: 700, H: 600}, shown: "https://b.example"}
	three := &mainWin{frame: Frame{X: 80, W: 600, H: 600}, shown: "https://c.example"}
	u.mains, u.main = append(u.mains, two, three), three
	u.mu.Unlock()
	go func() { u.keepWindows(); done <- struct{}{} }()
	time.Sleep(20 * time.Millisecond) // the second at the file's lock, or written already
	close(goOn)
	<-done
	<-done
	c, _ := loadConfig()
	if len(c.Windows) != 3 || c.FrontWindow != 2 {
		t.Fatalf("kept %+v front %d", c.Windows, c.FrontWindow)
	}
}

// The rail shows the app's update button directly above Inbox when downloading, ready, applying,
// or failed, and hides it when up to date. Pressing a ready update invokes restart.
func TestRailUpdateKey(t *testing.T) {
	t.Setenv("IR_APP_CONFIG", filepath.Join(t.TempDir(), "app.json"))
	var restarted atomic.Int32
	m := &mainWin{panes: map[string]*pane{}}
	u := &ui{upd: &selfUpdate{disk: "v1.3.0", relaunch: func() { restarted.Add(1) }}}
	draw := func(at string, upd updView) *mui.Tester {
		r := &railState{at: at, upd: upd, pal: railDay, zoom: 1, items: []railItem{
			{url: "https://a.example", label: "a", letter: "A", loggedIn: true},
		}}
		tt := mui.NewTester(func(c *mui.Context) {
			if at == "top" {
				mui.Column(c).Fill().Children(func() { m.railView(c, u, r, false) })
			} else {
				mui.Row(c).Fill().Children(func() { m.railView(c, u, r, false) })
			}
		}, 600, 600)
		tt.Frame()
		return tt
	}

	// Up to date: no update button in the rail.
	tt := draw("left", updView{})
	if _, ok := tt.Find(say("重启以更新到 v1.3.0")); ok {
		t.Fatal("update button shown while up to date")
	}

	// Ready (left rail): sits above Inbox; clicking restarts.
	tt = draw("left", updView{Phase: "ready", Version: "v1.3.0"})
	updEl, ok := tt.Find(say("重启以更新到 v1.3.0"))
	if !ok {
		t.Fatalf("missing ready update button: %v", tt.Texts())
	}
	hubEl, ok := tt.Find(say("收件箱与收藏"))
	if !ok {
		t.Fatal("missing inbox button")
	}
	if updEl.Y >= hubEl.Y {
		t.Fatalf("left rail: update (y=%v) must sit above inbox (y=%v)", updEl.Y, hubEl.Y)
	}
	if err := tt.Click(say("重启以更新到 v1.3.0")); err != nil {
		t.Fatal(err)
	}
	wait(t, func() bool { return restarted.Load() == 1 })

	// Ready (top rail): sits left of Inbox.
	tt = draw("top", updView{Phase: "ready", Version: "v1.3.0"})
	updEl, ok = tt.Find(say("重启以更新到 v1.3.0"))
	hubEl, okH := tt.Find(say("收件箱与收藏"))
	if !ok || !okH || updEl.X >= hubEl.X {
		t.Fatalf("top rail: update (%+v) should precede inbox (%+v)", updEl, hubEl)
	}

	// Downloading / applying / failed states render cleanly.
	tt = draw("left", updView{Phase: "downloading", Pct: 42, Version: "v1.3.0"})
	if !slices.Contains(tt.Texts(), "42%") {
		t.Fatalf("downloading texts: %v", tt.Texts())
	}
	tt = draw("left", updView{Phase: "applying", Pct: -1, Version: "v1.3.0"})
	if _, ok := tt.Find(say("更新中")); !ok {
		t.Fatalf("missing applying button: %v", tt.Texts())
	}
	tt = draw("left", updView{Phase: "failed", Error: "network down"})
	if _, ok := tt.Find(say("更新失败") + ": network down"); !ok {
		t.Fatalf("missing failed button: %v", tt.Texts())
	}
}

func TestConsoleBackTarget(t *testing.T) {
	t.Setenv("IR_APP_CONFIG", filepath.Join(t.TempDir(), "app.json"))
	c := Config{
		Current: "https://cur.example",
		Servers: []Server{
			{URL: "http://127.0.0.1:7810", Local: true},
			{URL: "https://prev.example", LoggedIn: true},
			{URL: "https://cur.example", LoggedIn: true},
			{URL: "https://out.example", LoggedIn: false},
		},
	}
	if err := saveConfig(c); err != nil {
		t.Fatal(err)
	}
	u := &ui{}
	if got := u.consoleBackTarget(c, "https://prev.example"); got != "https://prev.example" {
		t.Fatalf("valid prev: got %q", got)
	}
	if got := u.consoleBackTarget(c, "https://out.example"); got != "https://cur.example" {
		t.Fatalf("logged-out prev falls back to current: got %q", got)
	}
	if got := u.consoleBackTarget(c, ""); got != "https://cur.example" {
		t.Fatalf("empty prev falls back to current: got %q", got)
	}
	c.Current = "https://out.example"
	if err := saveConfig(c); err != nil {
		t.Fatal(err)
	}
	if got := u.consoleBackTarget(c, "https://gone.example"); got != "http://127.0.0.1:7810" {
		t.Fatalf("fallback to first valid server: got %q", got)
	}
}

package desktop

import (
	"os"
	"os/exec"
	"slices"
	"sync"
	"time"

	"github.com/egoist/mygo"
)

// Refresh the tray when the local runtime starts or stops.
func (u *ui) follow() {
	var last string
	for {
		time.Sleep(3 * time.Second)
		r, _ := RuntimeRecord()
		if r.Server != last {
			last = r.Server
			u.redraw()
		}
	}
}

// updateChanged: what the app's update shows changed (selfupdate.go): the tray, hub, and all
// server pages' App Settings state are refreshed.
func (u *ui) updateChanged() {
	u.redraw()
	c, _ := loadConfig()
	u.tellAppState(c)
}

// restartApp starts the window again on the binary on disk and quits this one; the runtime is
// another process and runs on. mygo's Relaunch starts the new one once this one has ended (its
// single-instance lock), as IRIDIUM_WAIT_PID did; on a Mac through Launch Services, the app's
// bundle as updated.
func (u *ui) restartApp() { mygo.App.Relaunch() }

// syncRuntime takes ir's service away once the settings need it no more (kumo, 2026-11-22: this
// computer's Iridium turned off, the window then only showing others); startLocal starts it.
// Looked at as the settings change.
func (u *ui) syncRuntime(logf func(string, ...any)) {
	var seen time.Time
	for ; ; time.Sleep(2 * time.Second) {
		if p, err := configPath(); err == nil {
			if t := modTime(p); !t.Equal(seen) {
				// Never interpret a failed settings read as a request to stop Link.
				c, err := loadConfig()
				if err != nil {
					logf("runtime: settings: %v", err)
					continue
				}
				seen = t
				_, running := RuntimeRecord()
				if self, err := os.Executable(); err == nil && !c.serverOn() && running {
					cmd := exec.Command(self, "stop")
					quiet(cmd)
					out, err := cmd.CombinedOutput()
					logf("runtime: ir stop: %v\n%s", err, out)
				}
			}
		}
	}
}

// keepFrame: a window opens where and as large as it was last (Config.Windows, Config.HubFrame),
// given as it is made; keep is given that as w moves and resizes.
func (u *ui) keepFrame(w *mygo.Window, keep func(Frame)) {
	var mu sync.Mutex
	var t *time.Timer
	save := func() {
		mu.Lock()
		defer mu.Unlock()
		if t != nil {
			t.Stop()
		}
		t = time.AfterFunc(700*time.Millisecond, func() {
			u.mu.Lock()
			here := slices.Contains(u.wins, w)
			u.mu.Unlock()
			if !here || w.IsMaximized() || w.IsFullScreen() || w.IsMinimized() {
				return
			}
			x, y := w.Position()
			ww, h := w.Size()
			keep(Frame{X: x, Y: y, W: ww, H: h})
		})
	}
	w.OnMove(save)
	w.OnResize(save)
}

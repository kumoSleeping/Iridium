package desktop

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kumoSleeping/iridium/internal/config"
	"github.com/kumoSleeping/iridium/internal/daemon"
)

// When a server is taken to hang: unanswered 6 looks in a row, or stopping for 15 seconds; not one
// that answers, starting for however long, nor one of before sooner than it may take to start.
func TestPulse(t *testing.T) {
	type look struct {
		n               int
		answered, known bool
		phase           string
	}
	for _, c := range []struct {
		name  string
		looks []look
		hangs bool // at the last look, never before
	}{
		{"starting for an hour", []look{{720, true, true, daemon.Starting}}, false},
		{"frozen at its start", []look{{6, false, true, daemon.Starting}}, true},
		{"frozen while serving", []look{{100, true, true, daemon.Serving}, {6, false, true, daemon.Serving}}, true},
		{"busy for a while", []look{{5, false, true, daemon.Serving}, {1, true, true, daemon.Serving}, {5, false, true, daemon.Serving}}, false},
		{"does not get to its end", []look{{9, true, true, daemon.Serving}, {16, false, true, daemon.Stopping}}, true},
		{"restarted in time", []look{{5, false, true, daemon.Serving}, {15, false, true, daemon.Stopping}, {5, false, true, daemon.Starting}, {1, true, true, daemon.Serving}, {15, false, true, daemon.Stopping}}, false},
		{"of before, starting", []look{{35, false, false, ""}}, false},
		{"of before, hanging", []look{{36, false, false, ""}}, true},
	} {
		var p pulse
		var why string
		for i, l := range c.looks {
			for n := range l.n {
				why = p.look(l.answered, l.known, l.phase)
				if last := i == len(c.looks)-1 && n == l.n-1; why != "" && !last {
					t.Errorf("%s: hangs at look %d of %+v: %s", c.name, n+1, l, why)
				}
			}
		}
		if (why != "") != c.hangs {
			t.Errorf("%s: %q", c.name, why)
		}
	}
}

// here is a configuration of its own, and a server of it, as the runtime keeps one: phase is how
// far each started goes.
func here(t *testing.T, phase string) (config.Config, *child) {
	t.Helper()
	dir, err := os.MkdirTemp("", "ir") // short: a socket's path
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	t.Setenv("IR_APP_CONFIG", filepath.Join(dir, "app.json"))
	path := filepath.Join(dir, "config.json")
	b, _ := json.Marshal(map[string]string{"stateDir": dir, "socket": filepath.Join(dir, "ir.sock"), "listen": "127.0.0.1:0"})
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("IRIDIUM_CONFIG", path)
	t.Setenv("IR_TEST_DAEMON", phase)
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	every, stop, wait := lookEvery, stopEvery, stacksWait
	lookEvery, stopEvery, stacksWait = 50*time.Millisecond, 10*time.Millisecond, 5*time.Second
	c := &child{argv: []string{testBinary}, config: path, logf: t.Logf, poll: 20 * time.Millisecond}
	t.Cleanup(func() { c.stop(); lookEvery, stopEvery, stacksWait = every, stop, wait })
	return cfg, c
}

// A server that hangs, its process there, is ended and another started: one frozen whole at its
// start or while it serves, and one that does not get to its end, which leaves its stacks.
func TestServerThatHangsStartedAgain(t *testing.T) {
	for _, phase := range []string{daemon.Starting, daemon.Serving, daemon.Stopping} {
		t.Run(phase, func(t *testing.T) {
			cfg, c := here(t, phase)
			if phase != daemon.Stopping {
				stacksWait = 100 * time.Millisecond // none come of one frozen whole
			}
			c.want(true)
			var first daemon.Entry
			until(t, "the server's entry", func() (ok bool) {
				first, ok = daemon.Read(cfg.StatePath())
				return ok && first.Phase == phase && c.pid() == first.PID
			})
			if phase != daemon.Stopping {
				freeze(t, first.PID)
			}
			until(t, "another server", func() bool {
				e, ok := daemon.Read(cfg.StatePath())
				return ok && e.PID != first.PID
			})
			if alive(first.PID) {
				t.Error("the one that hung still runs")
			}
			if phase == daemon.Stopping {
				if l, _ := filepath.Glob(filepath.Join(cfg.StatePath(), "stacks-*.txt")); len(l) == 0 {
					t.Error("no stacks of the one that hung")
				}
			}
		})
	}
}

// Another server holds the state directory: a runtime's is taken over, whether it answers or not;
// a person's (ir serve) is waited for, neither ended nor tried against again and again.
func TestStateDirectoryHeldByAnother(t *testing.T) {
	for _, phase := range []string{daemon.Serving, "foreground"} {
		t.Run(phase, func(t *testing.T) {
			cfg, c := here(t, phase)
			other := again()
			if err := other.Start(); err != nil {
				t.Fatal(err)
			}
			ended := make(chan struct{})
			go func() { _ = other.Wait(); close(ended) }()
			t.Cleanup(func() { _ = other.Process.Kill(); <-ended })
			until(t, "the other server", func() bool { e, ok := daemon.Read(cfg.StatePath()); return ok && e.PID == other.Process.Pid })
			c.want(true)
			if phase == daemon.Serving {
				until(t, "the other one taken over", func() bool { return c.pid() == other.Process.Pid })
				return
			}
			until(t, "waiting for it", func() bool { return c.state() == "运行中" && c.pid() == 0 })
			if b, _ := os.ReadFile(filepath.Join(cfg.StatePath(), "starts")); len(b) != 2 {
				t.Errorf("%d servers started, not the other one and one beside it", len(b))
			}
			if !alive(other.Process.Pid) {
				t.Fatal("the person's server ended")
			}
			_ = other.Process.Kill()
			until(t, "its own server", func() bool { e, ok := daemon.Read(cfg.StatePath()); return ok && e.PID == c.pid() })
		})
	}
}

// One runtime here: another one gives its place up when asked to, or is ended.
func TestOnlyRuntime(t *testing.T) {
	for how, code := range map[string]int{"yields": exitYielded, "stubborn": -1} {
		t.Run(how, func(t *testing.T) {
			t.Setenv("IR_APP_CONFIG", filepath.Join(t.TempDir(), "app.json"))
			was := giveWay
			t.Cleanup(func() { giveWay = was })
			if how == "stubborn" {
				giveWay = 200 * time.Millisecond
			}
			other := again("IR_TEST_RUNTIME=" + how)
			if err := other.Start(); err != nil {
				t.Fatal(err)
			}
			ended := make(chan int, 1)
			go func() { _ = other.Wait(); ended <- other.ProcessState.ExitCode() }()
			t.Cleanup(func() { _ = other.Process.Kill() })
			until(t, "the other runtime", func() bool { _, ok := RuntimeRecord(); return ok })
			unlock, err := onlyRuntime(context.Background(), t.Logf)
			if err != nil {
				t.Fatal(err)
			}
			defer unlock()
			if got := <-ended; code >= 0 && got != code || code < 0 && got == exitYielded {
				t.Error(fmt.Sprint("the other one's exit: ", got))
			}
		})
	}
}

package desktop

import (
	"errors"
	"os"
	"syscall"
	"time"

	"github.com/kumoSleeping/iridium/internal/config"
	"github.com/kumoSleeping/iridium/internal/daemon"
	"github.com/kumoSleeping/iridium/internal/platform"
)

// The watch over the server (docs/app.md "保活"). That its process is there says nothing: one stood
// still on its way to an update's restart, "运行中" here, for as long as no one ended it (2027-01-02).
// It is asked on its socket, which it answers from its start on (server.Front), and its own entry
// (internal/daemon) says whether it is stopping. One that hangs is ended, and started again as any
// that ended. Counted in looks, not by the clock: a computer that slept makes no server late.

// lookEvery is how often the server is looked at, an answer not there by the next look being none;
// stopEvery, how often while it stops; stacksWait, how long one that hangs has to write its stacks.
// Tests change them.
var (
	lookEvery  = 5 * time.Second
	stopEvery  = time.Second
	stacksWait = 3 * time.Second
)

const (
	silentLooks   = 6  // unanswered in a row (30 s): it hangs
	stoppingLooks = 15 // stopping, a second each: it hangs
	// A server of before, with no entry, does not answer while it starts.
	silentLooksUnknown = 36
)

// pulse is what the looks at one server saw.
type pulse struct{ silent, stopping int }

// look takes one look in: it answered; known, it has an entry, in phase. It gives why the server is
// to be ended, "" while it is well. One that stops is asked nothing: how long it takes is what counts.
func (p *pulse) look(answered, known bool, phase string) string {
	if known && phase == daemon.Stopping {
		p.silent = 0
		if p.stopping++; p.stopping > stoppingLooks {
			return "has not stopped"
		}
		return ""
	}
	p.stopping = 0
	p.silent++
	if answered {
		p.silent = 0
	}
	most := silentLooks
	if !known {
		most = silentLooksUnknown
	}
	if p.silent >= most {
		return "does not answer"
	}
	return ""
}

// unresponsive: enough looks went unanswered to say so.
func (p *pulse) unresponsive() bool { return p.silent >= 2 }

// watch looks at the server p till it has ended (done), and ends it when it hangs.
func (c *child) watch(p *os.Process, done <-chan struct{}) {
	if c.config == "" {
		return
	}
	// As the settings were when it started: folders changed since are the next one's.
	cfg, err := config.Load(c.config)
	var seen pulse
	wait := lookEvery
	for {
		select {
		case <-done:
			return
		case <-time.After(wait):
		}
		if wait = lookEvery; err != nil {
			cfg, err = config.Load(c.config)
			continue
		}
		began := time.Now()
		e, known := daemon.Read(cfg.StatePath())
		known = known && e.PID == p.Pid
		answered := false
		if known && e.Phase == daemon.Stopping {
			wait = stopEvery
		} else {
			answered = answersSocket(cfg.SocketPath(), lookEvery)
			wait -= time.Since(began)
		}
		why := seen.look(answered, known, e.Phase)
		c.setUnresponsive(seen.unresponsive())
		if why == "" {
			continue
		}
		c.logf("runtime: server %d %s: ended, to be started again", p.Pid, why)
		if known {
			if f := daemon.AskDump(cfg.StatePath(), p.Pid, stacksWait); f != "" {
				c.logf("runtime: where it stood: %s", f)
			}
		}
		if err := p.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			c.logf("runtime: server %d: %v", p.Pid, err)
		}
		wait = lookEvery // to be gone
	}
}

func (c *child) setUnresponsive(v bool) {
	c.mu.Lock()
	was := c.unresponsive
	c.unresponsive = v
	c.mu.Unlock()
	if was != v {
		c.changed()
	}
}

// answersSocket: does a daemon answer on its socket sock? Whatever it says, it lives. On a
// connection of its own each time: that it still accepts is part of it.
func answersSocket(sock string, wait time.Duration) bool {
	hc := socketClient(sock, wait)
	defer hc.CloseIdleConnections()
	resp, err := hc.Get("http://ir/_ir/health")
	if err != nil {
		return false
	}
	resp.Body.Close()
	return true
}

// waitEnd waits for p, the server taken over, to end: no child of this process if the runtime
// before was another one, which only Windows lets it wait for.
func waitEnd(p *os.Process) error {
	at, aerr := platform.ProcessStart(p.Pid)
	_, err := p.Wait()
	if !errors.Is(err, syscall.ECHILD) || aerr != nil {
		return err
	}
	for {
		if now, err := platform.ProcessStart(p.Pid); err != nil || now != at {
			return nil
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// heldByAnother is where the loop goes on once the server it started found another one holding the
// state directory. One of a runtime's is taken over, and watched as any: ended if it hangs. One a
// person runs in a terminal (ir serve) is left alone, and waited for. Never counted as a server that
// failed, nor tried again and again meanwhile. false: the server is no longer wanted.
func (c *child) heldByAnother() bool {
	cfg, err := config.Load(c.config)
	every := c.poll
	if every <= 0 {
		every = 2 * time.Second
	}
	if err != nil {
		return c.pause(every)
	}
	c.logf("runtime: server: another one holds %s", cfg.StatePath())
	defer c.setOutside(false)
	for c.pause(every) {
		if held, err := platform.Locked(daemon.LockFile(cfg.StatePath())); err != nil || !held {
			return true
		}
		if pid := leftServer(cfg.StatePath(), askUpdate(c.config, 3*time.Second)); pid != 0 {
			c.mu.Lock()
			if c.on && c.adopt == 0 {
				c.adopt = pid
			}
			c.mu.Unlock()
			return true
		}
		c.setOutside(true)
	}
	return false
}

func (c *child) setOutside(v bool) {
	c.mu.Lock()
	was := c.outside
	c.outside = v
	c.mu.Unlock()
	if was != v {
		c.changed()
	}
}

// pause waits for d; false: the server is no longer wanted.
func (c *child) pause(d time.Duration) bool {
	c.mu.Lock()
	on, wake := c.on, c.wake
	c.mu.Unlock()
	if !on {
		return false
	}
	select {
	case <-wake:
		return false
	case <-time.After(d):
		return true
	}
}

// Package handoff keeps the daemon's listening sockets open across a restart (docs/public.md
// "更新不断连"): the old process stops accepting but leaves them open, ends its work, and hands
// them to the new one, which accepts once it is ready. Connections made in between wait in the
// kernel's queue instead of being refused (a tunnel's error page for the person outside).
//
// Linux and macOS: the process execs the new binary in place, the sockets' descriptors kept
// (Exec). Windows: it starts the new binary and duplicates the sockets into it (Spawn); the new
// one takes them first thing (Adopt, from its init) and says so before the old one goes.
package handoff

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Starting recognizes Front's retry hint during startup. A WebSocket
// client retries in one second instead of extending its offline backoff.
func Starting(resp *http.Response) bool {
	return resp != nil && resp.StatusCode == http.StatusServiceUnavailable && resp.Header.Get("Retry-After") == "1"
}

var ErrStarting = errors.New("the Iridium is starting")

// Env names the sockets handed over: "name=<descriptor>,…" on Unix, the names on Windows (their
// protocol information comes on stdin).
const Env = "IRIDIUM_LISTEN"

// Kept is a listener whose Close stops its Accept without closing the socket, so that it can be
// handed over; Release closes it for good.
type Kept struct {
	net.Listener
	mu      sync.Mutex
	cond    *sync.Cond
	stopped bool
	active  int // Accepts in progress
}

// Keep wraps l.
func Keep(l net.Listener) *Kept {
	k := &Kept{Listener: l}
	k.cond = sync.NewCond(&k.mu)
	return k
}

type deadliner interface{ SetDeadline(time.Time) error }

// Accept is l's, till Close.
func (k *Kept) Accept() (net.Conn, error) {
	k.mu.Lock()
	if k.stopped {
		k.mu.Unlock()
		return nil, net.ErrClosed
	}
	k.active++
	k.mu.Unlock()
	c, err := k.Listener.Accept()
	k.mu.Lock()
	k.active--
	stopped := k.stopped
	k.cond.Broadcast()
	k.mu.Unlock()
	if err != nil && stopped {
		return nil, net.ErrClosed
	}
	if c != nil && stopped {
		// Accepted as it was stopping: served all the same (the server closing will end it).
		return c, nil
	}
	return c, err
}

// Close stops accepting: an Accept in progress returns, later ones fail at once. The socket stays
// open; connections queue on it.
func (k *Kept) Close() error {
	k.mu.Lock()
	k.stopped = true
	k.mu.Unlock()
	if d, ok := k.Listener.(deadliner); ok {
		return d.SetDeadline(time.Unix(1, 0))
	}
	return errors.New("handoff: listener has no deadline")
}

// idle waits till no Accept is in progress (at most a while).
func (k *Kept) idle(wait time.Duration) bool {
	done := make(chan struct{})
	go func() {
		k.mu.Lock()
		for k.active > 0 {
			k.cond.Wait()
		}
		k.mu.Unlock()
		close(done)
	}()
	select {
	case <-done:
		return true
	case <-time.After(wait):
		return false
	}
}

// Release closes the socket for good (a unix socket's file removed, as Close would).
func (k *Kept) Release() error {
	k.Close()
	return k.Listener.Close()
}

// Socket is a socket to hand over, by name.
type Socket struct {
	Name string
	L    *Kept
}

var (
	takenMu sync.Mutex
	taken   map[string]net.Listener
)

// put records a listener handed over to this process.
func put(name string, l net.Listener) {
	takenMu.Lock()
	defer takenMu.Unlock()
	if taken == nil {
		taken = map[string]net.Listener{}
	}
	taken[name] = l
}

// Take is the listener the previous process handed over under name, once; nil when there is none
// (this is a fresh start).
func Take(name string) net.Listener {
	inherit()
	takenMu.Lock()
	defer takenMu.Unlock()
	l := taken[name]
	delete(taken, name)
	return l
}

// Drop closes what was handed over and not taken.
func Drop() {
	inherit()
	takenMu.Lock()
	defer takenMu.Unlock()
	for name, l := range taken {
		l.Close()
		delete(taken, name)
	}
}

// ErrAccepting: a socket still accepts though it was told to stop: it cannot be handed over.
var ErrAccepting = errors.New("handoff: still accepting")

// files are the sockets' own files (duplicates), each ready to hand over.
func files(socks []Socket) ([]*os.File, error) {
	var out []*os.File
	for _, s := range socks {
		k := s.L
		k.Close()
		if !k.idle(5 * time.Second) {
			closeAll(out)
			return nil, fmt.Errorf("%s: %w", s.Name, ErrAccepting)
		}
		f, err := fileOf(k.Listener)
		if err != nil {
			closeAll(out)
			return nil, err
		}
		out = append(out, f)
	}
	return out, nil
}

func fileOf(l net.Listener) (*os.File, error) {
	switch l := l.(type) {
	case *net.TCPListener:
		return l.File()
	case *net.UnixListener:
		return l.File()
	}
	return nil, errors.New("handoff: not a TCP or unix listener")
}

func closeAll(fs []*os.File) {
	for _, f := range fs {
		f.Close()
	}
}

// NextEnv names a file where a daemon that hands its sockets to another process (Windows: a
// process of its own, Spawn) writes "<its pid> <the new one's pid>": the runtime that started it
// (internal/desktop) takes the new one over instead of starting another, which would find the
// sockets and the daemon's lock taken.
const NextEnv = "IRIDIUM_SERVER_NEXT"

// nextPath is NextEnv as this process was started with, taken out of its environment: what the
// daemon starts (agents, their shells) does not carry it; the process it hands over to does
// (WithNext).
var nextPath = func() string {
	p := os.Getenv(NextEnv)
	if p != "" {
		os.Unsetenv(NextEnv)
	}
	return p
}()

// Managed reports whether this daemon was started under a runtime (NextEnv was set at launch,
// directly or carried across handover), rather than run directly in a foreground terminal.
func Managed() bool { return nextPath != "" }

// WithNext is env with NextEnv as this process was started with, if it was: for the process it
// hands over to.
func WithNext(env []string) []string {
	env = without(env, NextEnv)
	if nextPath == "" {
		return env
	}
	return append(env, NextEnv+"="+nextPath)
}

// TellNext writes that this process handed over to process next (NextEnv), if it is asked to.
func TellNext(next int) error {
	if nextPath == "" {
		return nil
	}
	return os.WriteFile(nextPath, []byte(strconv.Itoa(os.Getpid())+" "+strconv.Itoa(next)+"\n"), 0o600)
}

// ReadNext is the process that process from handed over to, as written at path (TellNext); 0 if
// none. What it read is removed.
func ReadNext(path string, from int) int {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	f := strings.Fields(string(b))
	if len(f) != 2 || f[0] != strconv.Itoa(from) {
		return 0
	}
	_ = os.Remove(path)
	next, _ := strconv.Atoi(f[1])
	return next
}

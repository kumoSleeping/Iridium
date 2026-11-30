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
	"net"
	"os"
	"sync"
	"time"
)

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

// files are the sockets' own files (duplicates), each ready to hand over.
func files(socks []Socket) ([]*os.File, error) {
	var out []*os.File
	for _, s := range socks {
		k := s.L
		k.Close()
		if !k.idle(5 * time.Second) {
			closeAll(out)
			return nil, errors.New("handoff: " + s.Name + " still accepting")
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

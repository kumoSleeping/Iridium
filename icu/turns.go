package icu

import (
	"cmp"
	"context"
	"fmt"
	"sync"
)

// Turns lets the scripts of several sessions use one screen at once: each app takes them one
// after another, different apps at the same time. An app, not a window: its windows share one
// keyboard focus, so a click in one takes the typing meant for the other.
type Turns struct {
	mu   sync.Mutex
	held map[turnKey]*turn
}

// turnKey is an app, or a window whose app is not known.
type turnKey struct {
	pid int32
	win uint32
}

type turn struct {
	who  string
	wait []chan struct{} // in the order they came
}

func keyOf(b Backend, w Window) turnKey {
	if _, one := b.(onePointer); one {
		return turnKey{}
	}
	if w.PID > 0 {
		return turnKey{pid: w.PID}
	}
	return turnKey{win: w.ID}
}

// onePointer is a backend whose every input goes through the desktop's one pointer: no two
// scripts act at once, whatever the app.
type onePointer interface{ onePointer() }

// pasting is held while the clipboard carries a text to an app.
var pasting sync.Mutex

// Take waits until w's app is free and holds it for who until free is called. waited: another
// had it meanwhile, so what was seen of it is old. The error, when ctx ends first, says who
// has it.
func (t *Turns) Take(ctx context.Context, b Backend, w Window, who string) (free func(), waited bool, err error) {
	k := keyOf(b, w)
	t.mu.Lock()
	h := t.held[k]
	if h == nil {
		if t.held == nil {
			t.held = map[turnKey]*turn{}
		}
		t.held[k] = &turn{who: who}
		t.mu.Unlock()
		return t.free(k), false, nil
	}
	mine := make(chan struct{})
	h.wait = append(h.wait, mine)
	t.mu.Unlock()
	select {
	case <-mine:
		t.mu.Lock()
		h.who = who
		t.mu.Unlock()
		return t.free(k), true, nil
	case <-ctx.Done():
	}
	t.mu.Lock()
	err = fmt.Errorf("%s is being used by %s; nothing was done there, try again shortly", cmp.Or(w.App, "the screen"), cmp.Or(h.who, "another session"))
	for i, c := range h.wait {
		if c == mine {
			h.wait = append(h.wait[:i], h.wait[i+1:]...)
			t.mu.Unlock()
			return nil, true, err
		}
	}
	t.mu.Unlock()
	t.free(k)() // it came just as ctx ended
	return nil, true, err
}

func (t *Turns) free(k turnKey) func() {
	return sync.OnceFunc(func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		h := t.held[k]
		if len(h.wait) == 0 {
			delete(t.held, k)
			return
		}
		next := h.wait[0]
		h.wait = h.wait[1:]
		close(next)
	})
}

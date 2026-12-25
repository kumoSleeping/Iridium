package icu

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestTurns(t *testing.T) {
	var turns Turns
	notes, maps := Window{ID: 1, PID: 10, App: "Notes"}, Window{ID: 3, PID: 20, App: "Maps"}
	free, waited, err := turns.Take(t.Context(), nil, notes, "Hideki")
	if err != nil || waited {
		t.Fatal(waited, err)
	}
	if other, waited, err := turns.Take(t.Context(), nil, maps, "Eito"); err != nil || waited {
		t.Fatal("another app:", waited, err)
	} else {
		other()
	}
	soon, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	notes.ID = 2
	if _, _, err := turns.Take(soon, nil, notes, "Eito"); err == nil || !strings.Contains(err.Error(), "Notes is being used by Hideki") {
		t.Fatal(err)
	}

	// Those waiting come in order.
	order := make(chan string, 2)
	for _, who := range []string{"a", "b"} {
		go func() {
			free, waited, err := turns.Take(t.Context(), nil, notes, who)
			if err != nil || !waited {
				t.Error(who, waited, err)
			}
			order <- who
			free()
		}()
		for {
			turns.mu.Lock()
			n := len(turns.held[keyOf(nil, notes)].wait)
			turns.mu.Unlock()
			if n == 1 && who == "a" || n == 2 {
				break
			}
			time.Sleep(time.Millisecond)
		}
	}
	free()
	free() // a second time does nothing
	if a, b := <-order, <-order; a != "a" || b != "b" {
		t.Fatal(a, b)
	}
	turns.mu.Lock()
	defer turns.mu.Unlock()
	if len(turns.held) != 0 {
		t.Error("still held:", turns.held)
	}
}

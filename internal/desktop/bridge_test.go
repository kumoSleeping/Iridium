package desktop

import (
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo"
)

func TestReplyQueuePerPageIsolationAndBoundedBackpressure(t *testing.T) {
	slowPage := &mygo.Page{}
	fastPage := &mygo.Page{}

	blockSlow := make(chan struct{})
	slowStarted := make(chan struct{}, 1)
	fastDone := make(chan []string, 1)

	var (
		mu      sync.Mutex
		fastGot []string
		slowGot []string
	)

	var q replyQueue
	q.evalFn = func(p *mygo.Page, js string) {
		if p == slowPage {
			select {
			case slowStarted <- struct{}{}:
			default:
			}
			<-blockSlow
			mu.Lock()
			slowGot = append(slowGot, js)
			mu.Unlock()
			return
		}
		mu.Lock()
		fastGot = append(fastGot, js)
		if len(fastGot) == 3 {
			fastDone <- slices.Clone(fastGot)
		}
		mu.Unlock()
	}

	// Start slowPage and wait until its worker is blocked inside evalFn.
	q.send(slowPage, map[string]int{"n": 0})
	select {
	case <-slowStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("slowPage worker did not start")
	}

	// Flood slowPage way past perPageReplyCap (64): must never block the caller!
	t0 := time.Now()
	for i := 1; i <= 200; i++ {
		q.send(slowPage, map[string]int{"n": i})
	}
	if d := time.Since(t0); d > 200*time.Millisecond {
		t.Fatalf("flooding wedged page blocked caller for %v", d)
	}

	// Meanwhile fastPage (#console, #hub, #tray, healthy server) receives all replies in FIFO order immediately.
	q.send(fastPage, map[string]string{"step": "one"})
	q.send(fastPage, map[string]string{"step": "two"})
	q.send(fastPage, map[string]string{"step": "three"})

	select {
	case got := <-fastDone:
		if !strings.Contains(got[0], `"one"`) || !strings.Contains(got[1], `"two"`) || !strings.Contains(got[2], `"three"`) {
			t.Fatalf("fastPage FIFO mismatch: %v", got)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("fastPage was head-of-line blocked by slowPage")
	}

	// Unblock slowPage: it should drain at most 1 (in-flight) + perPageReplyCap (newest 64) items and clean up its worker.
	close(blockSlow)
	wait(t, func() bool {
		q.mu.Lock()
		defer q.mu.Unlock()
		return len(q.pages) == 0
	})

	mu.Lock()
	defer mu.Unlock()
	if len(slowGot) != 1+perPageReplyCap {
		t.Fatalf("slowPage drained %d replies, want %d", len(slowGot), 1+perPageReplyCap)
	}
	if !strings.Contains(slowGot[len(slowGot)-1], `"n":200`) {
		t.Fatalf("expected freshest state n=200 at tail, got %s", slowGot[len(slowGot)-1])
	}
}

package codex

import (
	"slices"
	"testing"

	"github.com/kumoSleeping/iridium/internal/agent"
	"github.com/kumoSleeping/iridium/internal/fault"
)

// A Codex turn completed failed is told so, before its end.
func TestTurnFailed(t *testing.T) {
	var evs []agent.Event
	d := New(Options{Logf: t.Logf, Emit: func(e agent.Event) { evs = append(evs, e) }})
	d.Attach(func([]byte) error { return nil }, 1)
	openThread(d, "T")
	d.Feed([]byte(`{"method":"turn/started","params":{"threadId":"T","turn":{"id":"t1"}}}`), false)
	d.Feed([]byte(`{"method":"turn/completed","params":{"threadId":"T","turn":{"id":"t1","status":"failed","error":{"message":"unexpected status 401 Unauthorized","codexErrorInfo":"unauthorized"}}}}`), false)
	f, e := -1, -1
	for i, ev := range evs {
		switch v := ev.(type) {
		case agent.TurnFailed:
			if v.Why != "unexpected status 401 Unauthorized" {
				t.Errorf("why %q", v.Why)
			}
			f = i
		case agent.TurnEnd:
			e = i
		}
	}
	if f < 0 || e < 0 || f > e {
		t.Errorf("failed at %d, end at %d: %#v", f, e, evs)
	}
}

// A retry belongs to one live turn. Its next output or an interrupt ends the wait.
func TestModelRetry(t *testing.T) {
	var changes []string
	d := New(Options{Logf: t.Logf, Emit: func(e agent.Event) {
		switch e := e.(type) {
		case agent.Retry:
			changes = append(changes, e.Code)
		case agent.TurnFailed:
			t.Fatalf("retry failed the turn: %s", e.Why)
		}
	}})
	d.Attach(func([]byte) error { return nil }, 1)
	openThread(d, "T")
	feed := func(line string) { d.Feed([]byte(line), false) }
	feed(`{"method":"turn/started","params":{"threadId":"T","turn":{"id":"t1"}}}`)
	feed(`{"method":"error","params":{"threadId":"T","turnId":"old","willRetry":true,"error":{"codexErrorInfo":"serverOverloaded"}}}`)
	feed(`{"method":"error","params":{"threadId":"T","turnId":"t1","willRetry":false,"error":{"codexErrorInfo":"serverOverloaded"}}}`)
	feed(`{"method":"error","params":{"threadId":"T","turnId":"t1","willRetry":true,"error":{"codexErrorInfo":"other"}}}`)
	if len(changes) != 0 {
		t.Fatalf("spurious retry: %v", changes)
	}
	const overload = `{"method":"error","params":{"threadId":"T","turnId":"t1","willRetry":true,"error":{"message":"Reconnecting... 1/5","codexErrorInfo":"serverOverloaded"}}}`
	feed(overload)
	feed(`{"method":"item/started","params":{"threadId":"sub","turnId":"t1","item":{"type":"reasoning"}}}`)
	feed(`{"method":"item/started","params":{"threadId":"T","turnId":"t1","item":{"type":"userMessage"}}}`)
	if !slices.Equal(changes, []string{fault.ModelOverloaded.Code}) || d.State() != agent.Running {
		t.Fatalf("waiting: %v, %v", changes, d.State())
	}
	feed(`{"method":"item/started","params":{"threadId":"T","turnId":"t1","item":{"type":"reasoning"}}}`)
	feed(overload)
	feed(`{"method":"turn/completed","params":{"threadId":"T","turn":{"id":"t1","status":"interrupted"}}}`)
	if !slices.Equal(changes, []string{fault.ModelOverloaded.Code, "", fault.ModelOverloaded.Code, ""}) || d.State() != agent.Idle {
		t.Fatalf("after resuming and stopping: %v, %v", changes, d.State())
	}
}

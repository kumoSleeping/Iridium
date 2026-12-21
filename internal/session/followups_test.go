package session

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kumoSleeping/iridium/internal/agent"
	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/ctx/assemble"
)

type followupDriver struct {
	agent.Driver
	sent chan string
	err  error
}

func (d *followupDriver) Send(_ context.Context, m agent.Message) error {
	if d.err != nil {
		return d.err
	}
	d.sent <- m.ID
	return nil
}

type steeringDriver struct {
	*followupDriver
	accepted  bool
	uncertain error
	attempts  []string
}

func (d *steeringDriver) TrySteer(_ context.Context, msg agent.Message) (bool, error) {
	d.attempts = append(d.attempts, msg.ID)
	return d.accepted, d.uncertain
}

func TestOpenCodeLiveFollowups(t *testing.T) {
	for _, link := range []string{"", "linked"} {
		r := newRig(t, nil)
		id := NewInputID()
		h := r.m.newHosted(meta{ID: id, Agent: api.AgentOpenCode, Cwd: r.cwd})
		d := &steeringDriver{followupDriver: &followupDriver{Driver: h.drv, sent: make(chan string, 4)}, accepted: true}
		h.drv = d
		h.live, h.turn = true, agent.Running
		h.ready = make(chan struct{})
		close(h.ready)
		r.m.mu.Lock()
		r.m.hosted[id] = h
		r.m.mu.Unlock()
		h.show()
		first, second := NewInputID(), NewInputID()
		for _, key := range []string{first, first, second} {
			d.accepted = key == first
			_, queued, err := r.m.SendAs(t.Context(), id, key, "follow up", Call{Channel: "ch", Ir: link}, true)
			if err != nil || queued != (key == second) {
				t.Fatalf("queued=%v err=%v", queued, err)
			}
		}
		if len(d.sent) != 0 || len(d.attempts) != 2 || d.attempts[0] != first || d.attempts[1] != second {
			t.Fatal(d.attempts)
		}
		if q, err := r.store.Queued(id); err != nil || len(q) != 1 || q[0].ID != second {
			t.Fatal(q, err)
		}
		d.accepted = true
		// A declined or intentionally queued task must not block a newer live correction.
		correction := NewInputID()
		for range 2 {
			_, queued, err := r.m.SendAs(t.Context(), id, correction, "correction", Call{Channel: "ch", Ir: link}, true)
			if err != nil || queued {
				t.Fatalf("correction queued=%v err=%v", queued, err)
			}
		}
		if len(d.attempts) != 3 || d.attempts[2] != correction {
			t.Fatal(d.attempts)
		}
		if q, err := r.store.Queued(id); err != nil || len(q) != 1 || q[0].ID != second {
			t.Fatal(q, err)
		}
		if err := r.m.Steer(t.Context(), id, second); err != nil {
			t.Fatal(err)
		}
		if q, err := r.store.Queued(id); err != nil || len(q) != 0 {
			t.Fatal(q, err)
		}
		d.accepted = false
		d.uncertain = context.DeadlineExceeded
		late := NewInputID()
		_, queued, err := r.m.SendAs(t.Context(), id, late, "late", Call{Channel: "ch", Ir: link}, true)
		if err != nil || !queued {
			t.Fatal(queued, err)
		}
		if q, err := r.store.Queued(id); err != nil || len(q) != 1 || q[0].ID != late || q[0].State != "paused" {
			t.Fatal(q, err)
		}
		if err := r.m.Steer(t.Context(), id, late); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Steer uncertain err = %v, want %v", err, context.DeadlineExceeded)
		}
	}
}

func TestAgentFollowups(t *testing.T) {
	for _, a := range []api.Agent{api.AgentClaude, api.AgentCodex, api.AgentPi, api.AgentDsh, api.AgentAgy, api.AgentOpenCode} {
		for _, link := range []string{"", "linked"} {
			t.Run(string(a)+"/"+link, func(t *testing.T) { testFollowups(t, a, link) })
		}
	}
}

func testFollowups(t *testing.T, a api.Agent, link string) {
	r := newRig(t, nil)
	id := NewInputID()
	h := r.m.newHosted(meta{ID: id, Agent: a, Cwd: r.cwd})
	d := &followupDriver{Driver: h.drv, sent: make(chan string, 4)}
	h.drv = d
	h.live, h.turn = true, agent.Idle
	h.ready = make(chan struct{})
	close(h.ready)
	r.m.mu.Lock()
	r.m.hosted[id] = h
	r.m.mu.Unlock()
	h.show()
	ctx := t.Context()
	initial := NewInputID()
	got, queued, err := r.m.SendAs(ctx, id, initial, "initial task", Call{Channel: "channel", Seq: 9, Ir: link}, true)
	if err != nil || queued || got != initial || len(d.sent) != 1 || <-d.sent != initial {
		t.Fatalf("idle send: %q queued=%v err=%v", got, queued, err)
	}
	h.onEvent(agent.StateChange{State: agent.Running})
	first, second := NewInputID(), NewInputID()
	for _, key := range []string{first, first, second} {
		seq := int64(10)
		if key == second {
			seq++
		}
		got, queued, err := r.m.SendAs(ctx, id, key, "follow up", Call{Channel: "channel", Seq: seq, Ir: link}, true)
		if err != nil || got != key || queued != (a == api.AgentOpenCode) {
			t.Fatalf("send: %q queued=%v err=%v", got, queued, err)
		}
	}
	if a != api.AgentOpenCode {
		if len(d.sent) != 2 || <-d.sent != first || <-d.sent != second {
			t.Fatal("expected two distinct mid-turn inputs")
		}
		return
	}
	if len(d.sent) != 0 {
		t.Fatal("concurrent prompt")
	}
	if q, err := r.store.Queued(id); err != nil || len(q) != 2 || q[0].ID != first || q[1].ID != second {
		t.Fatalf("stored %v %v", q, err)
	}
	if err := r.m.Steer(ctx, id, first); err == nil {
		t.Fatal("forced a concurrent prompt")
	}
	for i, key := range []string{first, second} {
		h.onEvent(agent.StateChange{State: agent.Idle})
		h.onEvent(agent.TurnEnd{})
		select {
		case got := <-d.sent:
			if got != key {
				t.Fatalf("turn %d: got %s want %s", i, got, key)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("queue did not advance at turn end")
		}
		h.qmu.Lock()
		h.qmu.Unlock()
		if len(d.sent) > 0 {
			t.Fatal("two prompts released together")
		}
		h.onEvent(agent.StateChange{State: agent.Running})
	}
	if q, err := r.store.Queued(id); err != nil || len(q) != 0 {
		t.Fatalf("remaining %v %v", q, err)
	}
}

func TestOpenCodeAwaitingTurnAndSendIfRunning(t *testing.T) {
	r := newRig(t, nil)
	id := NewInputID()
	h := r.m.newHosted(meta{ID: id, Agent: api.AgentOpenCode, Cwd: r.cwd})
	d := &followupDriver{Driver: h.drv, sent: make(chan string, 4)}
	h.drv = d
	h.live, h.turn = true, agent.Idle
	h.ready = make(chan struct{})
	close(h.ready)
	r.m.mu.Lock()
	r.m.hosted[id] = h
	r.m.mu.Unlock()
	h.show()
	ctx := t.Context()

	// 1. Prompt #2 arriving right after #1 (before StateChange(Running)) must queue, not send concurrently.
	p1, p2, p3 := NewInputID(), NewInputID(), NewInputID()
	if got, queued, err := r.m.SendAs(ctx, id, p1, "one", Call{Channel: "ch", Seq: 1}, true); err != nil || queued || got != p1 {
		t.Fatalf("p1: %q queued=%v err=%v", got, queued, err)
	}
	if ok, err := r.m.SendIfRunning(ctx, id, "", assemble.Input("hint")); err != nil || ok {
		t.Fatalf("SendIfRunning while awaitingTurn: ok=%v err=%v, want false/nil", ok, err)
	}
	if got, queued, err := r.m.SendAs(ctx, id, p2, "two", Call{Channel: "ch", Seq: 2}, true); err != nil || !queued || got != p2 {
		t.Fatalf("p2 before Running: %q queued=%v err=%v", got, queued, err)
	}
	if err := r.m.Steer(ctx, id, p2); err == nil {
		t.Fatal("Steer succeeded while awaitingTurn on OpenCode")
	}
	if len(d.sent) != 1 || <-d.sent != p1 {
		t.Fatal("expected only p1 sent before turn started")
	}

	// 2. SendIfRunning while Running must also decline on OpenCode.
	h.onEvent(agent.StateChange{State: agent.Running})
	if ok, err := r.m.SendIfRunning(ctx, id, "", assemble.Input("hint")); err != nil || ok {
		t.Fatalf("SendIfRunning while Running: ok=%v err=%v, want false/nil", ok, err)
	}

	// 3. After TurnEnd releases p2 (still Idle until Running arrives), p3 must stay queued.
	h.onEvent(agent.StateChange{State: agent.Idle})
	h.onEvent(agent.TurnEnd{})
	select {
	case got := <-d.sent:
		if got != p2 {
			t.Fatalf("got %s, want p2", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("p2 was not released at turn end")
	}
	if got, queued, err := r.m.SendAs(ctx, id, p3, "three", Call{Channel: "ch", Seq: 3}, true); err != nil || !queued || got != p3 {
		t.Fatalf("p3 before Running: %q queued=%v err=%v", got, queued, err)
	}
	if len(d.sent) != 0 {
		t.Fatal("p3 was released concurrently with p2 before Running arrived")
	}

	// 4. TurnEnd without StateChange(Running) still clears awaitingTurn and advances p3.
	h.onEvent(agent.TurnEnd{})
	select {
	case got := <-d.sent:
		if got != p3 {
			t.Fatalf("got %s, want p3", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("p3 did not advance after TurnEnd")
	}

	// 5. TurnFailed clears awaitingTurn; Send error also clears awaitingTurn.
	h.onEvent(agent.TurnFailed{Why: "boom"})
	d.err = errors.New("write failed")
	p4 := NewInputID()
	if _, _, err := r.m.SendAs(ctx, id, p4, "four", Call{Channel: "ch", Seq: 4}, true); err == nil {
		t.Fatal("expected Send error")
	}
	h.mu.Lock()
	stuck := h.awaitingTurn
	h.mu.Unlock()
	if stuck {
		t.Fatal("awaitingTurn remained true after Send error")
	}
}

func TestOpenCodeAddInputFailureKeepsPausedQueue(t *testing.T) {
	r := newRig(t, nil)
	id := NewInputID()
	h := r.m.newHosted(meta{ID: id, Agent: api.AgentOpenCode, Cwd: r.cwd})
	d := &followupDriver{Driver: h.drv, sent: make(chan string, 4)}
	h.drv = d
	h.live, h.turn = true, agent.Idle
	h.ready = make(chan struct{})
	close(h.ready)
	r.m.mu.Lock()
	r.m.hosted[id] = h
	r.m.mu.Unlock()
	h.show()
	ctx := t.Context()

	// Seed a paused queued item while Running, then transition back to Idle.
	h.onEvent(agent.StateChange{State: agent.Running})
	first := NewInputID()
	if _, queued, err := r.m.SendAs(ctx, id, first, "paused item", Call{Channel: "ch", Seq: 1}, true); err != nil || !queued {
		t.Fatalf("seed queued: queued=%v err=%v", queued, err)
	}
	h.pause()
	h.onEvent(agent.StateChange{State: agent.Idle})

	// Make store reject AddInput by closing it, then confirm in-memory paused state is untouched.
	if err := r.store.Close(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.m.SendAs(ctx, id, NewInputID(), "new", Call{Channel: "ch", Seq: 2}, true); err == nil {
		t.Fatal("expected AddInput failure on closed store")
	}
	h.mu.Lock()
	stillPaused := len(h.queue) == 1 && h.queue[0].ID == first && h.queue[0].Paused
	h.mu.Unlock()
	if !stillPaused {
		t.Fatalf("paused queue mutated before AddInput succeeded: %+v", h.queue)
	}
	if len(d.sent) != 0 {
		t.Fatal("unexpected send on failed AddInput")
	}
}

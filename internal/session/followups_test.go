package session

import (
	"context"
	"testing"
	"time"

	"github.com/kumoSleeping/iridium/internal/agent"
	"github.com/kumoSleeping/iridium/internal/api"
)

type followupDriver struct {
	agent.Driver
	sent chan string
}

func (d *followupDriver) Send(_ context.Context, m agent.Message) error {
	d.sent <- m.ID
	return nil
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

package session

import (
	"testing"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
)

func TestProgramMaintenance(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	ctx := t.Context()
	id, err := r.m.Create(ctx, api.NewSession{Cwd: r.cwd, Text: "one"}, "web")
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "idle holder", func() bool { _, idle := r.m.ProgramUse(api.AgentClaude); return len(idle) == 1 })
	// Idle at preview time, but a fresh input arrived before the stop.
	h, _ := r.m.get(id)
	h.mu.Lock()
	h.givenAt = time.Now()
	h.mu.Unlock()
	if err := h.requestStop(ctx, true); err == nil {
		t.Fatal("stopped after delivery")
	}
	h.mu.Lock()
	h.givenAt = time.Time{}
	h.queue = append(h.queue, api.Queued{Paused: true})
	h.mu.Unlock()
	if err := h.requestStop(ctx, true); err == nil {
		t.Fatal("stopped with queued input")
	}
	h.mu.Lock()
	h.queue = nil
	h.mu.Unlock()
	run := func() error {
		if st, err := r.m.State(id); err != nil || st.Live {
			t.Fatal("not stopped", err)
		}
		h, _ := r.m.get(id)
		if err := h.start(ctx); err != errMaintaining {
			t.Fatal("restart during maintenance", err)
		}
		return nil
	}
	if err := r.m.Maintain(ctx, api.AgentClaude, false, run); err == nil {
		t.Fatal("stopped without confirmation")
	}
	if err := r.m.Maintain(ctx, api.AgentClaude, true, run); err != nil {
		t.Fatal(err)
	}
	if _, err := r.m.Send(ctx, id, "BUSY", "web"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "active holder", func() bool { busy, _ := r.m.ProgramUse(api.AgentClaude); return busy == 1 })
	if err := r.m.Maintain(ctx, api.AgentClaude, true, run); err == nil {
		t.Fatal("stopped active holder")
	}
}

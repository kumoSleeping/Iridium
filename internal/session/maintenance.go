package session

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/fault"
)

var errMaintaining = fault.New(fault.Busy, "agent maintenance in progress")

func (m *Manager) Program(a api.Agent) string { return m.program(a) }

// ProgramUse counts only local sessions. An in-flight start, input or approval
// must not be mistaken for an idle holder between turns.
func (m *Manager) ProgramUse(a api.Agent) (busy int, idle []*Hosted) {
	m.mu.Lock()
	var list []*Hosted
	for _, h := range m.hosted {
		if h.meta.Agent == a && h.meta.Machine == "" {
			list = append(list, h)
		}
	}
	m.mu.Unlock()
	for _, h := range list {
		if !h.qmu.TryLock() {
			busy++
			continue
		}
		if !h.startMu.TryLock() {
			h.qmu.Unlock()
			busy++
			continue
		}
		h.mu.Lock()
		if h.live || h.starting {
			if h.maintenanceIdleLocked() {
				idle = append(idle, h)
			} else {
				busy++
			}
		}
		h.mu.Unlock()
		h.startMu.Unlock()
		h.qmu.Unlock()
	}
	return
}

func (h *Hosted) maintenanceIdleLocked() bool {
	return h.caught.Load() && h.idleLocked() && len(h.queue) == 0 && !h.stopAsked && time.Since(h.givenAt) >= givenFor
}

// Maintain excludes new starts (including queued input) until the command
// finishes. A stale UI count cannot authorize stopping a busy session.
func (m *Manager) Maintain(ctx context.Context, a api.Agent, stopIdle bool, run func() error) error {
	if _, loaded := m.maintaining.LoadOrStore(a, struct{}{}); loaded {
		return errMaintaining
	}
	defer m.maintaining.Delete(a)
	m.probeMu.Lock()
	if p := m.probes[string(a)]; p != nil {
		select {
		case <-p.done:
			delete(m.probes, string(a))
		default:
			m.probeMu.Unlock()
			return errors.New("model probe running")
		}
	}
	m.probeMu.Unlock()
	busy, idle := m.ProgramUse(a)
	if busy > 0 {
		return fmt.Errorf("busy sessions: %d", busy)
	}
	if len(idle) > 0 && !stopIdle {
		return fmt.Errorf("idle sessions: %d; confirmation required", len(idle))
	}
	for _, h := range idle {
		if err := h.requestStop(ctx, true); err != nil {
			return err
		}
	}
	for _, h := range idle {
		if err := h.stopped(ctx); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return run()
}

package server

import (
	"sync"

	"github.com/kumoSleeping/iridium/internal/api"
)

// halts are the sessions whose turn going on was stopped (interrupt, stop) by another than their
// own agent: a person, another agent. Its calls it said nothing for are told as stopped, not as
// said nothing; kept till its next turn begins.
type halts struct {
	mu sync.Mutex
	m  map[string]string // session: the session that stopped it ("" a person, an app)
	// failed: session: why its turn failed, as its agent told it (session.Notice.Failed); kept
	// till its next turn begins, as m is.
	failed map[string]string
}

// fail: session id's turn just over failed, why ("" it did not).
func (h *halts) fail(id, why string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if why == "" {
		delete(h.failed, id)
		return
	}
	if h.failed == nil {
		h.failed = map[string]string{}
	}
	h.failed[id] = why
}

// why is why session id's last turn failed, as its agent told it; "" it did not, or it is not told.
func (h *halts) why(id string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.failed[id]
}

// halted: session id's turn is being stopped by session by ("" not an agent). Only one at work:
// a turn already over is not this one's to mark.
func (s *Server) halted(id, by string) {
	st, err := s.m.State(id)
	if err != nil || st.Status == api.StatusIdle {
		return
	}
	s.halts.mu.Lock()
	defer s.halts.mu.Unlock()
	if s.halts.m == nil {
		s.halts.m = map[string]string{}
	}
	s.halts.m[id] = by
}

// by is who stopped session id's turn, if one did.
func (h *halts) by(id string) (string, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	by, ok := h.m[id]
	return by, ok
}

// over: session id's next turn began.
func (h *halts) over(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.m, id)
	delete(h.failed, id)
}

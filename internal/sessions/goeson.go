package sessions

import "github.com/kumoSleeping/iridium/internal/api"

// goingOn is a session's work that goes on past its turn (api.Session.Background), as this
// Iridium was told in a channel of its own: that Iridium, which runs it, does not know the channel.
type goingOn struct {
	channel string
	proc    int // the process it goes on in: over with it
	// The connection was lost since, the record then at end: a turn may have ended unheard.
	cut bool
	end int64
}

// GoesOn is session.Manager.GoesOn for a session that Iridium runs: ch, the channel here it said
// its work goes on past its turn in; "" not, or no more. Its states say so from then on (OnGoesOn),
// as those of one run here do; what that Iridium says of its own channels stays as it is.
func (r *Remote) GoesOn(id, ch string) {
	r.mu.Lock()
	was, last := r.goesOn[id], r.last[id]
	var now goingOn
	if ch != "" && last != nil {
		now = goingOn{channel: ch, proc: last.Proc}
		if r.conn == nil {
			now.cut, now.end = true, last.End
		}
	}
	if now == was {
		r.mu.Unlock()
		return
	}
	if now.channel == "" {
		delete(r.goesOn, id)
	} else {
		r.goesOn[id] = now
	}
	r.mu.Unlock()
	if r.OnGoesOn != nil {
		r.OnGoesOn(id)
	}
}

// goesOnLocked puts on s, a state of session id's in process proc, that its work goes on past its
// turn, where it does (GoesOn): at rest, connected, that process still running. r.mu held.
func (r *Remote) goesOnLocked(s *api.Session, proc int) {
	g, ok := r.goesOn[s.ID]
	if ok && !g.cut && s.Status == api.StatusIdle && s.Live && !s.Offline && proc == g.proc {
		s.Background, s.WorkChannel = true, g.channel
	}
}

// heardLocked takes st, a state that Iridium says now, connected. The first since the connection
// was lost that has the record as far as it was then says whether a turn ran meanwhile, its end
// unheard: the record went on. What it left is not known then, and its work no longer said to go
// on. That Iridium started again reads the record from its beginning: not that far yet, nothing is
// known. r.mu held.
func (r *Remote) heardLocked(st *api.SessionState) {
	g, ok := r.goesOn[st.ID]
	if !ok || !g.cut {
		return
	}
	switch {
	case st.End > g.end || st.Proc > g.proc:
		delete(r.goesOn, st.ID)
	case st.End == g.end && st.Proc == g.proc:
		g.cut, g.end = false, 0
		r.goesOn[st.ID] = g
	}
}

// cutLocked: the connection was lost (heardLocked). r.mu held.
func (r *Remote) cutLocked() {
	for id, g := range r.goesOn {
		if st := r.last[id]; st != nil && !g.cut {
			g.cut, g.end = true, st.End
			r.goesOn[id] = g
		}
	}
}

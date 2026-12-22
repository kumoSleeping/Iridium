package session

import (
	"cmp"
	"context"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/fault"
	"github.com/kumoSleeping/iridium/internal/harness"
	"github.com/kumoSleeping/iridium/internal/place"
	"github.com/kumoSleeping/iridium/internal/store"
	"github.com/kumoSleeping/iridium/internal/transcript"
)

// ErrElsewhere: another process runs the session, so it is read-only here.
var ErrElsewhere = fault.New(fault.Elsewhere, "the session runs elsewhere")

// ErrSubagent: the session is a subagent's, which only its parent talks to: read-only here.
var ErrSubagent = fault.New(fault.Subagent, "a subagent's session is read-only; talk to its parent")

// found is the channel of id, if Iridium does not host a session of that id.
func (m *Manager) found(id string) (api.Session, *transcript.File, bool) {
	if b := m.chans.Load(); b != nil && b.one != nil {
		if s, ok := b.one(id); ok {
			return s, nil, true
		}
	}
	return api.Session{}, nil, false
}

// Called is what session or channel id goes by: the name it was given, else its title; "" for one not known.
func (m *Manager) Called(id string) string {
	var title string
	if h, err := m.get(id); err == nil {
		h.mu.Lock()
		title = h.titleLocked()
		h.mu.Unlock()
	} else if s, _, ok := m.found(id); ok {
		title = s.Title
	} else {
		return ""
	}
	return cmp.Or(m.o.Store.Named(id), title)
}

// Where is where session or channel id is, as State says it (its id, computer and folder).
func (m *Manager) Where(id string) (api.Session, bool) {
	if h, err := m.get(id); err == nil {
		h.mu.Lock()
		defer h.mu.Unlock()
		return api.Session{ID: h.id, Computer: h.meta.Machine, Cwd: h.meta.Cwd}, true
	}
	if s, _, ok := m.found(id); ok {
		return api.Session{ID: s.ID, Computer: s.Computer, Cwd: s.Cwd}, true
	}
	return api.Session{}, false
}

// Told is what State says of session id that the database does not (its title, folder and computer).
func (m *Manager) Told(id string) (title, cwd, machine string) {
	h, err := m.get(id)
	if err != nil {
		s, _, _ := m.found(id)
		return s.Title, s.Cwd, s.Computer
	}
	if f := h.transcript(); f != nil {
		title, _ = f.Title()
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return title, h.meta.Cwd, h.meta.Machine
}

// HasIR: session id's agent has an ir that reaches Iridium: one Iridium hosts.
func (m *Manager) HasIR(id string) bool {
	_, err := m.get(id)
	return err == nil
}

// SetChannels has all list the channels (docs/channels.md), each as a row with no agent (Channel).
func (m *Manager) SetChannels(all func(map[string]store.Overlay) []api.Session, one func(id string) (api.Session, bool)) {
	m.chans.Store(&channelRows{all: all, one: one})
}

type channelRows struct {
	all func(map[string]store.Overlay) []api.Session
	one func(id string) (api.Session, bool)
}

// SetChannelLast has f give the last words a session is listed with when its channel says them
// rather than its record.
func (m *Manager) SetChannelLast(f func(id string, record *api.LastSaid) (*api.LastSaid, bool)) {
	m.chanLast.Store(&f)
}

func (m *Manager) channelLast(s *api.Session) {
	f := m.chanLast.Load()
	if f == nil {
		return
	}
	last, ok := (*f)(s.ID, s.Last)
	if !ok {
		return
	}
	s.Last = last
	if last != nil {
		s.UpdatedAt = max(s.UpdatedAt, last.At)
	}
}

func (m *Manager) channels(over map[string]store.Overlay) []api.Session {
	if b := m.chans.Load(); b != nil && b.all != nil {
		return b.all(over)
	}
	return nil
}

// ListChannel puts a new channel in the list: shown, and in its folder's group.
func (m *Manager) ListChannel(id, machine, cwd, caller string, workspace int64) error {
	if _, err := m.o.Store.Show("", id); err != nil {
		return err
	}
	if workspace != 0 {
		if err := m.o.Store.Assign(id, workspace, true); err != nil {
			return err
		}
	} else {
		m.intoGroup(id, place.Key(place.Place{App: machine, Path: cwd}), caller)
	}
	m.RefreshSoon([]string{id})
	return nil
}

// Known: Iridium hosts session id, or knows channel id.
func (m *Manager) Known(id string) bool {
	if _, err := m.get(id); err == nil {
		return true
	}
	_, _, ok := m.found(id)
	return ok
}

// take returns the hosted session of id (or its agent's own id, e.g. Codex's thread).
func (m *Manager) take(_ context.Context, id string) (*Hosted, error) {
	h, err := m.get(id)
	if err != nil {
		if a := m.byAgentID(id); a != nil {
			return a, nil
		}
		return nil, err
	}
	return h, nil
}

// foreignState is the carried state of a channel row (not a hosted agent session).
func (m *Manager) foreignState(id string, over map[string]store.Overlay) (*api.SessionState, error) {
	s, f, ok := m.found(id)
	if !ok {
		return nil, ErrNotFound
	}
	o := over[id]
	if over == nil {
		o = m.o.Store.Overlay(id)
	}
	s.Name, s.Pinned, s.Workspace, s.Color = o.Name, o.Pinned, o.Workspace, api.Color(o.Color)
	r, ok, _ := m.o.Store.ShownRow(string(s.Agent), s.ID)
	s.Archived = !(ok && r.Shown)
	m.markGone(&s, s.Channel && m.channelBusy(s.ID))
	m.parentOf(&s)
	s.Own = ownOf(s, o)
	st := &api.SessionState{Session: s, Asks: []api.Ask{}, Tasks: []api.Task{}}
	if f != nil {
		st.End, _ = f.Size()
	}
	m.channelState(harness.Ref{ID: id, As: id, Agent: s.Agent, Machine: s.Computer, Cwd: s.Cwd, Found: true, Status: s.Status}, st)
	api.NameModel(st)
	return st, nil
}

// parentOf names a subagent's parent, and a session's launcher, by Iridium's id.
func (m *Manager) parentOf(s *api.Session) {
	switch {
	case s.Subagent && s.Parent != "":
		if h := m.byAgentID(s.Parent); h != nil {
			s.Parent, s.Launcher = h.id, h.id
		}
	case s.Launcher != "":
		if h := m.byAgentID(s.Launcher); h != nil {
			s.Launcher = h.id
		}
	}
}

// readable is the hosted session's transcript; nil if there is none (yet) or for a channel.
func (m *Manager) readable(id string) (*transcript.File, error) {
	if h, err := m.get(id); err == nil {
		return m.withUploads(h.transcript()), nil
	}
	_, f, ok := m.found(id)
	if !ok {
		return nil, ErrNotFound
	}
	return m.withUploads(f), nil
}

// Refresh rebuilds the list and republishes the state of each named session or channel.
func (m *Manager) Refresh(ids []string) {
	m.publishList()
	m.publishStates(ids)
}

// RefreshSoon publishes the named states first and schedules a list rebuild after.
func (m *Manager) RefreshSoon(ids []string) {
	m.publishStates(ids)
	m.publishList()
}

// publishStates sets the carried state of each session or channel of ids.
func (m *Manager) publishStates(ids []string) {
	over, _ := m.o.Store.Overlays()
	for _, id := range ids {
		if m.ctx.Err() != nil {
			return
		}
		if h, err := m.get(id); err == nil {
			h.publish()
			continue
		}
		if st, err := m.foreignState(id, over); err == nil {
			m.o.Hub.Set("session:"+id, st)
		} else {
			m.o.Hub.Delete("session:" + id)
		}
	}
}

// intoGroup puts a new session or channel in its folder's group at once.
func (m *Manager) intoGroup(id, cwd, _ string) {
	if ws := m.GroupFor(cwd); ws != 0 {
		if _, err := m.o.Store.AssignAuto(id, ws); err != nil {
			m.o.Logf("session %s: %v", id, err)
		}
	}
}

package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/coder/websocket"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/gate"
	serverlink "github.com/kumoSleeping/iridium/internal/link"
	"github.com/kumoSleeping/iridium/internal/revive"
	"github.com/kumoSleeping/iridium/internal/session"
	"github.com/kumoSleeping/iridium/internal/sessions"
	"github.com/kumoSleeping/iridium/internal/version"
)

// The sessions of agents another Iridium runs, and those this one runs for another
// (internal/sessions, docs/link.md "会话接口").

// wireSessions makes s.ss: this Iridium's own sessions, and those of the Iridiums connected
// (s.far says which); their states and drafts go to this one's pages as its own do.
func (s *Server) wireSessions() {
	local := localSessions{Manager: s.m, s: s}
	s.far = sessions.NewRouter(local)
	s.far.OnRemote = func(rm *sessions.Remote) {
		rm.Here = s.farHere
		rm.Caller = s.farCaller                                    // usagewho.go
		rm.Takes = []string{sessions.TakesIr, sessions.TakesLinks} // withAgent, linkAgent; linkThere
		rm.OnConnect = func() { s.openPending(rm) }
		rm.OnState = func(key string, v json.RawMessage) {
			s.hub.Set(key, v)
			var st api.SessionState
			if strings.HasPrefix(key, "session:") && json.Unmarshal(v, &st) == nil && st.ID != "" {
				s.keepFarState(st)
				// Its name changed there: settled in the channels here, the members read again.
				name := cmp.Or(st.AgentName, st.Nick) // st.Nick: from one before 0.2.113
				if was, ok := s.farNamed.Swap(st.ID, name); ok && was != name {
					s.ch.Renamed(st.ID, was.(string))
					s.membersChanged()
					s.cardsChanged(false)
				}
			}
		}
		rm.OnDraft = func(d api.DraftEvent) {
			switch {
			case d.Thinking:
				s.hub.Think(d.Session, d.Proc, d.N, d.At, d.Text)
			case d.Done:
				s.hub.Seal(d.Session, d.Proc, d.N)
			case d.Tool != nil:
				s.hub.DraftTool(d.Session, d.Proc, d.N, d.Tool.ID, d.Tool.Name, d.Text)
			default:
				s.hub.Draft(d.Session, d.Proc, d.N, d.Text)
			}
		}
	}
	s.ss = s.far
	s.feed = sessions.NewFeed(local)
	// A page asking for one first: made by where it is.
	provide := s.hub.Provide
	s.hub.Provide = func(key string) (any, bool) {
		if id, ok := strings.CutPrefix(key, "session:"); ok && s.far.Far(id) != "" {
			st, err := s.ss.State(id)
			return st, err == nil
		}
		if provide == nil {
			return nil, false
		}
		return provide(key)
	}
}

func (s *Server) sessionsRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/internal/link/sessions", s.linkSessions) // sessions.Path
}

// linkSessions is GET /v1/internal/link/sessions: another Iridium (A) that runs sessions for
// this one, by its own TOKEN alone, serving its calls of them till it hangs up.
func (s *Server) linkSessions(w http.ResponseWriter, r *http.Request) {
	c := callerOf(r)
	info, ok := s.gate().Endpoint(c.App)
	if c.agent || c.App == "" || c.Host() || !ok || info.Kind != gate.KindChannel || info.Type != linkAppType {
		forbid(w, errors.New("another Iridium's own TOKEN only"))
		return
	}
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer ws.CloseNow()
	ws.SetReadLimit(64 << 20)
	// Revive: once for each Iridium linked, the first time it connects past 0.2.107 (upgrade.go).
	if machine := r.Header.Get(revive.MachineHeader); machine != "" && s.st.Kept(reviveDone(c.App)) == "" {
		go s.reviveAt(c.App, machine)
	}
	rm := s.far.Remote(c.App)
	if err := rm.Attach(r.Context(), &sessions.WS{C: ws}); err != nil && r.Context().Err() == nil {
		s.logf("server: sessions of app %s: %v", c.App, err)
	}
}

// ServeSessions serves link l's Iridium (B) its calls of the sessions this one runs for it.
func (x linkLocal) ServeSessions(ctx context.Context, l serverlink.Link, c sessions.Conn) error {
	s := x.s
	return sessions.Serve(ctx, c, localSessions{Manager: s.m, s: s}, s.feed, s.hub, linkPeer{s: s, l: l}, version.Version, s.logf)
}

// linkPeer is B as this Iridium serves it (sessions.Peer).
type linkPeer struct {
	s *Server
	l serverlink.Link
}

// whose is how the sessions run for B are kept (session.DrivenKey: "<whose>/<B's ID for
// it>"): B as an app here, or the link where B is none (it shares nothing back).
func (p linkPeer) whose() string {
	if p.l.App != "" {
		return p.l.App
	}
	return "link:" + p.l.ID
}

// Owns: session id is run for B.
func (p linkPeer) Owns(id string) bool {
	return strings.HasPrefix(p.s.st.Kept(session.DrivenKey+id), p.whose()+"/")
}

// From: B, as the app its words come by here (whose), with whose call c is at B (c.Who) the
// login of it they came from: the turn's use is counted to that one, under B (session.payer),
// its name and face kept for the usage page (keepUsageName, keepCallerFace). A call that says
// none (B before 0.2.111) is of the one whose call was given to session id last. The agent sees
// the tag it always has: "[link]".
func (p linkPeer) From(id string, c session.Call) string {
	whose := p.whose()
	who := c.Who
	if len(who) > 128 || strings.ContainsRune(who, '\x1f') {
		who = ""
	}
	if who == "" {
		return session.FromLogin(whose, p.s.st.LastLogin(id, whose), "link")
	}
	name := []rune(c.Name)
	p.s.keepUsageName(api.Sender(whose, who), string(name[:min(len(name), 64)]))
	p.s.keepCallerFace(p.l.ID, whose, who, c.Face)
	return session.FromLogin(whose, who, "link")
}

// callBy is call c for origin o (whose the turn it begins is here): its Who and Name, as another
// Iridium that runs the session counts its use (session.Call; the ID as Owner has it here).
func (s *Server) callBy(c session.Call, o *gate.Identity) session.Call {
	if o == nil || o.Login == unknownOrigin {
		return c
	}
	if !o.Web() && !o.Host() && o.Login != "" {
		c.Who, c.Name = usageLogin(o.App, o.Login), cmp.Or(o.Name, o.Login)
		return c
	}
	c.Who = o.ID()
	c.Name = cmp.Or(s.Tag(c.Who), o.Name, c.Who)
	return c
}

// drivenFor is whose session id is run for (linkPeer.whose: B as an app here, or the link where
// B is none), "" none.
func (s *Server) drivenFor(id string) string {
	if s.st == nil {
		return ""
	}
	whose, _, ok := strings.Cut(s.st.Kept(session.DrivenKey+id), "/")
	if !ok {
		return ""
	}
	return whose
}

// Ir: B as a call's Ir here (session.Call): the link's ID.
func (p linkPeer) Ir() string { return p.l.ID }

// Alias: a session B named by its own ID before 0.2.108 is the one made here for it then.
func (p linkPeer) Alias(id string) string {
	if here := p.s.st.Kept(drivesKey(p.whose(), id)); here != "" {
		return here
	}
	return id
}

// Open makes a session of what B is shared as o.Login, in no channel here, in the folder o.Cwd
// (within one shared with B: linkCwd) or the one the login was shared with, or finds again the
// one it asks to carry on: one driven for it before (by B's own ID for it, before 0.2.108), or
// one that ran at this computer's executor for it (revive).
func (p linkPeer) Open(ctx context.Context, o sessions.Open) (string, error) {
	s, app := p.s, p.whose()
	off, ok := p.l.Offer(o.Login)
	if !ok {
		return "", fmt.Errorf("%w: %s is not shared", session.ErrBadRequest, o.Login)
	}
	here := ""
	if o.Resume != "" {
		switch {
		case p.Owns(o.Resume):
			here = o.Resume
		case p.Owns(p.Alias(o.Resume)):
			return o.Resume, nil // B's own ID for it: it goes on by that (Alias)
		case revive.RanFor(p.l.URL, o.Resume):
			if h, ok := s.reviveDrive(app, o.Resume, off, o.Resume); ok {
				here = h
			}
		}
		if here != "" {
			if _, err := s.ss.State(here); err != nil {
				here = ""
			}
		}
	}
	if here == "" && o.Only {
		return "", fmt.Errorf("%w: %s is no session run for it here", session.ErrNotFound, o.Resume)
	}
	if here == "" {
		// In the folder B asks, if it is in one shared with B (linkFolder); else the offer's.
		cwd := off.Cwd
		if o.Cwd != "" {
			dir, err := p.linkCwd(ctx, o.Cwd)
			if err != nil {
				return "", err
			}
			cwd = dir
		}
		host := caller{Identity: gate.HostIdentity}
		id, err := s.create(ctx, host, api.NewSession{Agent: api.Agent(off.Agent), Cwd: cwd, ForChannel: true})
		if id == "" {
			return "", err
		}
		if err != nil {
			s.logf("server: session %s run for app %s: %v", id, app, err)
		}
		here = id
		if err := s.st.Keep(session.DrivenKey+here, app+"/"+here); err != nil {
			return "", err
		}
		// The name B asked for, kept here, where its name is (docs/link.md).
		if o.Nick != "" {
			if err := s.ch.SetName(here, o.Nick); err != nil {
				s.logf("server: session %s run for app %s: its name: %v", here, app, err)
			}
		}
		s.m.Refresh([]string{here})
		if name := o.Channel; name != "" {
			if err := s.patch(ctx, here, api.SessionPatch{Name: &name}); err != nil {
				s.logf("server: session %s run for app %s: its name: %v", here, app, err)
			}
		}
		s.logf("server: session %s here runs for app %s", here, app)
	}
	s.setAsB(ctx, here, o.Model, o.Effort)
	return here, nil
}

// Close: B has done with session id, one run for it: its agent stops; the session stays, B's no
// more.
func (p linkPeer) Close(ctx context.Context, id string) error {
	if !p.Owns(id) {
		return session.ErrNotFound
	}
	if err := p.s.ss.Stop(ctx, id); err != nil && !errors.Is(err, session.ErrNotLive) {
		return err
	}
	return p.s.st.Keep(session.DrivenKey+id, "")
}

// Choices: what a session of the login shared with B may be started with here, as this
// Iridium's own add menu has it for that kind.
func (p linkPeer) Choices(ctx context.Context, login string) (api.AgentChoices, error) {
	off, ok := p.l.Offer(login)
	if !ok {
		return api.AgentChoices{}, fmt.Errorf("%w: %s is not shared", session.ErrNotFound, login)
	}
	return p.s.choicesOf(ctx, caller{Identity: gate.HostIdentity}, off.Agent, true)
}

var _ sessions.Peer = linkPeer{}
var _ serverlink.SessionsServer = linkLocal{}

// drivesKey is how a session this Iridium ran for B's session id (B's own ID for it, before
// 0.2.108) was kept: its ID here.
func drivesKey(app, id string) string { return "drives:" + app + "/" + id }

// setAsB sets on session here the model and effort B has set for it: B's to choose (kumo,
// 2026-12-05), as for a session of B's own.
func (s *Server) setAsB(ctx context.Context, here, model, effort string) {
	st, err := s.ss.State(here)
	if err != nil {
		return
	}
	if model != "" && model != st.Pick {
		if err := s.ss.SetModel(ctx, here, model); err != nil {
			s.logf("server: session %s run for another Iridium: its model %q: %v", here, model, err)
		}
	}
	if effort != "" && effort != st.Effort {
		if err := s.ss.SetEffort(ctx, here, effort); err != nil {
			s.logf("server: session %s run for another Iridium: its effort %q: %v", here, effort, err)
		}
	}
}

// errLinkOld: the Iridium is not connected, or too old to run its agents for this one (409
// offline).
var errLinkOld = fmt.Errorf("%w: that Iridium is not connected, or too old for its agents to be added here", errOffline)

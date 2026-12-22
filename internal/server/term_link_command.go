package server

import (
	"cmp"
	"net/http"
	"strings"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/gate"
	"github.com/kumoSleeping/iridium/internal/ident"
	"github.com/kumoSleeping/iridium/internal/store"
	"github.com/kumoSleeping/iridium/internal/term"
)

type linkCallback struct {
	peerApp string
	session string
	origin  gate.Identity
	termID  string
	created time.Time
}

func (s *Server) registerLinkCallback(peerApp, session string, origin gate.Identity) string {
	tok := randHex(16)
	now := time.Now()
	s.linkCbMu.Lock()
	if s.linkCallbacks == nil {
		s.linkCallbacks = map[string]linkCallback{}
	}
	for k, v := range s.linkCallbacks {
		limit := 24 * time.Hour
		if v.termID == "" {
			limit = 2 * time.Minute
		}
		if now.Sub(v.created) > limit {
			delete(s.linkCallbacks, k)
		}
	}
	s.linkCallbacks[tok] = linkCallback{peerApp: peerApp, session: session, origin: origin, created: now}
	s.linkCbMu.Unlock()
	return tok
}

func (s *Server) finishLinkRunCallback(tok, termID string, keep bool) {
	if tok == "" {
		return
	}
	s.linkCbMu.Lock()
	defer s.linkCbMu.Unlock()
	cb, ok := s.linkCallbacks[tok]
	if !ok {
		return
	}
	if !keep || termID == "" {
		delete(s.linkCallbacks, tok)
		return
	}
	cb.termID = termID
	s.linkCallbacks[tok] = cb
}

func (s *Server) dropLinkTermCallback(termID string) {
	if termID == "" {
		return
	}
	s.linkCbMu.Lock()
	for k, v := range s.linkCallbacks {
		if v.termID == termID {
			delete(s.linkCallbacks, k)
		}
	}
	s.linkCbMu.Unlock()
}

func (s *Server) lookupLinkCallback(peerApp, session, tok string) (gate.Identity, bool) {
	if peerApp == "" || session == "" || tok == "" {
		return gate.Identity{}, false
	}
	s.linkCbMu.Lock()
	cb, ok := s.linkCallbacks[tok]
	if ok {
		limit := 24 * time.Hour
		if cb.termID == "" {
			limit = 2 * time.Minute
		}
		if time.Since(cb.created) > limit {
			delete(s.linkCallbacks, tok)
			ok = false
		}
	}
	s.linkCbMu.Unlock()
	if !ok || cb.peerApp != peerApp || cb.session != session || !s.isRealInitiator(cb.origin) {
		return gate.Identity{}, false
	}
	return cb.origin, true
}

// linkCommandOf snapshots a Link agent's or human's authenticated opener. Keep
// this separately from Info.Session, which names sessions managed by this node.
func (s *Server) linkCommandOf(c caller) *term.LinkCommand {
	if c.linkCommand != nil {
		return c.linkCommand
	}
	if c.Login == "" || !s.isLinkCaller(c) {
		return nil
	}
	id, agent := strings.CutPrefix(c.Login, ident.AgentPrefix)
	if agent && id == "" {
		return nil
	}
	if !agent {
		id = ""
	}
	forWho := c.linkFor
	if !agent && forWho == "" {
		forWho = ident.PersonOf(c.App, c.Login)
	}
	return &term.LinkCommand{
		App:        c.App,
		Agent:      c.Login,
		For:        forWho,
		Holders:    c.linkHolders,
		HoldersSet: c.linkHoldersSet,
		Hops:       joinHops(s.effectiveHops(c)),
		Limited:    c.Limited,
		Session:    id,
		Callback:   c.linkCallback,
	}
}

func (s *Server) linkedCommandCaller(c *caller, t *term.Terminal, turn string) bool {
	b := t.LinkCommand
	if b == nil || t.Computer != "" || turn == "" || turn != t.Turn || c.session != b.Session {
		return false
	}
	if ended, _, _ := t.Ended(); ended {
		return false
	}
	hops := parseHops(b.Hops)
	if b.App != "" && b.App != s.self {
		hops = appendUnique(hops, b.App)
	}
	if len(hops) > maxLinkHops {
		return false
	}
	login, ok, err := s.st.Login(b.App, b.Agent)
	if err != nil || !ok || login.ApprovedAt.IsZero() {
		return false
	}
	limited := t.Limited || b.Limited
	peer := caller{
		Identity:       s.identity(b.App, b.Agent, login.Name),
		linkFor:        b.For,
		linkHolders:    b.Holders,
		linkHoldersSet: b.HoldersSet,
		hops:           joinHops(hops),
		linkCommand:    b,
	}
	peer.Limited = limited
	if s.checkMachine(peer, store.Host) != nil {
		return false
	}

	var o gate.Identity
	resolved := false
	if b.For == gate.HostID && !limited {
		o = s.identity(b.App, gate.HostID, cmp.Or(s.peerLoginName(b.App, gate.HostID, peer), gate.HostID))
		resolved = true
	} else {
		resolveOne := func(h caller) (gate.Identity, bool) {
			id, valid := s.turnIdentity(h)
			if !valid || id.App == "" || id.Login == "" || !ident.IsPerson(ident.PersonOf(id.App, id.Login)) {
				return gate.Identity{}, false
			}
			name := id.Login
			if id.App == b.App {
				name = cmp.Or(s.peerLoginName(b.App, id.Login, peer), id.Login)
			} else {
				name = cmp.Or(s.Tag(ident.PersonOf(id.App, id.Login)), id.Login)
			}
			out := s.identity(id.App, id.Login, name)
			out.Node = out.Node || id.Node
			return out, true
		}
		if id, ok := resolveOne(peer); ok {
			o, resolved = id, true
		} else {
			hs, revoked := s.holders(peer)
			if !revoked {
				for _, h := range hs {
					if id, ok := resolveOne(h); ok {
						o, resolved = id, true
						break
					}
				}
			}
		}
	}
	if !resolved {
		return false
	}
	o.Session, o.Limited = b.Session, limited
	forWho := b.For
	if forWho == "" && o.App != "" && o.Login != "" {
		forWho = ident.PersonOf(o.App, o.Login)
	}
	*c = caller{
		Identity:       o,
		agent:          c.agent || b.Session != "",
		session:        b.Session,
		via:            b.App,
		hops:           joinHops(hops),
		linkFor:        forWho,
		linkHolders:    b.Holders,
		linkHoldersSet: b.HoldersSet,
		ownTerm:        true,
		commandSocket:  true,
		commandTerm:    t.ID,
		linkCommand:    b,
	}
	return true
}

// A retained terminal can finish its credential operation after the agent
// yields. The terminal still acts for the source of the retained call.
func (s *Server) continuedCredentialCaller(r *http.Request, c *caller, t *term.Terminal, turn string) bool {
	if t == nil || t.Computer != "" || t.Session != c.session || t.Turn != turn || s.relay == nil {
		return false
	}
	if ended, _, _ := t.Ended(); ended {
		return false
	}
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/v1/internal/secrets/use":
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/internal/needs/"):
		n, ok := s.asks.lookup(strings.TrimPrefix(r.URL.Path, "/v1/internal/needs/"), false)
		if !ok || n.Kind != api.NeedSecretUse || n.CommandTerm != t.ID {
			return false
		}
	default:
		return false
	}
	b, ok := s.relay.WaitingTerminal(c.session, t.ID, turn)
	if !ok || b.Ir == "" && !s.canContinue(c.session, b) {
		return false
	}
	o, ok := (relayHost{s}).OriginOfInput(c.session, b.Input, turn)
	if !ok || !s.isRealInitiator(o) {
		return false
	}
	o.Session, o.Limited = c.session, o.Limited || t.Limited
	k := caller{Identity: o, agent: true, session: c.session, via: t.Via,
		ownTerm: true, commandSocket: true, commandTerm: t.ID}
	if s.opener(k) != t.Opener || s.termsAt(k, "") != nil {
		return false
	}
	*c = k
	return true
}

func (s *Server) waitForCredentialInCommand(c caller, n api.Need) api.Need {
	n.CommandTerm = c.commandTerm
	t := s.terms.Get(n.CommandTerm)
	if t == nil || t.LinkCommand != nil {
		return n
	}
	if call, ok := s.route.Of(n.Session, t.Turn); ok && call.Turn == t.Turn {
		n = s.bindApprovalTo(n, call)
		n.ResumeID = "" // ir run will consume the approval and finish the tracked terminal.
	}
	return n
}

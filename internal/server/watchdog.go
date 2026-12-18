package server

import (
	"cmp"
	"slices"
	"strings"

	"github.com/kumoSleeping/iridium/internal/access"
	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/gate"
	"github.com/kumoSleeping/iridium/internal/ident"
	"github.com/kumoSleeping/iridium/internal/place"
	"github.com/kumoSleeping/iridium/internal/store"
)

// turnIdentity unwraps a Link agent caller's c.linkFor envelope to the person c's turn represents.
// It returns false when a Link agent speaks for a node other than its peer or is Limited without
// a peer person. Non-Link callers return c.Identity, true.
func (s *Server) turnIdentity(c caller) (gate.Identity, bool) {
	p := c.Identity
	peerApp := ""
	if l, lp, ok := s.turnLink(c); ok {
		p = lp.Identity
		peerApp = l.App
	} else if !c.Web() && !c.Host() && c.App != "" && s.isNodeApp(c.App) {
		peerApp = c.App
	} else {
		return p, true
	}
	if strings.HasPrefix(p.Login, ident.AgentPrefix) {
		if node, login, ok := ident.Login(c.linkFor); ok && (node == peerApp || (ident.ValidNode(node) && node != s.self)) {
			p.App = node
			p.Login = login
			p.Node = true
		} else if c.Limited {
			return p, false
		} else {
			p.Login = gate.HostID
		}
	}
	return p, true
}

// errFourthHop refuses forwarding onto a fourth Iridium node (#135, #169, #176).
var errFourthHop = &access.Denied{
	What: "going on to a fourth Iridium",
	Need: access.NeedRule,
	Rule: "exceeds 3-node hop limit; connect directly with public auth",
}

func (s *Server) fourthHopErr(targetNode string, hops []string) error {
	own := s.ownName()
	target := s.nodeName(targetNode)
	names := make([]string, 0, len(hops)+2)
	for _, h := range hops {
		names = append(names, s.nodeName(h))
	}
	names = append(names, own, target)
	return errFourthHop.
		Doing("forwarding from "+own+" to "+target).
		Because("exceeds 3-node hop limit (path: "+strings.Join(names, " -> ")+"); connect directly with public auth")
}

func (s *Server) thirdHopErr(targetNode string, hops []string) error {
	own := s.ownName()
	target := cmp.Or(s.nodeName(targetNode), targetNode)
	detail := "at " + own
	if target != "" {
		detail += " toward " + target
	}
	if len(hops) > 0 {
		names := make([]string, 0, len(hops))
		for _, h := range hops {
			names = append(names, s.nodeName(h))
		}
		detail += " from " + strings.Join(names, " -> ")
	}
	what := "going on from " + own + " to a third Iridium"
	if target != "" {
		what = "going on from " + own + " to " + target
	}
	return errThirdHop.Doing(what).Because(errThirdHop.Rule + " (" + detail + ")")
}

func (s *Server) machineLabel(machine string) string {
	own := s.ownName()
	if machine == "" || machine == store.Host {
		return own
	}
	if id, ok := strings.CutPrefix(machine, "link:"); ok {
		if l, found := s.links.Get(id); found {
			return "Link " + cmp.Or(s.nodeName(l.App), l.Name, id) + " on " + own
		}
		return machine + " on " + own
	}
	if strings.HasPrefix(machine, "secret:") {
		return machine + " on " + own
	}
	if info, ok := s.computerInfo(machine); ok {
		return cmp.Or(info.Name, machine) + " on " + own
	}
	return machine + " on " + own
}

// appendUnique appends s to dst when non-empty and not already present.
func appendUnique(dst []string, s string) []string {
	if s == "" || slices.Contains(dst, s) {
		return dst
	}
	return append(dst, s)
}

// joinHops encodes traversed node IDs as a canonical comma-separated header value.
func joinHops(hops []string) string {
	return strings.Join(hops, ",")
}

// parseHops splits a comma-separated Iridium-Link-Hops header into unique, trimmed node IDs.
func parseHops(raw string) []string {
	if raw == "" {
		return nil
	}
	var out []string
	for part := range strings.SplitSeq(raw, ",") {
		p := strings.TrimSpace(part)
		if p != "" && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out
}

// effectiveHops returns the unique Link nodes already traversed before reaching this server.
// An old peer omitting Iridium-Link-Hops still counts as one hop via its peer app ID (#176).
func (s *Server) effectiveHops(c caller) []string {
	hops := parseHops(c.hops)
	if s != nil {
		if s.self != "" {
			hops = slices.DeleteFunc(hops, func(h string) bool { return h == s.self })
		}
		if s.viaLink(c) && c.via != s.self {
			hops = appendUnique(hops, c.via)
		}
		if s.isLinkCaller(c) && c.App != "" && c.App != s.self {
			hops = appendUnique(hops, c.App)
		}
		if ir := s.calledAt(c); ir != "" {
			if app := s.callerApp(ir); app != "" && app != s.self {
				hops = appendUnique(hops, app)
			}
		}
	}
	return hops
}

// nextHops returns the hop list to attach when forwarding caller c onward from this server.
func (s *Server) nextHops(c caller) []string {
	hops := s.effectiveHops(c)
	if s != nil && s.self != "" {
		hops = appendUnique(hops, s.self)
	}
	return hops
}

// checkHop enforces the 3-Iridium-node (2 Link hop) limit (#135, #169, #176).
// Computers / Lite Bash attached to a node are not separate Iridiums and do not count as a hop.
func (s *Server) checkHop(c caller, targetNode string) error {
	if s == nil || targetNode == "" || targetNode == s.self {
		return nil
	}
	hops := s.effectiveHops(c)
	if len(hops) >= 2 && !slices.Contains(hops, targetNode) {
		return s.fourthHopErr(targetNode, hops)
	}
	return nil
}

// logWatchdogDeny emits one structured line whenever a permission check denies a request (#169).
func (s *Server) logWatchdogDeny(c caller, what string, err error) {
	if s == nil || err == nil {
		return
	}
	id, _ := s.turnIdentity(c)
	s.logf("watchdog: deny what=%q user=%s agent=%s via=%s input=%s hops=%v err=%q",
		what, id.ID(), c.session, c.via, s.turnInputID(c.session), s.effectiveHops(c), err.Error())
}

// copyPrincipal is the stable person/caller identifier for folder.Copies deduplication.
func (s *Server) copyPrincipal(c caller) string {
	if id, ok := s.turnIdentity(c); ok && id.ID() != "" {
		return id.ID()
	}
	return c.ID()
}

// isMasterCaller reports whether c is the local machine entry or the host's Master login (#206).
func (s *Server) isMasterCaller(c caller) bool {
	return c.Host() || s.hostMaster(c.ID())
}

// checkMachine enforces live machine authorization for caller c on machine ("" or "host" for this
// Iridium's own host, else a personal Computer's ID or name). Shared folder groups never confer
// machine or file access (#112, #121, #204, #208); Member (merged with Bash) grants full access.
// For a running agent turn governed by turnMay (#253, #361, #369), ONLY the current non-revoked
// holders are checked (never a stale request-start c.Identity captured by folder.Checked) so a
// mid-transfer self-revoke immediately stops access when remaining holders lack that machine,
// while distinct holders' personal computers remain usable as a union.
func (s *Server) checkMachine(c caller, machine string) error {
	_, err, governed, allRev := s.turnMay(c, func(h caller) error {
		return s.checkMachineOne(h, machine)
	})
	if governed {
		if allRev {
			return errNonGuestOnly.Doing("using " + s.machineLabel(machine)).Because("all permissions on this turn were revoked")
		}
		return err
	}
	return s.checkMachineOne(c, machine)
}

func (s *Server) checkMachineOne(c caller, machine string) error {
	id, valid := s.turnIdentity(c)
	l, _, linked := s.turnLink(c)
	own := s.ownName()
	if machine == "" || machine == store.Host {
		if linked {
			peer := cmp.Or(s.nodeName(l.App), l.Name, l.App)
			if !l.On {
				return &access.Denied{What: "using " + own, Rule: own + "'s Link to " + peer + " is off"}
			}
			if valid && s.linkGrant(l, id, !c.Limited).Bash {
				return nil
			}
			return &access.Denied{What: "using " + own, Need: access.NeedBash}
		}
		if valid && s.can(id, store.Host).Bash {
			return nil
		}
		return errNonGuestOnly.Doing("using " + own)
	}
	info, ok := s.computerInfo(machine)
	if !ok {
		err := s.needNonGuest(c)
		if d, is := err.(*access.Denied); is {
			return d.Doing("using " + machine + " on " + own)
		}
		return err
	}
	comp := cmp.Or(info.Name, info.ID) + " on " + own
	if valid && (!linked || l.On) && s.can(id, info.ID).Bash {
		return nil
	}
	if linked && !l.On {
		peer := cmp.Or(s.nodeName(l.App), l.Name, l.App)
		return &access.Denied{What: "using " + comp, Rule: own + "'s Link to " + peer + " is off"}
	}
	if c.bare() {
		return errComputerPerson.Doing("using " + comp)
	}
	if info.Owner == "" {
		return errNotOwner.Doing("using " + comp).Because(comp + " has no owner. Reconnect it from the intended login")
	}
	if id.Login == unknownOrigin {
		return errNotOwner.Doing("using " + comp).Because("this turn is no one's")
	}
	who := cmp.Or(id.Name, c.Name, id.ID())
	if o, ok := s.gate().Endpoint(info.Owner); ok && s.seesUser(c, s.personID(o.ID)) {
		return errNotOwner.Doing("using " + comp).Because(comp + " is " + o.Name + "'s, not shared with " + who)
	}
	return errNotOwner.Doing("using " + comp).Because(comp + " is not shared with " + who)
}

func (s *Server) usesWhole(c caller, machine string) bool {
	return s.checkMachine(c, machine) == nil
}

// isBoundLinkCaller reports whether c is a Link caller whose unwrapped turn person is bound to a
// local login here.
func (s *Server) isBoundLinkCaller(c caller) bool {
	if !s.isLinkCaller(c) {
		return false
	}
	id, ok := s.turnIdentity(c)
	if !ok || id.App == "" || id.Login == "" {
		return false
	}
	_, bound := s.boundOf(ident.PersonOf(id.App, id.Login))
	return bound
}

// resolvePeerCaller resolves a non-limited Link/called turn caller to the single identity checked
// against a direct peer's cached roster: its bound local login if bound, otherwise its unwrapped
// remote <node>/<login> identity (carrying c's effective hops, #257, #295, #300). Nested commands
// running inside a forwarded Link terminal (linkCommand) carry no incoming hop headers and return false.
func (s *Server) resolvePeerCaller(c caller) (caller, bool) {
	if s == nil || c.Limited || c.Web() || c.Host() || c.linkCommand != nil {
		return caller{}, false
	}
	id, ok := s.turnIdentity(c)
	if !ok || !id.Node || id.App == "" || id.Login == "" || id.Limited {
		return caller{}, false
	}
	hops := joinHops(s.effectiveHops(c))
	there := ident.PersonOf(id.App, id.Login)
	if b, bound := s.boundOf(there); bound && b.There == there && b.Peer == id.App {
		if _, here, ok := ident.Login(b.Here); ok && here != "" {
			local := caller{Identity: s.webWho(here, ""), hops: hops}
			if local.Web() {
				return local, true
			}
		}
	}
	if ident.ValidNode(id.App) && id.App != s.self {
		return caller{Identity: id, hops: hops}, true
	}
	return caller{}, false
}

// mayDirectPeer reports whether c can reach direct peer node (and comp on it, "" or "host" for the
// peer host) directly within the 3-node hop limit, via either a bound local login or an explicit
// remote <node>/<login> Member grant in receivedAccess (#257, #295, #300).
func (s *Server) mayDirectPeer(c caller, node, comp string) bool {
	if node == "" || s.checkHop(c, node) != nil {
		return false
	}
	peer, ok := s.resolvePeerCaller(c)
	if !ok {
		return false
	}
	if grant, known := s.receivedGrant(peer, node); !known || (!grant.Admin && !grant.Bash) {
		return false
	}
	if comp != "" && !strings.EqualFold(comp, place.Host) {
		if peer.Web() {
			_, ok = s.pairPlace(peer, node, comp)
			return ok
		}
		return true
	}
	return true
}

// receivedNodeAdmin reports whether c has cached Member (full machine) access at peer node app,
// for prompt and UI display. Actual requests are always authorized live by the peer.
func (s *Server) receivedNodeAdmin(c caller, app string) error {
	if err := s.readsShared(c, app); err != nil {
		return err
	}
	if peer, ok := s.resolvePeerCaller(c); ok {
		c = peer
	}
	v, ok := s.receivedAccess.Load(app)
	if !ok {
		if s.hasAll(c) {
			return nil
		}
		return errNonGuestOnly.Doing("using " + s.nodeName(app))
	}
	a := v.(api.LinkAccess)
	if !a.On {
		return &access.Denied{What: "using " + s.nodeName(app), Rule: s.nodeName(app) + "'s Link to " + s.ownName() + " is off"}
	}
	grant, _ := s.receivedGrant(c, app)
	if grant.Admin || grant.Bash {
		return nil
	}
	return &access.Denied{What: "using " + s.nodeName(app), Need: access.NeedBash}
}

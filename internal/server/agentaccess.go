package server

import (
	"slices"

	"github.com/kumoSleeping/iridium/internal/access"
	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/gate"
	"github.com/kumoSleeping/iridium/internal/ident"
	serverlink "github.com/kumoSleeping/iridium/internal/link"
	"github.com/kumoSleeping/iridium/internal/store"
)

// Each member's Harness (docs/access.md "成员"; kumo #733, #736, 2026-12-18): the agent kinds one
// uses here, on its row: a person, Bot or script of this node its host row (the Master and this
// machine's own ir every kind), a person of another Iridium its Link row or, with none, the Link's
// default, within the kinds the Link offers. ShareLink: one offers what it uses over a Link.

// everyKind is a grant of every kind: one whose Harness nothing here limits.
var everyKind = store.Access{Harness: []string{api.AllHarness}}

// offeredHarness returns the agent kinds present in both l.Offered and grant.Harness.
func offeredHarness(l serverlink.Link, grant store.Access) []string {
	g := api.MachineGrant(grant)
	var kinds []string
	for _, k := range offerKinds(l.Offered) {
		if g.Uses(k) {
			kinds = append(kinds, string(k))
		}
	}
	return kinds
}

// hasOfferedLinkAgent reports whether a current holder can use an agent
// offered by the Link through which the request arrived.
func (s *Server) hasOfferedLinkAgent(c caller) bool {
	hs, revoked := s.holders(c)
	if revoked {
		return false
	}
	for _, h := range hs {
		if l, _, ok := s.turnLink(h); ok {
			grant, _ := s.rights(h, store.Host)
			if hasOfferedHarness(l, grant) {
				return true
			}
		}
	}
	return false
}

// harnessOf is the grant whose Harness and ShareLink say what h may use and offer here.
func (s *Server) harnessOf(h caller) store.Access {
	switch {
	case h.Host():
		return store.Access{Harness: []string{api.AllHarness}, ShareLink: true}
	case h.Web():
		return s.can(h.Identity, store.Host)
	}
	if l, _, ok := s.turnLink(h); ok {
		id, valid := s.turnIdentity(h)
		if !valid || !ident.IsPerson(id.ID()) {
			return everyKind // the other Iridium itself: what its Link offers (linkremote.go)
		}
		return store.Access{Harness: offeredHarness(l, s.linkRights(h))}
	}
	if a, ok := s.hostRow(h.Identity); ok {
		return a // an explicit host row, if set
	}
	if h.App != "" {
		if info, ok := s.gate().Endpoint(h.App); ok && s.appMayManageLogins(info) && info.Owner != "" {
			return s.can(s.webWho(info.Owner, ""), store.Host)
		}
	}
	return everyKind // an app with no row: its own Perms say
}

// hostRow is id's own row on the host roster, a Bot's or a script's.
func (s *Server) hostRow(id gate.Identity) (store.Access, bool) {
	if s.st == nil {
		return store.Access{}, false
	}
	m, err := s.st.AccessList(store.Host)
	if err != nil {
		return store.Access{}, false
	}
	a, ok := m.Users[id.ID()]
	return a, ok
}

// agentRights: c may use kind here, and offer it over a Link. An agent in a turn acts as its
// turn's people may.
func (s *Server) agentRights(c caller, kind api.Agent) (use, link bool) {
	hs, revoked := s.holders(c)
	if revoked {
		return false, false
	}
	for _, h := range hs {
		a := s.harnessOf(h)
		u := api.MachineGrant(a).Uses(kind)
		if u {
			use = true
			if (a.Admin || a.ShareLink) && (h.Web() || h.Host()) {
				link = true
			}
		}
		if use && link {
			return true, true
		}
	}
	return use, link
}

// mayStart is nil when c may start a session of kind here.
func (s *Server) mayStart(c caller, kind api.Agent) error {
	if kind == "" {
		return nil
	}
	if use, _ := s.agentRights(c, kind); !use {
		return &access.Denied{What: "starting " + string(kind) + " on " + s.ownName(), Need: access.NeedRule, Rule: "it needs " + string(kind) + " in its Harness on " + s.ownName() + " (Settings › 成员与 Bot)"}
	}
	return nil
}

// mayWakeKind is nil when c may wake session t's agent, one of this node's (its kind's Use).
func (s *Server) mayWakeKind(c caller, t string) error {
	if _, _, remote := s.remoteID(t); remote {
		return nil
	}
	st, err := s.ss.State(t)
	if err != nil || st.Channel {
		return nil
	}
	return s.mayStart(c, st.Session.Agent)
}

// mayOffer is nil when c may offer each kind of offers over a Link: those offered already (was)
// stay as they are.
func (s *Server) mayOffer(c caller, offers, was []api.Agent) error {
	for _, k := range offers {
		if k == "" || slices.Contains(was, k) {
			continue
		}
		if _, link := s.agentRights(c, k); !link {
			return &access.Denied{What: "offering " + string(k) + " over a Link", Need: access.NeedRule, Rule: "it needs " + string(k) + " in its Harness and Admin on " + s.ownName() + " (Settings › 成员)"}
		}
	}
	return nil
}

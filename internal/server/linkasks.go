package server

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/kumoSleeping/iridium/internal/access"
	"github.com/kumoSleeping/iridium/internal/api"
	serverlink "github.com/kumoSleeping/iridium/internal/link"
	"github.com/kumoSleeping/iridium/internal/store"
)

const (
	linkAskPath        = "/v1/internal/link/asks"
	linkAsksInPrefix   = "link-ask-in:"
	linkAsksOutPref    = "link-ask-out:"
	linkOffersInPrefix = "link-offer-in:"
	linkOffersOutPref  = "link-offer-out:"
)

func (s *Server) linkAskRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/internal/nodes/{node}/ask-access", s.askLinkAccess)
	mux.HandleFunc("DELETE /v1/internal/nodes/{node}/ask-access", s.dropLinkAccess)
	mux.HandleFunc("POST /v1/internal/nodes/{node}/offer-link", s.offerReverseLink)
	mux.HandleFunc("DELETE /v1/internal/nodes/{node}/offer-link", s.dropReverseLink)
	mux.HandleFunc("POST /v1/internal/link/asks", s.peerLinkAccess)
}

func (s *Server) linkAskCaller(c caller) (login, name string, ok bool) {
	if c.byAgent() || c.script != "" {
		return "", "", false
	}
	if c.Web() && c.Login != "" {
		return c.Login, cmp.Or(c.Name, c.Login), true
	}
	if c.Host() {
		id := c.Login
		if id == "" || id == api.HostID {
			id = cmp.Or(s.hostMasterLogin(), api.HostID)
		}
		if info, exists := s.gate().Endpoint(id); exists {
			return id, cmp.Or(info.Name, id), true
		}
		return id, id, true
	}
	return "", "", false
}

func cleanRequestedHarness(in []string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	for _, raw := range in {
		k := strings.TrimSpace(raw)
		if k == "" || seen[k] {
			continue
		}
		if k != api.AllHarness && !api.Agent(k).Known() {
			return nil, errors.New("unknown harness: " + k)
		}
		seen[k] = true
		out = append(out, k)
	}
	if slices.Contains(out, api.AllHarness) {
		return []string{api.AllHarness}, nil
	}
	return out, nil
}

func (s *Server) tellPeerAsk(ctx context.Context, c caller, peer string, m api.PeerLinkAccess) error {
	if s.linkc == nil {
		return errBindOffline
	}
	id, ok := s.linkc.Of(peer)
	if !ok || !s.linkc.Online(id) {
		return errBindOffline
	}
	body, err := json.Marshal(m)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, linkAskPath, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	var as *serverlink.Login
	if c.Web() {
		l := s.linkLogin(c, peer)
		as = &l
	}
	resp, err := s.linkc.Send(ctx, id, as, req)
	if errors.Is(err, serverlink.ErrOffline) {
		return errBindOffline
	}
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return &nodeAnswer{status: resp.StatusCode, body: raw}
	}
	return nil
}

func (s *Server) resolveLinkedNode(ref string) (string, bool) {
	ref = strings.TrimSpace(ref)
	if ref == "" || ref == s.self {
		return "", false
	}
	if info, ok := s.gate().Endpoint(ref); ok && isNode(info) {
		return info.ID, true
	}
	for _, e := range s.gate().Access().Endpoints {
		if isNode(e) && strings.EqualFold(e.Name, ref) {
			return e.ID, true
		}
	}
	return "", false
}

// askLinkAccess is POST /v1/internal/nodes/{node}/ask-access: the caller asks a linked Iridium for
// additional Link permissions (Harness kinds, shared groups, or Member access).
func (s *Server) askLinkAccess(w http.ResponseWriter, r *http.Request) {
	c := callerOf(r)
	login, whoName, ok := s.linkAskCaller(c)
	if !ok {
		s.forbid(w, r, &access.Denied{What: "requesting Link permissions", Need: access.NeedPerson, Rule: "sign in as a person of this Iridium"})
		return
	}
	peer, exists := s.resolveLinkedNode(r.PathValue("node"))
	if !exists {
		refuse(w, http.StatusUnprocessableEntity, "no_such_node", "no such linked Iridium")
		return
	}
	var req api.NewLinkAccessAsk
	if !readJSON(w, r, &req) {
		return
	}
	harness, err := cleanRequestedHarness(req.Harness)
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	note := strings.TrimSpace(req.Note)
	if len([]rune(note)) > 200 {
		note = string([]rune(note)[:200])
	}
	if len(harness) == 0 && !req.Groups && !req.Admin {
		fail(w, http.StatusBadRequest, "select at least one permission to request")
		return
	}
	if err := s.tellPeerAsk(r.Context(), c, peer, api.PeerLinkAccess{
		Op:      "ask",
		From:    login,
		Name:    whoName,
		Harness: harness,
		Groups:  req.Groups,
		Admin:   req.Admin,
		Note:    note,
	}); err != nil {
		s.bindFault(w, r, err)
		return
	}
	out := api.LinkAccessAsk{
		Peer:    peer,
		Node:    s.nodeName(peer),
		Who:     s.self + "/" + login,
		WhoName: whoName,
		Harness: harness,
		Groups:  req.Groups,
		Admin:   req.Admin,
		Note:    note,
		At:      time.Now().UnixMilli(),
	}
	if s.st != nil {
		if raw, err := json.Marshal(out); err == nil {
			_ = s.st.Keep(linkAsksOutPref+login+":"+peer, string(raw))
		}
	}
	s.terminalsChanged()
	reply(w, http.StatusOK, out)
}

// dropLinkAccess is DELETE /v1/internal/nodes/{node}/ask-access: withdraws the caller's pending
// permission request to {node}.
func (s *Server) dropLinkAccess(w http.ResponseWriter, r *http.Request) {
	c := callerOf(r)
	login, _, ok := s.linkAskCaller(c)
	if !ok {
		s.forbid(w, r, &access.Denied{What: "withdrawing a Link permission request", Need: access.NeedPerson, Rule: "sign in as a person of this Iridium"})
		return
	}
	peer, exists := s.resolveLinkedNode(r.PathValue("node"))
	if !exists {
		refuse(w, http.StatusUnprocessableEntity, "no_such_node", "no such linked Iridium")
		return
	}
	_ = s.tellPeerAsk(r.Context(), c, peer, api.PeerLinkAccess{Op: "drop", From: login})
	if s.st != nil {
		_ = s.st.ForgetKept(linkAsksOutPref + login + ":" + peer)
	}
	s.terminalsChanged()
	reply(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) pendingLinkAskOf(c caller, peer string) *api.LinkAccessAsk {
	if s.st == nil || peer == "" {
		return nil
	}
	login, _, ok := s.linkAskCaller(c)
	if !ok {
		return nil
	}
	raw := s.st.Kept(linkAsksOutPref + login + ":" + peer)
	if raw == "" {
		return nil
	}
	var ask api.LinkAccessAsk
	if json.Unmarshal([]byte(raw), &ask) != nil || ask.Peer != peer {
		return nil
	}
	return &ask
}

func (s *Server) pendingLinkOfferOf(peer string) *api.LinkOfferAsk {
	if s.st == nil || peer == "" {
		return nil
	}
	raw := s.st.Kept(linkOffersOutPref + peer)
	if raw == "" {
		return nil
	}
	var offer api.LinkOfferAsk
	if json.Unmarshal([]byte(raw), &offer) != nil || offer.Peer != peer {
		return nil
	}
	return &offer
}

func harnessToAgents(harness []string) []api.Agent {
	if slices.Contains(harness, api.AllHarness) {
		return slices.Clone(api.Agents)
	}
	var out []api.Agent
	for _, k := range harness {
		if api.Agent(k).Known() {
			out = append(out, api.Agent(k))
		}
	}
	return out
}

// offerReverseLink is POST /v1/internal/nodes/{node}/offer-link: offers an outbound Link share back
// over an existing inbound-only (ReceiveOnly) WebSocket connection without requiring a public URL.
func (s *Server) offerReverseLink(w http.ResponseWriter, r *http.Request) {
	c := callerOf(r)
	if !s.panel(c) || c.byAgent() {
		s.forbid(w, r, errApprove)
		return
	}
	login, whoName, ok := s.linkAskCaller(c)
	if !ok {
		s.forbid(w, r, errApprove)
		return
	}
	peer, exists := s.resolveLinkedNode(r.PathValue("node"))
	if !exists {
		refuse(w, http.StatusUnprocessableEntity, "no_such_node", "no such linked Iridium")
		return
	}
	if s.links == nil {
		fail(w, http.StatusConflict, "links unavailable")
		return
	}
	l, ok := s.links.ByApp(peer)
	if !ok {
		refuse(w, http.StatusUnprocessableEntity, "no_such_link", serverlink.ErrNoLink.Error())
		return
	}
	inboundUnshared := l.ReceiveOnly || (l.URL == "" && len(l.Offered) == 0 && !l.All && len(l.Groups) == 0)
	if !inboundUnshared {
		refuse(w, http.StatusConflict, "already_offered", "already sharing to this node")
		return
	}
	var req api.NewLinkOfferAsk
	if !readJSON(w, r, &req) {
		return
	}
	harness, err := cleanRequestedHarness(req.Harness)
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	kinds := harnessToAgents(harness)
	if err := s.mayOffer(c, kinds, nil); err != nil {
		s.forbid(w, r, err)
		return
	}
	var groups []int64
	if !req.All && len(req.Groups) > 0 {
		gs, err := serverlink.CheckGroups(req.Groups)
		if err == nil {
			err = s.checkGroups(gs)
		}
		if err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		groups = gs
	}
	if len(kinds) == 0 && !req.All && len(groups) == 0 {
		fail(w, http.StatusBadRequest, "select at least one Harness or group to share")
		return
	}
	if err := s.tellPeerAsk(r.Context(), c, peer, api.PeerLinkAccess{
		Op:        "offer",
		From:      login,
		Name:      whoName,
		Harness:   harness,
		All:       req.All,
		GroupList: groups,
	}); err != nil {
		s.bindFault(w, r, err)
		return
	}
	out := api.LinkOfferAsk{
		Peer:    peer,
		Node:    s.nodeName(peer),
		Who:     s.self + "/" + login,
		WhoName: whoName,
		Harness: harness,
		All:     req.All,
		Groups:  groups,
		At:      time.Now().UnixMilli(),
	}
	if s.st != nil {
		if raw, err := json.Marshal(out); err == nil {
			_ = s.st.Keep(linkOffersOutPref+peer, string(raw))
		}
	}
	s.terminalsChanged()
	reply(w, http.StatusOK, out)
}

// dropReverseLink is DELETE /v1/internal/nodes/{node}/offer-link: withdraws a pending reverse Link offer.
func (s *Server) dropReverseLink(w http.ResponseWriter, r *http.Request) {
	c := callerOf(r)
	if !s.panel(c) || c.byAgent() {
		s.forbid(w, r, errApprove)
		return
	}
	login, _, ok := s.linkAskCaller(c)
	if !ok {
		s.forbid(w, r, errApprove)
		return
	}
	peer, exists := s.resolveLinkedNode(r.PathValue("node"))
	if !exists {
		refuse(w, http.StatusUnprocessableEntity, "no_such_node", "no such linked Iridium")
		return
	}
	_ = s.tellPeerAsk(r.Context(), c, peer, api.PeerLinkAccess{Op: "offer_drop", From: login})
	if s.st != nil {
		_ = s.st.ForgetKept(linkOffersOutPref + peer)
	}
	s.terminalsChanged()
	reply(w, http.StatusOK, map[string]bool{"ok": true})
}

// peerLinkAccess is POST /v1/internal/link/asks: receives cross-node permission ask/drop/done
// signals over a Link connection.
func (s *Server) peerLinkAccess(w http.ResponseWriter, r *http.Request) {
	c := callerOf(r)
	info, ok := s.gate().Endpoint(c.App)
	if c.byAgent() || c.Host() || c.Web() || c.App == "" || c.App == s.self || !ok || !isNode(info) {
		s.forbid(w, r, errLinkToken)
		return
	}
	var m api.PeerLinkAccess
	if !readJSON(w, r, &m) {
		return
	}
	from := strings.TrimSpace(m.From)
	if !serverlink.ValidLogin(from) {
		fail(w, http.StatusBadRequest, "invalid login")
		return
	}
	switch m.Op {
	case "ask":
		harness, err := cleanRequestedHarness(m.Harness)
		if err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		who := c.App + "/" + from
		p, _ := s.personProfile(who)
		ask := api.LinkAccessAsk{
			Peer:    c.App,
			Node:    s.nodeName(c.App),
			Who:     who,
			WhoName: cmp.Or(strings.TrimSpace(m.Name), p.Name, from),
			Avatar:  p.Avatar,
			Harness: harness,
			Groups:  m.Groups,
			Admin:   m.Admin,
			Note:    strings.TrimSpace(m.Note),
			At:      time.Now().UnixMilli(),
		}
		if s.st != nil {
			if raw, err := json.Marshal(ask); err == nil {
				if err := s.st.Keep(linkAsksInPrefix+c.App+":"+from, string(raw)); err != nil {
					s.error(w, r, err)
					return
				}
			}
		}
		if s.asks != nil {
			s.asks.poke()
		}
	case "drop":
		if s.st != nil {
			_ = s.st.ForgetKept(linkAsksInPrefix + c.App + ":" + from)
		}
		if s.asks != nil {
			s.asks.poke()
		}
	case "done":
		if s.st != nil {
			_ = s.st.ForgetKept(linkAsksOutPref + from + ":" + c.App)
		}
		s.terminalsChanged()
	case "offer":
		harness, err := cleanRequestedHarness(m.Harness)
		if err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		who := c.App + "/" + from
		p, _ := s.personProfile(who)
		offer := api.LinkOfferAsk{
			Peer:    c.App,
			Node:    s.nodeName(c.App),
			Who:     who,
			WhoName: cmp.Or(strings.TrimSpace(m.Name), p.Name, from),
			Avatar:  p.Avatar,
			Harness: harness,
			All:     m.All,
			Groups:  m.GroupList,
			At:      time.Now().UnixMilli(),
		}
		if s.st != nil {
			if raw, err := json.Marshal(offer); err == nil {
				if err := s.st.Keep(linkOffersInPrefix+c.App, string(raw)); err != nil {
					s.error(w, r, err)
					return
				}
			}
		}
		if s.asks != nil {
			s.asks.poke()
		}
	case "offer_drop":
		if s.st != nil {
			_ = s.st.ForgetKept(linkOffersInPrefix + c.App)
		}
		if s.asks != nil {
			s.asks.poke()
		}
	case "offer_done":
		var offer api.LinkOfferAsk
		had := false
		if s.st != nil {
			if raw := s.st.Kept(linkOffersOutPref + c.App); raw != "" {
				had = json.Unmarshal([]byte(raw), &offer) == nil && offer.Peer == c.App
			}
			_ = s.st.ForgetKept(linkOffersOutPref + c.App)
		}
		if m.Allowed && had {
			if err := s.activateReverseLink(offer, c.App+"/"+from); err != nil {
				s.logf("server: activate reverse link to %s: %v", c.App, err)
			}
		}
		s.terminalsChanged()
	default:
		fail(w, http.StatusBadRequest, "unknown op")
		return
	}
	reply(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) linkAccessNeeds() []api.Need {
	if s.st == nil {
		return nil
	}
	rows, err := s.st.KeptUnder(linkAsksInPrefix)
	if err != nil || len(rows) == 0 {
		return nil
	}
	out := make([]api.Need, 0, len(rows))
	for k, raw := range rows {
		var ask api.LinkAccessAsk
		if json.Unmarshal([]byte(raw), &ask) != nil || ask.Peer == "" || ask.Who == "" {
			continue
		}
		tail := strings.TrimPrefix(k, linkAsksInPrefix)
		p, _ := s.personProfile(ask.Who)
		if p.Avatar != "" {
			ask.Avatar = p.Avatar
		}
		if p.Name != "" && ask.WhoName == "" {
			ask.WhoName = p.Name
		}
		ask.Node = cmp.Or(s.nodeName(ask.Peer), ask.Node, ask.Peer)
		cp := ask
		out = append(out, api.Need{
			ID:         "link_access:" + tail,
			Kind:       api.NeedLinkAccess,
			Name:       ask.WhoName,
			Asker:      ask.Who,
			Note:       ask.Note,
			CreatedAt:  ask.At,
			LinkAccess: &cp,
		})
	}
	slices.SortFunc(out, func(a, b api.Need) int {
		if c := cmp.Compare(a.CreatedAt, b.CreatedAt); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

func (s *Server) linkOfferNeeds() []api.Need {
	if s.st == nil {
		return nil
	}
	rows, err := s.st.KeptUnder(linkOffersInPrefix)
	if err != nil || len(rows) == 0 {
		return nil
	}
	out := make([]api.Need, 0, len(rows))
	for k, raw := range rows {
		var offer api.LinkOfferAsk
		if json.Unmarshal([]byte(raw), &offer) != nil || offer.Peer == "" {
			continue
		}
		peer := strings.TrimPrefix(k, linkOffersInPrefix)
		p, _ := s.personProfile(offer.Who)
		if p.Avatar != "" {
			offer.Avatar = p.Avatar
		}
		if p.Name != "" && offer.WhoName == "" {
			offer.WhoName = p.Name
		}
		offer.Node = cmp.Or(s.nodeName(offer.Peer), offer.Node, offer.Peer)
		cp := offer
		out = append(out, api.Need{
			ID:        "link_offer:" + peer,
			Kind:      api.NeedLinkOffer,
			Name:      offer.Node,
			Asker:     offer.Who,
			CreatedAt: offer.At,
			LinkOffer: &cp,
		})
	}
	slices.SortFunc(out, func(a, b api.Need) int {
		if c := cmp.Compare(a.CreatedAt, b.CreatedAt); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

func (s *Server) answerLinkOffer(w http.ResponseWriter, r *http.Request, c caller, id string, allow bool) {
	if !s.panel(c) || c.byAgent() {
		s.forbid(w, r, errApprove)
		return
	}
	peer := strings.TrimPrefix(id, "link_offer:")
	if peer == "" || s.st == nil {
		refuse(w, http.StatusUnprocessableEntity, "no_such_need", "no such need waiting")
		return
	}
	raw := s.st.Kept(linkOffersInPrefix + peer)
	if raw == "" {
		refuse(w, http.StatusUnprocessableEntity, "no_such_need", "no such need waiting")
		return
	}
	var offer api.LinkOfferAsk
	if json.Unmarshal([]byte(raw), &offer) != nil {
		refuse(w, http.StatusUnprocessableEntity, "no_such_need", "no such need waiting")
		return
	}
	login, whoName, ok := s.linkAskCaller(c)
	if !ok {
		s.forbid(w, r, errApprove)
		return
	}
	st := api.NeedState{ID: id, Kind: api.NeedLinkOffer, Name: cmp.Or(offer.Node, peer), State: "denied"}
	if allow {
		st.State = "allowed"
	}
	if err := s.tellPeerAsk(r.Context(), c, peer, api.PeerLinkAccess{
		Op:      "offer_done",
		From:    login,
		Name:    whoName,
		Allowed: allow,
	}); err != nil && allow {
		st.State, st.Error = "failed", err.Error()
		reply(w, http.StatusOK, api.NeedReply{NeedState: st})
		return
	}
	_ = s.st.ForgetKept(linkOffersInPrefix + peer)
	if s.asks != nil {
		s.asks.finish(id, st)
		s.asks.poke()
	}
	s.terminalsChanged()
	reply(w, http.StatusOK, api.NeedReply{NeedState: st})
}

func (s *Server) activateReverseLink(offer api.LinkOfferAsk, approverWho string) error {
	if s.links == nil {
		return errors.New("links unavailable")
	}
	s.accessMu.Lock()
	defer s.accessMu.Unlock()

	l, ok := s.links.ByApp(offer.Peer)
	if !ok {
		return serverlink.ErrNoLink
	}
	kinds := harnessToAgents(offer.Harness)
	var rawOffers []api.ServerLinkOffer
	for _, k := range kinds {
		rawOffers = append(rawOffers, api.ServerLinkOffer{Login: string(k), Agent: k})
	}
	checked, err := serverlink.CheckOffers(rawOffers)
	if err != nil {
		return err
	}
	groups := slices.Clone(offer.Groups)
	if offer.All {
		groups = nil
	}
	if err := s.links.AllowReturn(l.ID, serverlink.Link{On: true, All: offer.All, Groups: groups, Offered: checked}); err != nil {
		return err
	}
	machine := "link:" + l.ID
	if approverWho != "" {
		grant := store.Access{Admin: true, Bash: true, All: true, Harness: []string{api.AllHarness}}
		if err := s.st.ChangeAccess(machine, approverWho, "", &grant); err != nil {
			return err
		}
		s.accessUpdated(machine, approverWho)
	} else {
		s.publishLinkAccess(l.ID)
	}
	return nil
}

func (s *Server) answerLinkAccess(w http.ResponseWriter, r *http.Request, c caller, id string, allow bool) {
	if !s.panel(c) || c.byAgent() {
		s.forbid(w, r, errApprove)
		return
	}
	tail := strings.TrimPrefix(id, "link_access:")
	peer, login, ok := strings.Cut(tail, ":")
	if !ok || peer == "" || login == "" || s.st == nil {
		refuse(w, http.StatusUnprocessableEntity, "no_such_need", "no such need waiting")
		return
	}
	raw := s.st.Kept(linkAsksInPrefix + tail)
	if raw == "" {
		refuse(w, http.StatusUnprocessableEntity, "no_such_need", "no such need waiting")
		return
	}
	var ask api.LinkAccessAsk
	if json.Unmarshal([]byte(raw), &ask) != nil {
		refuse(w, http.StatusUnprocessableEntity, "no_such_need", "no such need waiting")
		return
	}
	st := api.NeedState{ID: id, Kind: api.NeedLinkAccess, Name: ask.WhoName, State: "denied"}
	if allow {
		if err := s.applyLinkAccessAsk(c, ask); err != nil {
			st.State, st.Error = "failed", err.Error()
			reply(w, http.StatusOK, api.NeedReply{NeedState: st})
			return
		}
		st.State = "allowed"
	}
	_ = s.st.ForgetKept(linkAsksInPrefix + tail)
	_ = s.tellPeerAsk(r.Context(), c, peer, api.PeerLinkAccess{Op: "done", From: login, Allowed: allow})
	if s.asks != nil {
		s.asks.finish(id, st)
		s.asks.poke()
	}
	s.terminalsChanged()
	reply(w, http.StatusOK, api.NeedReply{NeedState: st})
}

func (s *Server) applyLinkAccessAsk(c caller, ask api.LinkAccessAsk) error {
	if s.links == nil {
		return errors.New("links unavailable")
	}
	s.accessMu.Lock()
	defer s.accessMu.Unlock()

	l, ok := s.links.ByApp(ask.Peer)
	if !ok {
		return serverlink.ErrNoLink
	}
	requestedKinds := ask.Harness
	if slices.Contains(requestedKinds, api.AllHarness) {
		requestedKinds = nil
		for _, k := range api.Agents {
			requestedKinds = append(requestedKinds, string(k))
		}
	}
	offers := slices.Clone(l.Offered)
	haveKind := func(k string) bool {
		return slices.ContainsFunc(offers, func(o serverlink.Offer) bool { return string(o.Agent) == k })
	}
	var nextOffers []api.ServerLinkOffer
	for _, o := range offers {
		nextOffers = append(nextOffers, api.ServerLinkOffer{Login: o.Login, Agent: o.Agent, Cwd: o.Cwd})
	}
	for _, k := range requestedKinds {
		if !haveKind(k) && api.Agent(k).Known() {
			cand := append(slices.Clone(nextOffers), api.ServerLinkOffer{Login: k, Agent: api.Agent(k)})
			if s.mayOffer(c, offerKinds(cand), offerKinds(offers)) == nil {
				nextOffers = cand
			}
		}
	}

	on := true
	all := l.All
	groups := slices.Clone(l.Groups)
	if ask.Groups && !all && len(groups) == 0 {
		all = true
	}
	if l.ReceiveOnly {
		checked, err := serverlink.CheckOffers(nextOffers)
		if err != nil {
			return err
		}
		if err := s.links.AllowReturn(l.ID, serverlink.Link{On: true, All: all, Groups: groups, Offered: checked}); err != nil {
			return err
		}
	} else {
		patch := api.ServerLinkPatch{On: &on, Offered: &nextOffers, All: &all}
		if !all {
			patch.Groups = &groups
		}
		if err := s.links.SetScope(l.ID, patch); err != nil {
			return err
		}
	}

	machine := "link:" + l.ID
	list, err := s.st.AccessList(machine)
	if err != nil {
		return err
	}
	grant, hasRow := list.Users[ask.Who]
	if !hasRow {
		grant = s.linkRow(l, ask.Who, true)
	}
	if ask.Admin {
		grant.Admin = true
		grant.Bash = true
		if !grant.All && len(grant.Guilds) == 0 {
			grant.All = true
		}
	}
	if ask.Groups {
		grant.All = true
		grant.Guilds = nil
	}
	if len(ask.Harness) > 0 && !slices.Contains(grant.Harness, api.AllHarness) {
		if slices.Contains(ask.Harness, api.AllHarness) {
			grant.Harness = []string{api.AllHarness}
		} else {
			for _, k := range ask.Harness {
				if !slices.Contains(grant.Harness, k) {
					grant.Harness = append(grant.Harness, k)
				}
			}
		}
	}
	if err := s.st.ChangeAccess(machine, ask.Who, "", &grant); err != nil {
		return err
	}
	if err := s.syncLinkScopeFromMembers(l.ID, true); err != nil {
		return err
	}
	s.accessUpdated(machine, ask.Who)
	return nil
}

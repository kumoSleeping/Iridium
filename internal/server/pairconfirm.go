package server

import (
	"net/http"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/fault"
	serverlink "github.com/kumoSleeping/iridium/internal/link"
)

// The private code identifies a single confirmation. Only the initiator
// knows the independent polling key that collects the credential.
type linkRequest struct {
	code string
	by   api.PairLogin
	pair api.PairRequest
	back *api.LinkScope
	busy bool
}

func (s *Server) confirmLink(w http.ResponseWriter, r *http.Request) {
	req := api.ConfirmLink{Code: r.URL.Query().Get("code")}
	submit := r.Method == http.MethodPost
	if submit && !readJSON(w, r, &req) {
		return
	}
	s.decideLink(w, r, req, "")
}

// The private link and the receiving admin's inbox claim the same request.
// Only the latter accepts a need ID; the caller has passed mayHandleNeed.
func (s *Server) decideLink(w http.ResponseWriter, r *http.Request, req api.ConfirmLink, need string) {
	c := callerOf(r)
	login, person, ok := s.linkAskCaller(c)
	if !ok {
		s.forbid(w, r, errApprove)
		return
	}
	who := s.personID(login)
	if login == api.HostID {
		login, who = "", "" // no login here: nobody the other Iridium could give access
	}
	submit := r.Method == http.MethodPost
	ps := s.pairs
	ps.mu.Lock()
	var q *pairReq
	for _, it := range ps.reqs {
		if it.v2 == nil || it.v2.busy || it.taken || time.Since(it.at) >= NeedTTL {
			continue
		}
		if need != "" && it.need == need || need == "" && it.v2.code == req.Code {
			q = it
			break
		}
	}
	if q == nil {
		ps.mu.Unlock()
		refuse(w, fault.NoSuchRequest, "no active Link confirmation")
		return
	}
	v := q.v2
	if submit {
		v.busy = true
	}
	ps.mu.Unlock()
	if !submit {
		view := api.LinkConfirmation{Name: v.pair.Name, By: v.by, Back: v.back, Admin: s.panel(c), Login: person}
		reply(w, 200, view)
		return
	}
	defer func() { ps.mu.Lock(); v.busy = false; ps.mu.Unlock() }()
	finish := func(state string) {
		st := api.NeedState{ID: q.need, Kind: api.NeedLinkConfirm, Name: v.pair.Name, State: state}
		if _, ok := s.asks.take(q.need); ok {
			s.asks.finish(q.need, st)
		}
		if need != "" {
			reply(w, http.StatusOK, api.NeedReply{NeedState: st})
		} else {
			reply(w, http.StatusOK, map[string]bool{"ok": true})
		}
	}
	if req.Deny {
		ps.mu.Lock()
		q.v2 = nil
		ps.mu.Unlock()
		finish("denied")
		return
	}
	admin := s.panel(c)
	deferred := !admin || req.Later
	if req.Member && (deferred || v.back == nil) {
		s.forbid(w, r, errApprove)
		return
	}
	// Only an admin's acceptance shares this Iridium; another login's leaves that for a separate
	// decision.
	nd := api.Need{Kind: api.NeedAppJoin, Name: v.pair.Name, Pair: &v.pair}
	back := pairBack{url: v.pair.Back, at: time.Now(), receive: true}
	var logins []api.PairLogin
	if v.back != nil {
		back.who, back.name, back.member = v.by.ID, v.by.Name, req.Member
		if !deferred {
			if _, _, err := s.backOffer(nd, api.NeedAnswer{}); err != nil {
				refuse(w, fault.BadRequest, err.Error())
				return
			}
			back.receive = false
			for _, o := range s.installedOffers() {
				logins = append(logins, api.PairLogin{ID: o.Login, Name: o.Login})
			}
		} else {
			back.pending = v.back
		}
	}
	// Replacing an existing node credential requires connection management.
	if _, exists := s.gate().Endpoint(v.pair.Node); exists && !admin {
		s.forbid(w, r, errApprove)
		return
	}
	tok, err := s.pairAllowed(nd, login)
	if err != nil {
		s.nameRefused(w, r, v.pair.Name, err)
		return
	}
	name := s.ownName()
	ps.mu.Lock()
	ps.backs[tok.App.ID] = back
	q.master, q.token, q.name, q.linked, q.back = &api.PairLogin{ID: who, Name: person}, tok.Token, name, true, logins
	q.v2 = nil
	ps.mu.Unlock()
	finish("allowed")
}

func (s *Server) allowReturn(n api.Need, a api.NeedAnswer) error {
	_, ok, err := s.backOffer(n, a)
	if err != nil {
		return err
	}
	if !ok {
		return serverlink.ErrBad
	}
	if err := s.links.AllowReturn(n.ReturnLink); err != nil {
		return err
	}
	if a.Member && n.ReturnWho != "" {
		if err := s.giveLinkMember(n.ReturnLink, n.ReturnWho); err != nil {
			return err
		}
	}
	s.publishLinkAccess(n.ReturnLink)
	return nil
}

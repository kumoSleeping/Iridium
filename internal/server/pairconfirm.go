package server

import (
	"net/http"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
	serverlink "github.com/kumoSleeping/iridium/internal/link"
	"github.com/kumoSleeping/iridium/internal/store"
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
	c := callerOf(r)
	if !webPerson(c) {
		s.forbid(w, r, errApprove)
		return
	}
	req := api.ConfirmLink{Code: r.URL.Query().Get("code")}
	submit := r.Method == http.MethodPost
	if submit && !readJSON(w, r, &req) {
		return
	}
	s.decideLink(w, r, req, "", api.NeedAnswer{Allow: true})
}

// The private link and the receiving admin's inbox claim the same request.
// Only the latter accepts a need ID; the caller has passed mayHandleNeed.
func (s *Server) decideLink(w http.ResponseWriter, r *http.Request, req api.ConfirmLink, need string, answer api.NeedAnswer) {
	c := callerOf(r)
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
		refuse(w, 422, "no_such_request", "no active Link confirmation")
		return
	}
	v := q.v2
	if submit {
		v.busy = true
	}
	ps.mu.Unlock()
	if !submit {
		view := api.LinkConfirmation{Name: v.pair.Name, By: v.by, Back: v.back, Admin: s.panel(c), Login: c.Name}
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
	if !answer.Allow {
		ps.mu.Lock()
		q.v2 = nil
		ps.mu.Unlock()
		finish("denied")
		return
	}
	if need != "" && (answer.Back || answer.All) {
		req.Back = &api.LinkScope{}
	}
	admin := s.panel(c)
	scope := req.Back
	if scope != nil && (!admin || v.back == nil) {
		s.forbid(w, r, errApprove)
		return
	}
	// Only the confirming admin's explicit approval can activate a return
	// Link. The peer's proposal may only be queued for a separate decision.
	deferred := !admin || req.Later
	if need == "" && deferred && scope == nil {
		scope = v.back
	}
	nd := api.Need{Kind: api.NeedAppJoin, Name: v.pair.Name, Pair: &v.pair}
	back := pairBack{url: v.pair.Back, at: time.Now(), receive: true}
	var logins []api.PairLogin
	if scope != nil {
		back.who = v.by.ID
		if !deferred {
			if _, _, err := s.backOffer(nd, api.NeedAnswer{}); err != nil {
				fail(w, 400, err.Error())
				return
			}
			back.receive = false
			for _, o := range s.installedOffers() {
				logins = append(logins, api.PairLogin{ID: o.Login, Name: o.Login})
			}
		} else {
			back.pending = scope
		}
	}
	// Replacing an existing node credential requires connection management.
	if _, exists := s.gate().Endpoint(v.pair.Node); exists && !admin {
		s.forbid(w, r, errApprove)
		return
	}
	tok, err := s.pairAllowed(nd, c.Login)
	if err != nil {
		s.nameRefused(w, r, v.pair.Name, err)
		return
	}
	name := s.ownName()
	ps.mu.Lock()
	ps.backs[tok.App.ID] = back
	q.master, q.token, q.name, q.linked, q.back = &api.PairLogin{ID: c.ID(), Name: c.Name}, tok.Token, name, true, logins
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
	if n.ReturnWho != "" {
		grant := store.Access{Admin: true, Bash: true, All: true}
		if err := s.st.ChangeAccess("link:"+n.ReturnLink, n.ReturnWho, "", &grant); err != nil {
			return err
		}
	}
	s.publishLinkAccess(n.ReturnLink)
	return nil
}

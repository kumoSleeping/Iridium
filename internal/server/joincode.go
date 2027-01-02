package server

import (
	"cmp"
	"crypto/rand"
	"encoding/base32"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/kumoSleeping/iridium/internal/access"
	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/fault"
	"github.com/kumoSleeping/iridium/internal/store"
)

// A join code (docs/exec.md "接入码"; kumo, 2026-12-04): how a computer comes in as a person's
// own with nobody to allow it. The person's own detail gives a line to run on that computer,
// with a code in it made for that person: POST /v1/internal/computers/code, a person in person
// (a login of this node, a guest too, or at the host), never an agent or an app. The computer
// pairs with it (PairRequest.JoinCode): no need is asked, it is that person's computer at once.
// A code is used once, lives JoinCodeTTL, and is kept in memory only.

// JoinCodeTTL is how long a join code may be used; joinCodesMax, how many wait at most.
const (
	JoinCodeTTL  = 24 * time.Hour
	joinCodesMax = 200
)

type joinCodes struct {
	mu    sync.Mutex
	codes map[string]joinCode
	waits map[string]connectWait // needID -> authorized computer_connect waiting for hello
	byApp map[string]connectBind // appID -> explicit needID binding (via pairByCode or explicit Computer)
}

type connectBind struct {
	needID string
	paired bool
}

type joinCode struct {
	owner       string // the login of this node it was made for; "": at the host (nobody's)
	at          time.Time
	needID      string
	shareOrigin bool
}

type matchedConnectWait struct {
	needID      string
	shareOrigin bool
	paired      bool
}

func newJoinCodes() *joinCodes {
	return &joinCodes{
		codes: map[string]joinCode{},
		waits: map[string]connectWait{},
		byApp: map[string]connectBind{},
	}
}

func (j *joinCodes) dropWait(needID string) {
	if j == nil || needID == "" {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	delete(j.waits, needID)
	for appID, b := range j.byApp {
		if b.needID == needID {
			delete(j.byApp, appID)
		}
	}
}

func (j *joinCodes) takeConnectedWaits(compID string, accept func(needID string, paired bool) bool, now time.Time) []matchedConnectWait {
	if j == nil || compID == "" {
		return nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	for id, w := range j.waits {
		if now.Sub(w.at) > JoinCodeTTL {
			delete(j.waits, id)
		}
	}
	b, ok := j.byApp[compID]
	if !ok {
		return nil
	}
	w, ok2 := j.waits[b.needID]
	if !ok2 {
		delete(j.byApp, compID)
		return nil
	}
	if accept != nil && !accept(b.needID, b.paired) {
		return nil
	}
	delete(j.byApp, compID)
	delete(j.waits, b.needID)
	return []matchedConnectWait{{needID: b.needID, shareOrigin: w.shareOrigin, paired: b.paired}}
}

// make is a new code for owner. When compID is non-empty (an existing computer owned by owner that
// the desktop app is re-enabling), it binds needID strictly to that compID (or to whichever new
// appID pairs with this single-use code), never matching unrelated computers owned by owner.
func (j *joinCodes) make(owner, needID, compID string, shareOrigin bool, now time.Time) (string, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	for c, v := range j.codes {
		if now.Sub(v.at) > JoinCodeTTL {
			delete(j.codes, c)
		}
	}
	if len(j.codes) >= joinCodesMax {
		return "", false
	}
	b := make([]byte, 10)
	_, _ = rand.Read(b)
	code := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b)
	j.codes[code] = joinCode{owner: owner, at: now, needID: needID, shareOrigin: shareOrigin}
	if needID != "" && owner != "" {
		for appID, prev := range j.byApp {
			if prev.needID == needID {
				delete(j.byApp, appID)
			}
		}
		j.waits[needID] = connectWait{shareOrigin: shareOrigin, at: now}
		if compID != "" {
			j.byApp[compID] = connectBind{needID: needID, paired: false}
		}
	}
	return code, true
}

// take uses code up: whose it was (give puts it back).
func (j *joinCodes) take(code string, now time.Time) (joinCode, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	v, ok := j.codes[code]
	if !ok {
		return joinCode{}, false
	}
	delete(j.codes, code)
	return v, now.Sub(v.at) <= JoinCodeTTL
}

// give puts back code, taken for a pairing that made nothing.
func (j *joinCodes) give(code string, v joinCode) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.codes[code] = v
}

// joinCodeMake is POST /v1/internal/computers/code.
func (s *Server) joinCodeMake(w http.ResponseWriter, r *http.Request) {
	c := callerOf(r)
	if !s.actsInPerson(c) {
		s.forbid(w, r, &access.Denied{What: "making a join code", Need: access.NeedPerson})
		return
	}
	owner := s.pairerOf(c)
	if owner == "" && c.Host() && s.st != nil {
		if m, err := s.st.AccessList(store.Host); err == nil && m.Master != "" {
			owner = strings.TrimPrefix(m.Master, s.self+"/")
		}
	}
	if owner == "" {
		s.forbid(w, r, &access.Denied{What: "making a join code", Need: access.NeedLogin, Rule: "a personal computer belongs to one person"})
		return
	}
	var ask api.JoinCodeAsk
	if r.ContentLength != 0 {
		if !readJSON(w, r, &ask) {
			return
		}
	}
	var boundCompID string
	if ask.Need != "" {
		cf, ok := s.asks.lookup(ask.Need, true)
		if !ok || cf.Kind != api.NeedComputerConnect {
			refuse(w, fault.NoSuchNeed, "no such computer connection request waiting")
			return
		}
		if !s.mayHandleNeed(c, cf) {
			s.forbid(w, r, needRefusal(c, cf))
			return
		}
		if strings.TrimSpace(ask.Computer) != "" {
			id, err := s.ownedComputerID(c, ask.Computer)
			if err != nil {
				s.error(w, r, err)
				return
			}
			boundCompID = id
		}
	}
	now := time.Now()
	code, ok := s.joins.make(owner, ask.Need, boundCompID, ask.ShareOrigin, now)
	if !ok {
		refuse(w, fault.TooManyPending, "too many join codes waiting: try again later")
		return
	}
	reply(w, http.StatusOK, api.JoinCode{Code: code, ExpiresAt: now.Add(JoinCodeTTL).UnixMilli()})
}

// pairByCode pairs computer m at once by its join code (taken out of m), with nobody asked: the
// code's owner's, a new app by the name it asked by (pairAsk found it free). The request to ask
// after, as any pairing's.
func (s *Server) pairByCode(w http.ResponseWriter, r *http.Request, m api.PairRequest, source string, now time.Time) {
	code := m.JoinCode
	m.JoinCode = ""
	if m.OS == "" {
		refuse(w, fault.BadCode, "a join code is a computer's")
		return
	}
	jc, ok := s.joins.take(code, now)
	if !ok {
		refuse(w, fault.BadCode.At(http.StatusForbidden), "the join code is used, expired or not one: get a new line from the page")
		return
	}
	owner := jc.owner
	p, err := s.pairAllowed(api.Need{Kind: api.NeedAppJoin, Name: m.Name, Pair: &m}, owner)
	if err != nil {
		// Nothing made (its name taken meanwhile, as likely as not): the code is not spent.
		s.joins.give(code, jc)
		s.nameRefused(w, r, m.Name, err)
		return
	}
	if jc.needID != "" {
		s.joins.mu.Lock()
		s.joins.byApp[p.app.ID] = connectBind{needID: jc.needID, paired: true}
		s.joins.mu.Unlock()
	}
	req := randHex(16)
	ps := s.pairs
	ps.mu.Lock()
	s.prunePairsLocked(now)
	ps.reqs[req] = &pairReq{source: source, at: now, token: p.token, direct: true}
	ps.mu.Unlock()
	s.logf("server: %s (%s, %s) joined by a code as %s's computer %s", m.Name, m.OS, source, cmp.Or(owner, "nobody"), p.app.ID)
	reply(w, http.StatusOK, api.Pairing{Request: req})
}

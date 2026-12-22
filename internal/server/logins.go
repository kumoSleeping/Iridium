package server

import (
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/fault"
	"github.com/kumoSleeping/iridium/internal/gate"
	serverlink "github.com/kumoSleeping/iridium/internal/link"
	"github.com/kumoSleeping/iridium/internal/satori"
)

// Logins of apps (draft 二「接入」, decision 12): an app names the login it speaks as by
// HeaderLogin, its ID within the app. One it speaks as the first time waits for a person: the
// request is refused (403 login_pending, nothing kept) and a login_join need asks. Allowed, its
// row is approved and its requests go through as it; denied or removed, it asks again as it next
// speaks. An app has at most loginsPending waiting.

// HeaderLogin is the header naming the login an app speaks as (Satori's).
const HeaderLogin = "Satori-User-ID"

const (
	loginsPending = 20
	loginMaxLen   = 64
)

// withLogin puts the login an app speaks as into the caller, once approved; else refuses. A
// computer's own TOKEN is its executor's: it connects (/v1/internal/exec) and nothing more
// (kumo, 2026-12-04: it speaks for nobody; clichat.go).
func (s *Server) withLogin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		login := r.Header.Get(HeaderLogin)
		id, ok := gate.FromContext(r.Context())
		if !ok || id.App == "" || !s.isNodeApp(id.App) {
			r.Header.Del(serverlink.HopsHeader)
		} else {
			r.Header.Set(serverlink.HopsHeader, joinHops(appendUnique(parseHops(r.Header.Get(serverlink.HopsHeader)), id.App)))
		}
		if ok && id.Session == "" && s.computerToken(id) && r.URL.Path != execPath && r.URL.Path != execNamePath && r.URL.Path != execUpgradePath {
			refuse(w, fault.NoPermission, "a computer's TOKEN on "+s.ownName()+" is its executor's alone ("+execPath+"): log in with ir login")
			return
		}
		if ok && id.App == s.self && id.Session == "" && !id.Local {
			// This node's app speaks only for its logins (people), which joined by invites
			// (approved as they did).
			info, there := s.gate().Seen(login)
			if login == "" || !there {
				refuse(w, fault.LoginMismatch, s.ownName()+"'s own app must speak for one of its logins")
				return
			}
			id.Login, id.Name = info.ID, info.Name
			next.ServeHTTP(w, r.WithContext(gate.NewContext(r.Context(), id)))
			return
		}
		if login == "" || !ok || id.App == "" || id.Host() || id.Session != "" {
			next.ServeHTTP(w, r)
			return
		}
		// Another Iridium's agent's ir, sent on from there: its session's login, not the app's
		// (withAgent, linkAgent).
		if sid := r.Header.Get(HeaderSession); sid != "" {
			if _, ok := s.linkAgent(id, sid, r.Header.Get(serverlink.CallbackHeader)); ok {
				next.ServeHTTP(w, r)
				return
			}
		}
		if !validLogin(login) {
			refuse(w, fault.BadLogin, "a login's ID: 1 to 64 characters, no / and no control characters")
			return
		}
		// Let in as an app since renamed to its node ID or removed: no login of it is made.
		info, ok := s.gate().Endpoint(id.App)
		if !ok {
			refuse(w, fault.NoSuchApp.At(http.StatusConflict), "no such app (renamed or removed): ask again")
			return
		}
		if s.ownAgentLogin(id.App, login) {
			s.forbid(w, r, errOwnAgent)
			return
		}
		now := time.Now()
		l, there, err := s.st.Login(id.App, login)
		if err != nil {
			s.error(w, r, err)
			return
		}
		if there && !l.ApprovedAt.IsZero() {
			if now.Sub(l.LastActive) > time.Minute {
				_ = s.st.TouchLogin(id.App, login, now)
			}
			id.Login = login
			next.ServeHTTP(w, r.WithContext(gate.NewContext(r.Context(), id)))
			return
		}
		// One approved at once (gate.ApprovesLogin: another Iridium's, docs/link.md "重新设计"):
		// kept so, and through as it.
		if s.gate().ApprovesLogin(id.App) {
			if _, err := s.st.AddApprovedLogin(id.App, login, login, now); err != nil {
				s.error(w, r, err)
				return
			}
			if _, err := s.st.ApproveLogin(id.App, login, now); err != nil {
				s.error(w, r, err)
				return
			}
			if !there {
				s.logf("server: %s speaks as a new login %s, approved", id.App, login)
				if s.sat != nil {
					s.sat.LoginEvent(id.App, "login-added", satori.LoginInfo{ID: login, Name: login})
				}
				s.terminalsChanged()
			}
			id.Login = login
			next.ServeHTTP(w, r.WithContext(gate.NewContext(r.Context(), id)))
			return
		}
		if !there && s.appManagedLogins(info) {
			added, err := s.approveManagedLogin(info, login, now)
			if err != nil {
				s.error(w, r, err)
				return
			}
			if added {
				s.sat.LoginEvent(id.App, "login-added", satori.LoginInfo{ID: login, Name: login})
				s.terminalsChanged()
			}
			l, there, err = s.st.Login(id.App, login)
			if err != nil {
				s.error(w, r, err)
				return
			}
			if there && !l.ApprovedAt.IsZero() {
				id.Login = login
				next.ServeHTTP(w, r.WithContext(gate.NewContext(r.Context(), id)))
				return
			}
		}
		if !there {
			added, err := s.st.AddLogin(id.App, login, login, loginsPending, now)
			if err != nil {
				s.error(w, r, err)
				return
			}
			if !added {
				refuse(w, fault.TooManyPending, "too many logins of this app wait to be approved on "+s.ownName())
				return
			}
			// A concurrent request may have enrolled this login while AddLogin was waiting.
			if l, found, err := s.st.Login(id.App, login); err != nil {
				s.error(w, r, err)
				return
			} else if found && !l.ApprovedAt.IsZero() {
				id.Login = login
				next.ServeHTTP(w, r.WithContext(gate.NewContext(r.Context(), id)))
				return
			}
		}
		app := s.appOf(info)
		nd, added := s.asks.addUnless(func(n api.Need) bool {
			return n.Kind == api.NeedLoginJoin && n.App != nil && n.App.ID == id.App && n.Login == login
		}, api.Need{Kind: api.NeedLoginJoin, Name: login, Login: login, Asker: info.Name, App: &app})
		if added {
			s.logf("server: %s speaks as a new login %s, need %s", info.Name, login, nd.ID)
			s.terminalsChanged()
		}
		refuse(w, fault.LoginPending, "this login waits to be approved on "+s.ownName())
	})
}

// validLogin: id may be a login's ID.
func validLogin(id string) bool {
	if id == "" || len(id) > loginMaxLen || !utf8.ValidString(id) || strings.Contains(id, "/") {
		return false
	}
	return !strings.ContainsFunc(id, unicode.IsControl)
}

// execPath is where an executor connects; execNamePath, where a computer renames itself.
const (
	execPath        = "/v1/internal/exec"
	execNamePath    = "/v1/internal/exec/name"
	execUpgradePath = "/v1/internal/exec/upgrade"
)

// computerToken reports whether id is a computer's own TOKEN (an app that is a computer).
func (s *Server) computerToken(id gate.Identity) bool {
	if id.App == "" || id.Host() || id.App == s.self {
		return false
	}
	info, ok := s.gate().Endpoint(id.App)
	return ok && s.isComputer(info)
}

const managedLoginsPrefix = "app-managed-logins:"

func (s *Server) appMayManageLogins(info gate.EndpointInfo) bool {
	return info.Kind == gate.KindChannel && !info.Host() && info.ID != s.self && !isNode(info) && !s.isComputer(info)
}

func (s *Server) appManagedLogins(info gate.EndpointInfo) bool {
	return s.appMayManageLogins(info) && s.st.Kept(managedLoginsPrefix+info.ID) == "true"
}

func (s *Server) setAppManagedLogins(w http.ResponseWriter, r *http.Request) {
	c := callerOf(r)
	appID := r.PathValue("id")
	if c.byAgent() || c.script != "" || (!s.manager(c) && !s.ownBot(c, appID)) {
		s.forbid(w, r, errManageApps)
		return
	}
	var req struct {
		On *bool `json:"on"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if req.On == nil {
		refuse(w, fault.BadRequest, "on is required")
		return
	}
	s.accessMu.Lock()
	defer s.accessMu.Unlock()
	if !s.manager(c) && !s.ownBot(c, appID) {
		s.forbid(w, r, errManageApps)
		return
	}
	info, ok := s.appRef(appID)
	if !ok || !s.appMayManageLogins(info) {
		refuse(w, fault.NoSuchApp, "no such app")
		return
	}
	key := managedLoginsPrefix + info.ID
	var err error
	if *req.On {
		err = s.st.Keep(key, "true")
	} else {
		err = s.st.ForgetKept(key)
	}
	if err != nil {
		s.error(w, r, err)
		return
	}
	s.terminalsChanged()
	reply(w, http.StatusOK, s.appOf(info))
}

func (s *Server) approveManagedLogin(info gate.EndpointInfo, login string, now time.Time) (bool, error) {
	s.accessMu.Lock()
	defer s.accessMu.Unlock()
	if live, ok := s.gate().Endpoint(info.ID); !ok || !s.appManagedLogins(live) {
		return false, nil
	}
	return s.st.AddApprovedLogin(info.ID, login, login, now)
}

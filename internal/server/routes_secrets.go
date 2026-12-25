package server

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/kumoSleeping/iridium/internal/access"
	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/ctx/assemble"
	"github.com/kumoSleeping/iridium/internal/fault"
	"github.com/kumoSleeping/iridium/internal/gate"
	"github.com/kumoSleeping/iridium/internal/secrets"
	"github.com/kumoSleeping/iridium/internal/store"
)

// The credentials (plan "凭据", docs/api.md "凭据"): stored from a panel, a person's ir, a channel
// that may, or an agent's ir through a panel's confirmation that types the value; used by ir run
// alone, whose values never go back out but to it; masked in what the API gives of transcripts.

// maxNote is the longest note a secret may have, in characters.
const maxNote = 200

// vault is what the server keeps of the credentials in memory: the masks of their values, and the
// uses panels allowed (once, by confirmation; or for the rest of a session's process).
type vault struct {
	json atomic.Pointer[secrets.Masker] // in JSON strings
	text atomic.Pointer[secrets.Masker] // in plain text

	mu       sync.Mutex
	grants   map[string]grant     // allowed secret-use confirmations, by id: one use each
	sessions map[string]allowance // allowed for the rest of a session, by session
}

type grant struct {
	session string
	names   []string
	at      time.Time
}

type allowance struct {
	proc  int // the session's process it holds for
	names map[string]bool
}

func newVault() *vault {
	return &vault{grants: map[string]grant{}, sessions: map[string]allowance{}}
}

// reloadSecrets makes the masks again from the stored values.
func (s *Server) reloadSecrets() {
	vals, err := s.st.SecretValues()
	if err != nil {
		s.logf("server: secrets: %v", err)
	}
	// The GitHub tokens too (routes_github.go).
	if vals == nil {
		vals = map[string]string{}
	}
	for n, v := range s.st.GitHubTokens() {
		vals[n] = v
	}
	// The TOKENs of the links to other Iridiums (links.go).
	if s.links != nil {
		for id, v := range s.links.Tokens() {
			vals["LINK_"+strings.ToUpper(id)] = v
		}
	}
	s.vault.json.Store(secrets.NewMasker(vals, secrets.MinShown, true))
	s.vault.text.Store(secrets.NewMasker(vals, secrets.MinShown, false))
}

// MaskText is s with the known values replaced by [secret:NAME].
func (s *Server) MaskText(t string) string { return s.vault.text.Load().MaskString(t) }

func (s *Server) jsonMask() *secrets.Masker { return s.vault.json.Load() }

// masked serves h with the known values masked in what it writes (transcripts, JSON and event
// streams alike); a value split across writes is masked too.
func (s *Server) masked(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		mw := &maskedWriter{ResponseWriter: w}
		mw.mw = secrets.NewWriter(w, s.jsonMask)
		h(mw, r)
		_ = mw.mw.Close()
	}
}

type maskedWriter struct {
	http.ResponseWriter
	mw *secrets.Writer
}

func (m *maskedWriter) Write(b []byte) (int, error) { return m.mw.Write(b) }

func (m *maskedWriter) Flush() {
	if f, ok := m.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (m *maskedWriter) Unwrap() http.ResponseWriter { return m.ResponseWriter }

func (s *Server) secretRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/internal/secrets", s.listSecrets)
	mux.HandleFunc("PUT /v1/internal/secrets/{name}", s.setSecret)
	mux.HandleFunc("DELETE /v1/internal/secrets/{name}", s.deleteSecret)
	mux.HandleFunc("POST /v1/internal/secrets/use", s.useSecrets)
}

// terminalName is terminal id's name, for lists; the ID if it is gone.
func (s *Server) terminalName(id string) string {
	if n := s.Tag(id); n != "" {
		return n
	}
	if id == gate.HostID {
		return gate.HostName
	}
	return id
}

// secretRights: what c may do with credential name (docs/access.md): the host's own entry uses
// and manages every one (its agents use them); otherwise its roster says, the turn's login for an
// agent: Master and admin rows manage, any row uses, "<node>/*" for every person here.
// An agent manages as its turn's person (inPerson).
func (s *Server) secretRights(c caller, name string) (use, manage bool) {
	hs, revoked := s.holders(c)
	if revoked {
		return false, false
	}
	inPerson := s.inPerson(c)
	for _, h := range hs {
		if h.Host() {
			use = true
			if inPerson {
				manage = true
			}
		} else {
			a := s.can(h.Identity, store.SecretMachine(name))
			if by := s.speaker(h); by != "" && !s.answersFor(by, h.Identity) && !s.boundAt(s.secretOwner(name), by) {
				a = store.Access{} // only named by that Iridium: each use asked, as one not on the roster
			}
			if a.Bash {
				use = true
			}
			if a.Admin && inPerson {
				manage = true
			}
		}
		if use && (manage || !inPerson) {
			break
		}
	}
	return use, manage
}

// secretOwner is credential name's Master.
func (s *Server) secretOwner(name string) string {
	m, _ := s.st.AccessList(store.SecretMachine(name))
	return m.Master
}

// secretMaster is who becomes the Master of a credential c stores first: c's login, any login of
// this node; the host's Master for the host's own entry.
func (s *Server) secretMaster(c caller) string {
	if c.member {
		return s.personID(s.loginFor(c))
	}
	if c.Web() {
		return c.ID()
	}
	m, _ := s.st.AccessList(store.Host)
	return m.Master
}

// errSecretManage: replacing, changing or deleting a credential is its Master's, its roster's
// admins' and the host's own entry's.
var errSecretManage = &access.Denied{What: "changing a credential", Need: access.NeedRule, Rule: "its Master or an Admin of its roster"}

func (s *Server) secretInfo(c caller, sec store.Secret, uses map[string]int, last map[string]store.SecretUse) api.SecretInfo {
	scope := api.SecretScope(sec.Scope)
	_, manage := s.secretRights(c, sec.Name)
	info := api.SecretInfo{Name: sec.Name, Note: sec.Note, Scope: scope, Workspaces: sec.Workspaces, Always: sec.Always,
		By: s.terminalName(sec.By), Master: sec.Master, Manage: manage, CreatedAt: sec.CreatedAt, UpdatedAt: sec.UpdatedAt, Uses: uses[sec.Name]}
	if u, ok := last[sec.Name]; ok {
		su := s.secretUse(u)
		info.LastUse = &su
	}
	return info
}

func (s *Server) secretUse(u store.SecretUse) api.SecretUse {
	return api.SecretUse{Secret: u.Secret, Session: u.Session, Terminal: s.terminalName(u.Terminal), Command: u.Command, At: u.At}
}

// listSecrets: names, notes, scopes, who stored them, their uses; never a value. The ones c may
// use (secretRights): the host's own entry every one; a login of this node, an agent's ir in its
// turn too (it learns which names there are), those its roster gives it.
func (s *Server) listSecrets(w http.ResponseWriter, r *http.Request) {
	c := callerOf(r)
	if !c.Host() && !c.Web() && !c.socket && !c.commandSocket {
		s.forbid(w, r, errHostSecrets)
		return
	}
	all, err := s.st.Secrets()
	if err != nil {
		s.error(w, r, err)
		return
	}
	counts, last, err := s.st.SecretUseCounts()
	if err != nil {
		s.error(w, r, err)
		return
	}
	uses, err := s.st.SecretUses("", 50)
	if err != nil {
		s.error(w, r, err)
		return
	}
	out := api.Secrets{Secrets: []api.SecretInfo{}, Uses: []api.SecretUse{}}
	seen := map[string]bool{}
	for _, sec := range all {
		if use, _ := s.secretRights(c, sec.Name); use {
			seen[sec.Name] = true
			out.Secrets = append(out.Secrets, s.secretInfo(c, sec, counts, last))
		}
	}
	for _, u := range uses {
		if seen[u.Secret] {
			out.Uses = append(out.Uses, s.secretUse(u))
		}
	}
	reply(w, http.StatusOK, out)
}

var errHostSecrets = &access.Denied{What: "credentials", Need: access.NeedRule, Rule: "a login of this Iridium in person, or this machine's own way in"}

func validScope(sc api.SecretScope) bool {
	return sc == "" || sc == api.ScopeAll || sc == api.ScopeWorkspaces
}

// setSecret stores or replaces a secret: from a panel or a person's ir at once, from a channel
// that may (value and note only), from an agent's ir through a confirmation whose panel types the
// value.
func (s *Server) setSecret(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !secrets.ValidName(name) {
		refuse(w, fault.BadRequest, "a secret's name is capitals, digits and _, a letter first, at most 64")
		return
	}
	var req api.SetSecret
	if !readJSON(w, r, &req) {
		return
	}
	switch {
	case len(req.Value) > secrets.MaxValue:
		refuse(w, fault.BadRequest, "the value is too long (64 KiB at most)")
		return
	case req.Note != nil && utf8.RuneCountInString(*req.Note) > maxNote:
		refuse(w, fault.BadRequest, "the note is too long (200 characters at most)")
		return
	case !validScope(req.Scope):
		refuse(w, fault.BadRequest, `scope is "all" or "workspaces"`)
		return
	}
	c := callerOf(r)
	// Who manages it and its writing together (two storing one new name at once).
	s.accessMu.Lock()
	defer s.accessMu.Unlock()
	old, err := s.st.Secret(name)
	exists := err == nil
	if err != nil && !errors.Is(err, store.ErrNoSecret) {
		s.error(w, r, err)
		return
	}
	if c.agent {
		note := old.Note
		if req.Note != nil {
			note = strings.TrimSpace(*req.Note)
		}
		n := api.Need{Kind: api.NeedSecretSet, Name: name, Note: note, Replace: exists, Asker: c.Name, Session: c.session}
		if c.member { // its session is another Iridium's: known by its person
			n.Origin = c.ID()
		}
		cf := s.askToStoreSecret(n)
		s.logf("server: %s asks a person for the secret %s, need %s", c.Name, name, cf.ID)
		reply(w, http.StatusAccepted, api.Pending{Need: cf})
		return
	}
	// A new one: any login of this node in person, or the host's own entry, its Master then (the
	// composer's 存, chat/savesecret.tsx, too). One there: who manages it.
	_, manage := s.secretRights(c, name)
	switch {
	case !s.inPerson(c) || !c.Host() && !c.Web():
		s.forbid(w, r, errHostSecrets)
		return
	case exists && !manage:
		s.forbid(w, r, errSecretManage)
		return
	case req.Value == "" && !exists:
		refuse(w, fault.BadRequest, "no value")
		return
	}
	sec := old
	if !exists {
		sec = store.Secret{Name: name, Scope: string(api.ScopeAll), Master: s.secretMaster(c)}
	}
	if req.Note != nil {
		sec.Note = strings.TrimSpace(*req.Note)
	}
	if req.Scope != "" {
		sec.Scope = string(req.Scope)
		sec.Workspaces = []int64{}
		if req.Scope == api.ScopeWorkspaces {
			sec.Workspaces = slices.Compact(slices.Sorted(slices.Values(req.Workspaces)))
		}
	}
	if req.Always != nil {
		sec.Always = *req.Always
	}
	if req.Value != "" {
		sec.By = c.ID()
		err = s.st.PutSecret(sec, req.Value)
	} else {
		err = s.st.SetSecretMeta(sec)
	}
	if err != nil {
		s.error(w, r, err)
		return
	}
	s.reloadSecrets()
	s.logf("server: %s stored the secret %s", c.Name, name)
	if req.Value != "" && req.Session != "" {
		s.hintStored(c, req.Session, sec, req.Value)
	}
	s.replySecret(w, r, c, name)
}

// hintStored: a credential stored from session id's composer (chat/savesecret.tsx; kumo,
// 2026-12-01: 存好了，这个会话的 Agent 能收到简短提示): each agent there, the session's own or the
// channel's, is told after the next message it is given its name, what shows of the value, its
// note and how to use it (assemble.SecretStored), never the value. One c does not see: none.
func (s *Server) hintStored(c caller, id string, sec store.Secret, value string) {
	ch, _, err := s.seeingChannel(c, id)
	if err != nil {
		return
	}
	line := assemble.SecretStored(sec.Name, secrets.Glimpse(value), sec.Note)
	to := s.ch.Agents(ch)
	if len(to) == 0 {
		to = []string{ch}
	}
	for _, a := range to {
		s.m.Hint(a, "secret:"+sec.Name, line)
	}
}

func (s *Server) replySecret(w http.ResponseWriter, r *http.Request, c caller, name string) {
	sec, err := s.st.Secret(name)
	if err != nil {
		s.error(w, r, err)
		return
	}
	counts, last, _ := s.st.SecretUseCounts()
	reply(w, http.StatusOK, s.secretInfo(c, sec, counts, last))
}

// deleteSecret: a person who manages it (secretRights), with its uses and roster.
func (s *Server) deleteSecret(w http.ResponseWriter, r *http.Request) {
	c, name := callerOf(r), r.PathValue("name")
	if !s.inPerson(c) || !c.Host() && !c.Web() {
		s.forbid(w, r, errSecretManage)
		return
	}
	s.accessMu.Lock()
	defer s.accessMu.Unlock()
	if _, err := s.st.Secret(name); err != nil {
		s.gateDone(w, r, err)
		return
	}
	if _, manage := s.secretRights(c, name); !manage {
		s.forbid(w, r, errSecretManage)
		return
	}
	if err := s.st.DeleteSecret(name); err != nil {
		s.gateDone(w, r, err)
		return
	}
	s.reloadSecrets()
	s.logf("server: %s deleted the secret %s", c.Name, name)
	reply(w, http.StatusOK, map[string]any{"ok": true})
}

// knownSession reports whether session (the caller's) uses credentials without a confirmation: run
// by a person at the machine, opened by none through Iridium or by the host, or by an app or login
// still there. Claude's sessions are as any other's.
func (s *Server) knownSession(c caller, session string) bool {
	if c.machine() {
		return true
	}
	id := ""
	if session != "" {
		id = s.st.Opener(session)
	}
	if id == "" || id == gate.HostID {
		return true
	}
	_, ok := s.gate().Endpoint(id)
	return ok
}

// authorizeSecrets enforces the canonical credential policy (existence, workspace scope, roster
// rights, "always confirm" approval cards) and records secret-use audit rows. Writes the HTTP
// error or 202 approval response and returns ok=false when not yet authorized.
func (s *Server) authorizeSecrets(w http.ResponseWriter, r *http.Request, c caller, rawNames []string, session, command, confirm string, allowInPersonManage bool) ([]string, bool) {
	var names []string
	for _, n := range rawNames {
		if !secrets.ValidName(n) {
			refuse(w, fault.BadRequest, "bad secret name "+n)
			return nil, false
		}
		if !slices.Contains(names, n) {
			names = append(names, n)
		}
	}
	if len(names) == 0 || len(names) > 32 {
		refuse(w, fault.BadRequest, "name 1 to 32 secrets")
		return nil, false
	}
	if confirm != "" {
		if n, ok := s.asks.lookup(confirm, false); ok && n.CommandTerm != "" &&
			(n.CommandTerm != c.commandTerm || n.Origin != c.ID()) {
			s.forbid(w, r, &access.Denied{Need: access.NeedRule, Rule: "the credential approval belongs to its original command"})
			return nil, false
		}
	}
	if utf8.RuneCountInString(command) > 120 {
		command = string([]rune(command)[:119]) + "…"
	}
	own := s.knownSession(c, session)
	inPerson := allowInPersonManage && s.inPerson(c)
	var need []string
	always := false
	for _, n := range names {
		sec, err := s.st.Secret(n)
		if errors.Is(err, store.ErrNoSecret) {
			refuse(w, fault.NoSuchSecret, "no secret "+n+" (ir secret set "+n+")")
			return nil, false
		}
		if err != nil {
			s.error(w, r, err)
			return nil, false
		}
		if !c.machine() {
			switch api.SecretScope(sec.Scope) {
			case api.ScopeWorkspaces:
				if !inPerson {
					st, err := s.ss.State(session)
					if err != nil || !slices.Contains(sec.Workspaces, st.Workspace) {
						s.forbid(w, r, &access.Denied{What: "credential " + n, Rule: "it is not for this session's folder group"})
						return nil, false
					}
				}
			}
			// Not on its roster: each use is allowed by who manages it (mayAnswerSecretUse), never
			// for the rest of the session.
			use, manage := s.secretRights(c, n)
			if inPerson && manage {
				continue
			}
			if sec.Always || !use || (!own && !s.vault.allowed(s, session, n)) {
				need = append(need, n)
				always = always || sec.Always || !use // no "this session" for it
			}
		}
	}
	if len(need) > 0 && !s.vault.use(confirm, session, need) {
		n := api.Need{Kind: api.NeedSecretUse, Secrets: need, Command: command, Always: always, Asker: c.Name, Session: session, Origin: c.ID()}
		if c.commandSocket {
			n = s.waitForCredentialInCommand(c, n)
		}
		cf := s.asks.addNeed(n)
		s.logf("server: %s asks a person to use %s, need %s", c.Name, strings.Join(need, ", "), cf.ID)
		reply(w, http.StatusAccepted, api.Pending{Need: cf})
		return nil, false
	}
	for _, n := range names {
		if err := s.st.AddSecretUse(store.SecretUse{Secret: n, Session: session, Terminal: c.ID(), Command: command}); err != nil {
			s.logf("server: a use of %s: %v", n, err)
		}
	}
	s.logf("server: %s used %s (%s)", c.Name, strings.Join(names, ", "), command)
	return names, true
}

// useSecrets gives ir run the values it asked for, if their scopes let the session have them and
// no panel must allow it first (202: a secret-use confirmation; ir run asks again with its ID once
// it is allowed). Each use is recorded. On the unix socket only: values never go over the network.
func (s *Server) useSecrets(w http.ResponseWriter, r *http.Request) {
	c := callerOf(r)
	if !c.socket && !c.commandSocket {
		s.forbid(w, r, &access.Denied{What: "using credentials", Need: access.NeedHost, Rule: "Use an authorized host command on the credential's node. Credential values stay there"})
		return
	}
	var req api.UseSecrets
	if !readJSON(w, r, &req) {
		return
	}
	session := c.session
	if session == "" {
		session = req.Session
	}
	names, ok := s.authorizeSecrets(w, r, c, req.Names, session, req.Command, req.Confirm, false)
	if !ok {
		return
	}
	out := api.SecretValues{Values: map[string]string{}}
	for _, n := range names {
		v, err := s.st.SecretValue(n)
		if err != nil {
			s.error(w, r, err)
			return
		}
		out.Values[n] = v
	}
	reply(w, http.StatusOK, out)
}

// allowSecretUse is a panel allowing secret-use confirmation cf: once, or for the rest of the
// session's process (forSession; not for a secret confirmed every time).
func (s *Server) allowSecretUse(cf api.Need, forSession bool) {
	v := s.vault
	v.mu.Lock()
	defer v.mu.Unlock()
	now := time.Now()
	for id, g := range v.grants {
		if now.Sub(g.at) > NeedTTL {
			delete(v.grants, id)
		}
	}
	v.grants[cf.ID] = grant{session: cf.Session, names: cf.Secrets, at: now}
	if !forSession || cf.Always || cf.Session == "" {
		return
	}
	proc := 0
	if st, err := s.ss.State(cf.Session); err == nil {
		proc = st.Proc
	}
	a := v.sessions[cf.Session]
	if a.names == nil || a.proc != proc {
		a = allowance{proc: proc, names: map[string]bool{}}
	}
	for _, n := range cf.Secrets {
		a.names[n] = true
	}
	v.sessions[cf.Session] = a
}

// allowed reports whether session may use secret name without asking: a panel allowed it for the
// session, and the session's process is the one it was allowed for (one that stopped forgets).
func (v *vault) allowed(s *Server, session, name string) bool {
	if session == "" {
		return false
	}
	v.mu.Lock()
	a, ok := v.sessions[session]
	v.mu.Unlock()
	if !ok || !a.names[name] {
		return false
	}
	if st, err := s.ss.State(session); err == nil && (st.Proc != a.proc || (st.Hosted && !st.Live)) {
		v.mu.Lock()
		delete(v.sessions, session)
		v.mu.Unlock()
		return false
	}
	return true
}

// use spends allowed confirmation id on names for session: true if it covers them.
func (v *vault) use(id, session string, names []string) bool {
	if id == "" {
		return false
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	g, ok := v.grants[id]
	if !ok || g.session != session || time.Since(g.at) > NeedTTL {
		return false
	}
	for _, n := range names {
		if !slices.Contains(g.names, n) {
			return false
		}
	}
	delete(v.grants, id)
	return true
}

// storeAsked stores the value panel c typed for secret-set confirmation cf: the note it was asked
// with, the scope it had (a new one: all). The caller holds accessMu.
func (s *Server) storeAsked(cf api.Need, value string, c caller) error {
	sec, err := s.st.Secret(cf.Name)
	if errors.Is(err, store.ErrNoSecret) {
		sec, err = store.Secret{Name: cf.Name, Scope: string(api.ScopeAll), Master: s.secretMaster(c)}, nil
	} else if _, manage := s.secretRights(c, cf.Name); err == nil && !manage {
		return errSecretManage
	}
	if err != nil {
		return err
	}
	sec.Note, sec.By = cf.Note, c.ID()
	if err := s.st.PutSecret(sec, value); err != nil {
		return err
	}
	s.reloadSecrets()
	s.logf("server: %s stored the secret %s for %s", c.Name, cf.Name, cf.Asker)
	return nil
}

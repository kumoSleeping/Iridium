package server

import (
	"bytes"
	"cmp"
	"encoding/base64"
	"errors"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/gate"
	"github.com/kumoSleeping/iridium/internal/secrets"
	"github.com/kumoSleeping/iridium/internal/store"
)

// Apps made by hand (kumo, 2026-12-02): a Bot (Koishi and the like) connects the standard Satori
// way, an address and a TOKEN filled in there, besides pairing (ir pair, the dsh plugin, Lite Bash).
// A non-guest person in person, or the host, makes one and renews its TOKEN; each TOKEN is
// shown once. An agent asks for either as it asks for a credential: a need a non-guest person
// allows, the TOKEN then stored as a credential (ir run --secret), never shown to the agent. A
// new app is as a paired one, its one login approved with it, so that
// its READY lists one to speak as.

func (s *Server) appMakeRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/internal/apps", s.makeApp)
	mux.HandleFunc("POST /v1/internal/apps/{id}/token", s.renewAppToken)
	mux.HandleFunc("PUT /v1/internal/apps/{id}/color", s.setAppColor)
}

const appColorPrefix = "app-color:"

// appColor is Bot id's colour ("" none).
func (s *Server) appColor(id string) api.Color { return api.Color(s.st.Kept(appColorPrefix + id)) }

func (s *Server) keepAppColor(id string, c api.Color) error {
	if c == "" {
		return s.st.ForgetKept(appColorPrefix + id)
	}
	return s.st.Keep(appColorPrefix+id, string(c))
}

// setAppColor is PUT /v1/internal/apps/{id}/color {color}: a Bot's colour, as its profile is
// changed (who manages, its owner).
func (s *Server) setAppColor(w http.ResponseWriter, r *http.Request) {
	c := callerOf(r)
	id := r.PathValue("id")
	if c.byAgent() || c.script != "" || (!s.manager(c) && !s.ownBot(c, id)) {
		s.forbid(w, r, errManageApps)
		return
	}
	var req api.AppColor
	if !readJSON(w, r, &req) {
		return
	}
	if !req.Color.Normalize() {
		s.error(w, r, errColor)
		return
	}
	info, ok := s.appRef(id)
	if !ok || !s.appMayManageLogins(info) {
		refuse(w, http.StatusUnprocessableEntity, "no_such_app", "no such app")
		return
	}
	if err := s.keepAppColor(info.ID, req.Color); err != nil {
		s.error(w, r, err)
		return
	}
	s.terminalsChanged()
	reply(w, http.StatusOK, s.appOf(info))
}

// madeBy: who may make or renew at once (a host admin in person, the host), or ask for it
// (an agent's ir); anyone else is refused here.
func (s *Server) madeBy(w http.ResponseWriter, r *http.Request, c caller) (agent, ok bool) {
	switch {
	case s.panel(c):
		return false, true
	case c.agent:
		return true, true
	}
	s.forbid(w, r, errApprove)
	return false, false
}

func (s *Server) appOwnerLogin(c caller) string {
	if webPerson(c) && c.Login != "" {
		return c.Login
	}
	if c.Host() {
		if c.Login != "" && c.Login != gate.HostID {
			return c.Login
		}
		return s.hostMasterLogin()
	}
	return ""
}

// makeApp is POST /v1/internal/apps {name, secret?}: the app and its TOKEN, once; an agent's, a
// need (app_make).
func (s *Server) makeApp(w http.ResponseWriter, r *http.Request) {
	c := callerOf(r)
	agent, ok := s.madeBy(w, r, c)
	if !ok {
		return
	}
	var req api.NewApp
	if !readJSON(w, r, &req) {
		return
	}
	if !req.Color.Normalize() {
		s.error(w, r, errColor)
		return
	}
	// A decor card: its agentName, colour and picture, where the request says none.
	var face []byte
	if req.Decor != "" {
		d, err := s.decorBy(req.Decor)
		if err != nil {
			s.error(w, r, err)
			return
		}
		req.Name = cmp.Or(strings.TrimSpace(req.Name), d.AgentName)
		req.Color = cmp.Or(req.Color, api.Color(d.Color))
		face, _, _, _ = s.st.Avatar(store.RoleProfileKey(d.ID))
	}
	if agent {
		if _, err := s.gate().CheckName(req.Name, ""); err != nil {
			s.appNameDone(w, r, err)
			return
		}
		s.askForToken(w, r, c, api.Need{Kind: api.NeedAppMake, Name: strings.TrimSpace(req.Name)}, req.Secret)
		return
	}
	info, tok, login, err := s.newApp(req.Name, s.appOwnerLogin(c))
	if err != nil {
		s.appNameDone(w, r, err)
		return
	}
	s.logf("server: %s made the app %s by hand", c.Name, info.Name)
	if req.Color != "" {
		if err := s.keepAppColor(info.ID, req.Color); err != nil {
			s.logf("server: %s's colour: %v", info.Name, err)
		}
	}
	if face != nil {
		if made, err := s.gate().UpdateProfile(info.ID, gate.Profile{Avatar: face}); err == nil {
			info = made
			s.botChanged(info.ID)
		} else {
			s.logf("server: %s's picture from its decor card: %v", info.Name, err)
		}
	}
	app := s.appOf(info)
	if info.Owner != "" {
		if o, ok := s.gate().Endpoint(info.Owner); ok && o.Kind == gate.KindPanel {
			app.Owner = &api.AppOwner{ID: o.ID, Name: o.Name}
		}
	}
	reply(w, http.StatusOK, api.Token{App: app, Token: tok, Login: login})
}

// newApp makes app name with its TOKEN, as a paired one is, and its one login (its
// ID, the last).
func (s *Server) newApp(name, owner string) (gate.EndpointInfo, string, string, error) {
	info, tok, err := s.gate().CreateApp(name, "")
	if err != nil {
		return info, "", "", err
	}
	if owner != "" {
		if owned, ownErr := s.gate().SetOwner(info.ID, owner); ownErr == nil {
			info = owned
		}
	}
	// Its one login: its ID Iridium's (newLoginID), its name the app's. The app is one bot (kumo,
	// 2026-12-02): Satori says the login by the app's name and face.
	login := newLoginID()
	added, err := s.st.AddApprovedLogin(info.ID, login, info.Name, time.Now())
	if err != nil {
		return info, "", "", err
	}
	if added {
		for _, l := range (satoriBackend{s}).Logins(info.ID) {
			s.sat.LoginEvent(info.ID, "login-added", l)
		}
	}
	s.terminalsChanged()
	return info, tok, login, nil
}

// renewAppToken is POST /v1/internal/apps/{id}/token: a new TOKEN for app {id}, once; the old one
// void and its connections closed now; an agent's, a need (app_token). Not the host, this node's
// app or a computer (its TOKEN is its executor's: it pairs again).
func (s *Server) renewAppToken(w http.ResponseWriter, r *http.Request) {
	c := callerOf(r)
	info, found := s.appRef(r.PathValue("id"))
	owner := found && s.ownBot(c, info.ID)
	agent := false
	if !owner {
		var ok bool
		agent, ok = s.madeBy(w, r, c)
		if !ok {
			return
		}
	}
	if !found || info.Kind != gate.KindChannel || info.Host() || s.isComputer(info) {
		refuse(w, http.StatusUnprocessableEntity, "no_such_app", "no such app")
		return
	}
	if agent {
		var req api.RenewAppToken
		if r.ContentLength != 0 && !readJSON(w, r, &req) {
			return
		}
		app := s.appOf(info)
		s.askForToken(w, r, c, api.Need{Kind: api.NeedAppToken, Name: info.Name, App: &app}, req.Secret)
		return
	}
	info, tok, err := s.renewAppAs(c, info.ID)
	if err != nil {
		s.gateDone(w, r, err)
		return
	}
	s.logf("server: %s renewed %s's TOKEN", c.Name, info.Name)
	s.terminalsChanged()
	reply(w, http.StatusOK, api.AppToken{Token: tok})
}

// Renewing a token also confers access to every role assigned to the app's logins.
func (s *Server) renewAppAs(c caller, id string) (gate.EndpointInfo, string, error) {
	s.accessMu.Lock()
	defer s.accessMu.Unlock()
	return s.renewAppLocked(c, id)
}

// The caller holds accessMu for the role check and token change.
func (s *Server) renewAppLocked(c caller, id string) (gate.EndpointInfo, string, error) {
	return s.gate().RenewToken(id)
}

// askForToken makes need nd of agent c, its TOKEN to be stored as the credential secret (none:
// <NAME>_TOKEN): 202 and the need, as a credential asked for is.
func (s *Server) askForToken(w http.ResponseWriter, r *http.Request, c caller, nd api.Need, secret string) {
	secret = strings.TrimSpace(secret)
	if secret == "" {
		secret = tokenSecretName(nd.Name)
	}
	if !secrets.ValidName(secret) {
		fail(w, http.StatusBadRequest, "a secret's name is capitals, digits and _, a letter first, at most 64")
		return
	}
	_, err := s.st.Secret(secret)
	if err != nil && !errors.Is(err, store.ErrNoSecret) {
		s.error(w, r, err)
		return
	}
	nd.Secrets, nd.Replace, nd.Asker, nd.Session = []string{secret}, err == nil, c.Name, c.session
	cf := s.asks.addNeed(nd)
	s.logf("server: %s asks a person for %s %s (its TOKEN as %s), need %s", c.Name, nd.Kind, nd.Name, secret, cf.ID)
	reply(w, http.StatusAccepted, api.Pending{Need: cf})
}

// tokenAllowed does what an allowed app_make or app_token need nd asks, as person c allowing it:
// the app made or its TOKEN renewed, the TOKEN stored as the credential, c's as a credential c
// stored is. The caller holds accessMu. st, the need's state, says the app, the
// credential and the address; never the TOKEN.
func (s *Server) tokenAllowed(nd api.Need, c caller, st *api.NeedState) error {
	var info gate.EndpointInfo
	var tok string
	var err error
	if nd.Kind == api.NeedAppMake {
		info, tok, _, err = s.newApp(nd.Name, s.appOwnerLogin(c))
	} else {
		if nd.App == nil {
			return errors.New("no app")
		}
		info, tok, err = s.renewAppLocked(c, nd.App.ID)
		s.terminalsChanged()
	}
	if err != nil {
		return err
	}
	name := nd.Secrets[0]
	sec, err := s.st.Secret(name)
	if errors.Is(err, store.ErrNoSecret) {
		sec, err = store.Secret{Name: name, Scope: string(api.ScopeAll), Master: s.secretMaster(c)}, nil
	}
	if err != nil {
		return err
	}
	sec.Note, sec.By = "Satori TOKEN · "+info.Name, c.ID()
	if err := s.st.PutSecret(sec, tok); err != nil {
		return err
	}
	s.reloadSecrets()
	s.logf("server: %s allowed %s %s for %s, its TOKEN stored as %s", c.Name, nd.Kind, info.Name, nd.Asker, name)
	st.Name, st.App, st.Secret, st.Endpoint = info.Name, info.ID, name, s.satoriEndpoint()
	return nil
}

// tokenSecretName is the credential an app's TOKEN is stored as when the agent names none:
// <NAME>_TOKEN, its name in capitals, digits and _ (APP_TOKEN when nothing of it is left).
func tokenSecretName(app string) string {
	var b strings.Builder
	under := false
	for _, r := range strings.ToUpper(app) {
		if r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
			under = false
		} else if !under && b.Len() > 0 {
			b.WriteByte('_')
			under = true
		}
	}
	n := strings.TrimRight(b.String(), "_")
	if n == "" || n[0] >= '0' && n[0] <= '9' {
		n = "APP_" + n
	}
	n = strings.TrimRight(n, "_")
	if len(n) > 58 {
		n = strings.TrimRight(n[:58], "_")
	}
	return n + "_TOKEN"
}

// satoriEndpoint is the address an app connects at: the public origin, else this machine's
// listening address (a loopback one for an unspecified host).
func (s *Server) satoriEndpoint() string {
	if o := s.origin(); o != "" {
		return o
	}
	host, port, err := net.SplitHostPort(s.cfg.Listen)
	if err != nil {
		return "http://" + s.cfg.Listen
	}
	if ip := net.ParseIP(host); host == "" || ip != nil && ip.IsUnspecified() {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port)
}

// appNameDone answers a name the gate turned down: taken 409, else as gateDone (bad_name 422).
func (s *Server) appNameDone(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, gate.ErrNameTaken) {
		refuse(w, http.StatusConflict, "name_taken", err.Error())
		return
	}
	s.gateDone(w, r, err)
}

type botFaceKey struct{ app, login string }
type botFaceData struct{ version, url string }

func (s *Server) forgetBotFaces(app string) {
	s.botFaces.Range(func(key, _ any) bool {
		if key.(botFaceKey).app == app {
			s.botFaces.Delete(key)
		}
		return true
	})
}

// botFace is login of app's face as its bot shows it (a data: URL): the login's own, else the
// app's; "" none.
func (s *Server) botFace(app, login string) string {
	img, v, ok, err := s.st.Avatar(s.loginAvatarKey(app, login))
	key := botFaceKey{app, login}
	if err != nil || !ok || len(img) == 0 {
		s.botFaces.Delete(key)
		img, v = s.gate().AvatarOf(app)
		key = botFaceKey{app: app}
	}
	if len(img) == 0 {
		s.botFaces.Delete(key)
		return ""
	}
	if u, ok := s.botFaces.Load(key); ok && u.(botFaceData).version == v {
		return u.(botFaceData).url
	}
	u := "data:" + http.DetectContentType(img) + ";base64," + base64.StdEncoding.EncodeToString(img)
	s.botFaces.Store(key, botFaceData{v, u})
	return u
}

// singleBotLogin returns the sole approved login ID of Bot app, if it has exactly one.
func (s *Server) singleBotLogin(app string) (string, bool) {
	if !s.isBotApp(app) || s.st == nil {
		return "", false
	}
	ls, err := s.st.Logins()
	if err != nil {
		return "", false
	}
	found := ""
	for _, l := range ls {
		if l.App == app && !l.ApprovedAt.IsZero() {
			if found != "" {
				return "", false
			}
			found = l.ID
		}
	}
	return found, found != ""
}

// App-wide changes also tell linked peers to refresh the server face. For a single-login Bot,
// clear any divergent login avatar override so the app profile avatar stays the single source of truth.
func (s *Server) botChanged(id string) {
	if login, ok := s.singleBotLogin(id); ok {
		key := s.loginAvatarKey(id, login)
		if _, _, exists, err := s.st.Avatar(key); err == nil && exists {
			_ = s.st.DeleteAvatar(key)
			s.botFaces.Delete(botFaceKey{id, login})
		}
	}
	s.tellLogins(id, "")
}

func (s *Server) tellLogins(id, only string) {
	info, ok := s.gate().Endpoint(id)
	// A computer renamed: its folder groups say its name (api.Workspace.ComputerName).
	if ok && s.isComputer(info) {
		s.m.PublishGuilds()
	}
	if !ok || info.Kind != gate.KindChannel || info.Host() || s.isComputer(info) || s.sat == nil {
		return
	}
	for _, l := range (satoriBackend{s}).appLogins(id, only) {
		s.sat.LoginEvent(id, "login-updated", l)
	}
}

// An omitted face keeps the old one. Agent metadata changes the roster, but
// is not part of a Satori login. Only a changed name or face warrants an event.
type loginChange struct {
	name         string
	avatar       []byte
	version      string
	removeAvatar bool
	setAgent     bool
	agent, runs  string
}

func (s *Server) changeLogin(app, login string, change loginChange) error {
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	old, found, err := s.st.Login(app, login)
	if err != nil || !found {
		return err
	}
	renamed := change.name != "" && change.name != old.Name
	metadata := change.setAgent && (old.Agent != change.agent || old.Runs != change.runs)
	if renamed {
		if _, err := s.st.RenameLogin(app, login, change.name); err != nil {
			return err
		}
	}
	if metadata {
		if _, err := s.st.SetLoginAgent(app, login, change.agent, change.runs); err != nil {
			return err
		}
	}
	face := false
	if change.removeAvatar || len(change.avatar) > 0 {
		key := s.loginAvatarKey(app, login)
		img, _, ok, err := s.st.Avatar(key)
		if err != nil {
			return err
		}
		if change.removeAvatar && ok {
			err = s.st.DeleteAvatar(key)
			face = true
		} else if !change.removeAvatar && !bytes.Equal(img, change.avatar) {
			err = s.st.PutAvatar(key, change.avatar, change.version)
			face = true
		}
		if err != nil {
			return err
		}
		if face {
			s.botFaces.Delete(botFaceKey{app, login})
		}
	}
	if renamed || face || metadata {
		s.terminalsChanged()
	}
	if renamed || face {
		s.tellLogins(app, login)
	}
	return nil
}

// A bot is its app to the people too (kumo #270, 2026-12-02: several bots read as one when each
// was its login "bot"): an app's login is the user "<app>/<login>" wherever a person or another
// app sees it (a message's author, @, a reaction, a card), its own app alone seeing its own id
// (Satori's self_id); an app's one login goes by the app's name and face.

// botUser is the Satori user id of login of app: its ID (loginID: "<self>/<app>/<login>" a
// bot's, "<node>/<login>" a node's person); the host's its login.
func (s *Server) botUser(app, login string) string {
	if login == "" || app == gate.HostID {
		return login
	}
	return s.loginID(app, login)
}

// shownNames are, by "<app>/<login>", the names apps' logins go by where it is not their own:
// the app's name for an app's one approved login. Not another Iridium's (docs/link.md): its
// logins are the agents it offers and its people who spoke, each by its own name from the first
// (by the app's name, "@claude" called nobody till the app had a second login; 2026-12-05).
func (s *Server) shownNames() map[string]string {
	out := map[string]string{}
	ls, err := s.st.Logins()
	if err != nil {
		return out
	}
	n := map[string]int{}
	for _, l := range ls {
		if !l.ApprovedAt.IsZero() {
			n[l.App]++
		}
	}
	for _, l := range ls {
		if l.ApprovedAt.IsZero() || n[l.App] != 1 {
			continue
		}
		if info, ok := s.gate().Endpoint(l.App); ok && info.Type != linkAppType {
			out[l.App+"/"+l.ID] = info.Name
		}
	}
	return out
}

// shownName is the name login of app goes by (shownNames), else name.
func (s *Server) shownName(app, login, name string) string {
	if n, ok := s.shownNames()[app+"/"+login]; ok {
		return n
	}
	return name
}

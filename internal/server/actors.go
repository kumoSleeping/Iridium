package server

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"

	"github.com/kumoSleeping/iridium/internal/access"
	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/gate"
	"github.com/kumoSleeping/iridium/internal/ident"
	"github.com/kumoSleeping/iridium/internal/store"
)

const cronActorPrefix = "cron:"

type botActiveWork struct {
	holder  gate.Identity
	channel string
}

type botRunTracker struct {
	mu       sync.Mutex
	inflight map[string]botActiveWork // appID -> active Satori call holder
	woken    map[string]string        // agent sessionID -> appID that woke its current turn
	channels map[string]string        // agent sessionID -> channelID where Bot woke it
}

func (s *Server) scriptAccessID(ch, name string) string {
	return ident.ScriptOf(s.self, ch+":"+url.PathEscape(name))
}

func cronTriggerHash(cronExpr, text string) string {
	sum := sha256.Sum256([]byte(cronExpr + "\x00" + text))
	return hex.EncodeToString(sum[:6])
}

func (s *Server) cronAccessID(ch, session, cronExpr, text string) string {
	return ident.ScriptOf(s.self, cronActorPrefix+ch+":"+session+":"+cronTriggerHash(cronExpr, text))
}

func (s *Server) actorExists(who string) bool {
	if s.st == nil {
		return false
	}
	node, rest, ok := ident.ScriptName(who)
	if !ok || node != s.self {
		return false
	}
	if tail, isCron := strings.CutPrefix(rest, cronActorPrefix); isCron {
		if s.ch == nil {
			return false
		}
		ch, rest2, ok1 := strings.Cut(tail, ":")
		sid, hash, ok2 := strings.Cut(rest2, ":")
		if !ok1 || !ok2 || ch == "" || sid == "" || hash == "" {
			return false
		}
		for _, m := range s.ch.Subscribers() {
			if m.Channel != ch || m.Session != sid {
				continue
			}
			for _, t := range m.On() {
				if t.Cron != "" && cronTriggerHash(t.Cron, t.Text) == hash {
					return true
				}
			}
		}
		return false
	}
	ch, esc, ok := strings.Cut(rest, ":")
	if !ok || ch == "" || esc == "" {
		return false
	}
	name, err := url.PathUnescape(esc)
	if err != nil {
		return false
	}
	_, exists, err := s.st.Script(ch, name)
	return err == nil && exists
}

func (s *Server) dropActorAccess(who string) {
	if s.st == nil || who == "" {
		return
	}
	if err := s.st.ChangeAccess(store.Host, who, "", nil); err == nil {
		s.accessUpdated(store.Host, who)
	}
}

// upgradeActorAccess is retained as a no-op so historical upgrade step tables remain intact.
func (s *Server) upgradeActorAccess() error { return nil }

func (s *Server) hostMasterLogin() string {
	if s.st == nil {
		return ""
	}
	if list, err := s.st.AccessList(store.Host); err == nil && list.Master != "" {
		if _, login, ok := ident.Login(list.Master); ok {
			return login
		}
	}
	return ""
}

func (s *Server) runHolderOf(id gate.Identity, channelID string) *api.RunHolder {
	chName := ""
	if channelID != "" {
		chName = cmp.Or(s.channelName(channelID), channelID)
	}
	if id.Host() {
		login := id.Login
		if login == "" || login == gate.HostID {
			login = s.hostMasterLogin()
		}
		if login != "" && login != gate.HostID {
			who := s.personID(login)
			p, _ := s.personProfile(who)
			return &api.RunHolder{Who: who, Name: cmp.Or(p.Name, id.Name, login), Avatar: p.Avatar, Channel: chName}
		}
		return &api.RunHolder{Who: api.HostID, Name: cmp.Or(s.ownName(), api.HostID), Channel: chName}
	}
	who := id.ID()
	if who == "" || id.Login == unknownOrigin {
		return nil
	}
	if ident.IsPerson(who) {
		p, _ := s.personProfile(who)
		return &api.RunHolder{Who: who, Name: cmp.Or(p.Name, id.Name, id.Login), Avatar: p.Avatar, Channel: chName}
	}
	return &api.RunHolder{Who: who, Name: cmp.Or(id.Name, id.Login, who), Channel: chName}
}

func (s *Server) personHolderOf(who, fallbackName string) *api.RunHolder {
	who = strings.TrimSpace(who)
	if who == "" || who == api.SystemID || who == "iridium" {
		if fallbackName != "" && fallbackName != "iridium" {
			return &api.RunHolder{Who: who, Name: fallbackName}
		}
		return nil
	}
	if who == gate.HostID || strings.HasPrefix(who, gate.HostID+"/") {
		return s.runHolderOf(gate.HostIdentity, "")
	}
	if app, login, ok := ident.Login(who); ok {
		return s.runHolderOf(s.identity(app, login, fallbackName), "")
	}
	p, _ := s.personProfile(who)
	return &api.RunHolder{Who: who, Name: cmp.Or(p.Name, fallbackName, who), Avatar: p.Avatar}
}

func (s *Server) isBotApp(appID string) bool {
	if appID == "" || appID == s.self || s.gate() == nil {
		return false
	}
	info, ok := s.gate().Endpoint(appID)
	return ok && s.appMayManageLogins(info)
}

func (s *Server) botOwnerIdentity(appID string) (gate.Identity, bool) {
	if appID == "" {
		return gate.Identity{}, false
	}
	info, ok := s.gate().Endpoint(appID)
	if !ok || !s.appMayManageLogins(info) || info.Owner == "" {
		return gate.Identity{}, false
	}
	e, ok := s.gate().Endpoint(info.Owner)
	if !ok || e.Kind != gate.KindPanel {
		return gate.Identity{}, false
	}
	return s.webWho(e.ID, e.Name), true
}

func (s *Server) botOwnerCaller(c caller) (caller, bool) {
	id, ok := s.botOwnerIdentity(c.App)
	if !ok {
		return caller{}, false
	}
	return caller{Identity: id}, true
}

func (s *Server) botOwnerAllowsChannel(c caller, id string, guild func() (int64, bool)) bool {
	owner, ok := s.botOwnerCaller(c)
	if !ok {
		return false
	}
	return s.nonGuestAtGuild(owner, id, guild) || s.enters(owner, id, guild)
}

// notifyBotsOfOwner re-evaluates streams and turns for every Bot owned by login ("" for all Bots).
func (s *Server) notifyBotsOfOwner(login string) {
	if s.gate() == nil {
		return
	}
	for _, e := range s.gate().Access().Endpoints {
		if !s.appMayManageLogins(e) {
			continue
		}
		if login != "" && e.Owner != login {
			continue
		}
		s.watching.again(e.ID)
		s.enforce(accessChange{machine: store.Host, who: ident.BotLogins(s.self, e.ID)})
	}
}

// resolveBotOrigin determines whose permissions a Satori Bot runs with when posting in channel ch:
// if replying directly to a human member's message (quoteSeq > 0), that person; otherwise the Bot's
// creator (Owner), if set.
func (s *Server) resolveBotOrigin(c caller, ch string, quoteSeq int64) (gate.Identity, bool) {
	if c.Host() || c.Web() || c.byAgent() || c.App == "" {
		return gate.Identity{}, false
	}
	info, ok := s.gate().Endpoint(c.App)
	if !ok || !s.appMayManageLogins(info) {
		return gate.Identity{}, false
	}
	if quoteSeq > 0 && s.ch != nil {
		if m, exists := s.ch.Get(ch, quoteSeq); exists {
			if app, login, isPerson := ident.Login(m.Author); isPerson {
				return s.identity(app, login, s.nameOfAuthor(m)), true
			}
		}
	}
	return s.botOwnerIdentity(c.App)
}

func (s *Server) beginBotCall(appID, ch string, holder gate.Identity) func() {
	t := &s.botRuns
	t.mu.Lock()
	if t.inflight == nil {
		t.inflight = map[string]botActiveWork{}
	}
	t.inflight[appID] = botActiveWork{holder: holder, channel: ch}
	t.mu.Unlock()
	s.terminalsChanged()
	return func() {
		t.mu.Lock()
		delete(t.inflight, appID)
		t.mu.Unlock()
		s.terminalsChanged()
	}
}

func (s *Server) noteBotWokenSession(appID, ch, sessionID string) {
	if appID == "" || sessionID == "" {
		return
	}
	t := &s.botRuns
	t.mu.Lock()
	if t.woken == nil {
		t.woken = map[string]string{}
		t.channels = map[string]string{}
	}
	t.woken[sessionID] = appID
	t.channels[sessionID] = ch
	t.mu.Unlock()
	s.terminalsChanged()
}

func (s *Server) clearTrackedSessionTurn(sessionID string) {
	if sessionID == "" {
		return
	}
	botChanged := false
	t := &s.botRuns
	t.mu.Lock()
	if _, ok := t.woken[sessionID]; ok {
		delete(t.woken, sessionID)
		delete(t.channels, sessionID)
		botChanged = true
	}
	t.mu.Unlock()

	scriptCh := ""
	r := &s.scripts
	r.mu.Lock()
	if k, ok := r.woken[sessionID]; ok {
		delete(r.woken, sessionID)
		scriptCh, _, _ = strings.Cut(k, "\x00")
	}
	r.mu.Unlock()

	if botChanged {
		s.terminalsChanged()
	}
	if scriptCh != "" {
		s.scriptsChanged(scriptCh)
	}
}

func (s *Server) sessionActiveHolder(sessionID, channelID string) *api.RunHolder {
	if s.ss == nil || sessionID == "" {
		return nil
	}
	st, err := s.ss.State(sessionID)
	if err != nil || (st.Status != api.StatusRunning && st.Status != api.StatusWaiting) {
		return nil
	}
	if h, has, allRev := s.effectiveTurnHolder(sessionID); has && !allRev {
		return s.runHolderOf(h, channelID)
	}
	if o, ok := s.originOf(sessionID); ok {
		return s.runHolderOf(o, channelID)
	}
	return nil
}

func (s *Server) botRunAsOf(appID string) *api.RunHolder {
	if appID == "" {
		return nil
	}
	t := &s.botRuns
	t.mu.Lock()
	in, hasIn := t.inflight[appID]
	var sessions [][2]string
	for sid, a := range t.woken {
		if a == appID {
			sessions = append(sessions, [2]string{sid, t.channels[sid]})
		}
	}
	t.mu.Unlock()

	if hasIn {
		if h := s.runHolderOf(in.holder, in.channel); h != nil {
			return h
		}
	}
	for _, pair := range sessions {
		if h := s.sessionActiveHolder(pair[0], pair[1]); h != nil {
			return h
		}
	}
	return nil
}

// scriptJobCaller resolves whose permissions script x runs with during job j (#1006):
// the live person who triggered j in the channel, else x's creator / last changer (for cron).
func (s *Server) scriptJobCaller(x store.Script, j scriptJob) caller {
	if j.caller != nil {
		return *j.caller
	}
	if j.member != "" {
		if sid := s.sessionOfMember(j.member); sid != "" {
			if h, has, allRev := s.effectiveTurnHolder(sid); has && !allRev {
				return caller{Identity: h, agent: true, script: x.Channel + "/" + x.Name}
			}
			if o, ok := s.originOf(sid); ok {
				return caller{Identity: o, agent: true, script: x.Channel + "/" + x.Name}
			}
		}
		if app, login, ok := ident.Login(j.member); ok {
			return caller{Identity: s.identity(app, login, j.name), agent: true, script: x.Channel + "/" + x.Name}
		}
		if node, app, _, ok := ident.BotLogin(j.member); ok && node == s.self {
			if id, hasOwner := s.botOwnerIdentity(app); hasOwner {
				return caller{Identity: id, agent: true, script: x.Channel + "/" + x.Name}
			}
		}
	}
	if j.lk.Origin != "" && j.lk.Origin != api.SystemID {
		if j.lk.Origin == gate.HostID {
			return caller{Identity: gate.HostIdentity, agent: true, script: x.Channel + "/" + x.Name}
		}
		if app, login, ok := ident.Login(j.lk.Origin); ok {
			return caller{Identity: s.identity(app, login, ""), agent: true, script: x.Channel + "/" + x.Name}
		}
	}
	c := s.scriptCaller(x)
	c.agent = true
	c.script = x.Channel + "/" + x.Name
	return c
}

// mayRunHostScript guards host /bin/sh script execution so a pure chat visitor without host shell
// access cannot escalate privileges by triggering a channel script (#1007).
func (s *Server) mayRunHostScript(c caller) bool {
	return s.may(c, store.Host, access.NeedBash) == nil
}

func (s *Server) activeScriptCaller(x store.Script) caller {
	k := scriptKey(x.Channel, x.Name)
	r := &s.scripts
	r.mu.Lock()
	c, ok := r.running[k]
	r.mu.Unlock()
	if ok {
		return c
	}
	fb := s.scriptCaller(x)
	fb.agent = true
	fb.script = x.Channel + "/" + x.Name
	return fb
}

func (s *Server) scriptRunAsOf(x store.Script) *api.RunHolder {
	k := scriptKey(x.Channel, x.Name)
	r := &s.scripts
	r.mu.Lock()
	c, runningNow := r.running[k]
	var wokenSessions []string
	for sid, sk := range r.woken {
		if sk == k {
			wokenSessions = append(wokenSessions, sid)
		}
	}
	r.mu.Unlock()

	if runningNow {
		if h := s.runHolderOf(c.Identity, x.Channel); h != nil {
			return h
		}
	}
	for _, sid := range wokenSessions {
		if h := s.sessionActiveHolder(sid, x.Channel); h != nil {
			return h
		}
	}
	return nil
}

// cronActorOrigin resolves the triggering Origin for a due cron trigger directly to the person who
// set it (t.By), so the woken Agent turn inherits and displays that person's live permissions (#1006).
func (s *Server) cronActorOrigin(ch, session string, t api.Trigger) *gate.Identity {
	if t.Cron == "" {
		return nil
	}
	if t.By != "" {
		if app, login, ok := ident.Login(t.By); ok {
			id := s.identity(app, login, s.Tag(t.By))
			id.Limited = t.Limited
			return &id
		}
	}
	id := gate.HostIdentity
	return &id
}

// actorsGet serves GET /v1/internal/actors[?node=<ref>]: read-only listing of approved bots,
// channel scripts, and cron triggers with their creator (Owner) and live execution holder (RunAs).
func (s *Server) actorsGet(w http.ResponseWriter, r *http.Request) {
	if node := r.URL.Query().Get("node"); node != "" {
		app, err := s.nodeRef(node)
		if err != nil {
			placeError(w, err)
			return
		}
		if app != "" {
			q := r.URL.Query()
			q.Del("node")
			r = r.Clone(r.Context())
			r.URL.RawQuery = q.Encode()
			s.nodeSend(w, r, app, "/v1/internal/actors", nil, nil)
			return
		}
	}
	c := callerOf(r)
	out := api.ActorList{
		Node:    s.self,
		Name:    s.ownName(),
		Bots:    []api.ActorInfo{},
		Scripts: []api.ActorInfo{},
		Crons:   []api.ActorInfo{},
	}
	if apps, err := s.allApps(); err == nil {
		for _, l := range apps.Logins {
			if l.App == s.self || l.ApprovedAt <= 0 {
				continue
			}
			info, ok := s.gate().Endpoint(l.App)
			if !ok || !s.appMayManageLogins(info) {
				continue
			}
			who := ident.BotOf(s.self, l.App, l.ID)
			a := s.can(s.identity(l.App, l.ID, l.Name), store.Host)
			var owner *api.RunHolder
			if info.Owner != "" {
				owner = s.personHolderOf(s.personID(info.Owner), "")
			}
			out.Bots = append(out.Bots, api.ActorInfo{
				Who:     who,
				Name:    cmp.Or(l.Name, l.ID),
				App:     info.Name,
				Enabled: true,
				Admin:   a.Admin,
				All:     a.All,
				Guilds:  a.Guilds,
				Owner:   owner,
				RunAs:   s.botRunAsOf(l.App),
			})
		}
	}
	if xs, err := s.st.Scripts(""); err == nil {
		for _, x := range xs {
			if !s.seesID(c, x.Channel) {
				continue
			}
			who := s.scriptAccessID(x.Channel, x.Name)
			by := byOf(cmp.Or(x.Changed, x.Made))
			ownerWho := cmp.Or(by.Who, by.Member)
			out.Scripts = append(out.Scripts, api.ActorInfo{
				Who:     who,
				Name:    x.Name,
				Channel: cmp.Or(s.channelName(x.Channel), x.Channel),
				Enabled: x.Enabled,
				Owner:   s.personHolderOf(ownerWho, by.Name),
				RunAs:   s.scriptRunAsOf(x),
			})
		}
	}
	if s.ch != nil {
		seen := map[string]bool{}
		for _, m := range s.ch.Subscribers() {
			if !s.seesID(c, m.Channel) {
				continue
			}
			chName := cmp.Or(s.channelName(m.Channel), m.Channel)
			shown := s.ch.ShownIn(m.Channel, m.Session)
			for _, t := range m.On() {
				if t.Cron == "" {
					continue
				}
				who := s.cronAccessID(m.Channel, m.Session, t.Cron, t.Text)
				if seen[who] {
					continue
				}
				seen[who] = true
				out.Crons = append(out.Crons, api.ActorInfo{
					Who:     who,
					Name:    "@" + shown,
					Channel: chName,
					Cron:    t.Cron,
					Enabled: true,
					Owner:   s.personHolderOf(t.By, ""),
					RunAs:   s.sessionActiveHolder(m.Session, m.Channel),
				})
			}
		}
	}
	sortActors := func(xs []api.ActorInfo) {
		slices.SortFunc(xs, func(a, b api.ActorInfo) int { return strings.Compare(a.Name, b.Name) })
	}
	sortActors(out.Bots)
	sortActors(out.Scripts)
	sortActors(out.Crons)
	reply(w, http.StatusOK, out)
}

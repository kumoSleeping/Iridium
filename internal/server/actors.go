package server

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/gate"
	"github.com/kumoSleeping/iridium/internal/ident"
	"github.com/kumoSleeping/iridium/internal/store"
)

const cronActorPrefix = "cron:"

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

func (s *Server) actorIdentity(who, name string) gate.Identity {
	_, rest, _ := ident.Split(who)
	return gate.Identity{Self: s.self, App: s.self, Node: true, Login: rest, Name: name}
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

// seedActorAccess initializes who's host access row from creator's effective host access (#200).
func (s *Server) seedActorAccess(who string, creator caller) {
	if s.st == nil || who == "" {
		return
	}
	a := s.can(creator.Identity, store.Host)
	if creator.Host() || a.Admin || a.Bash {
		a = store.Access{Admin: true, Bash: true, All: true, Harness: a.Harness}
	}
	a.ShareLink = false // a script offers nothing over a Link
	if err := s.st.ChangeAccess(store.Host, who, "", &a); err != nil {
		s.logf("server: seed actor access %s: %v", who, err)
		return
	}
	s.accessUpdated(store.Host, who)
}

func (s *Server) dropActorAccess(who string) {
	if s.st == nil || who == "" {
		return
	}
	if err := s.st.ChangeAccess(store.Host, who, "", nil); err != nil {
		s.logf("server: drop actor access %s: %v", who, err)
		return
	}
	s.accessUpdated(store.Host, who)
}

func (s *Server) renameScriptAccess(ch, oldName, newName string) {
	if s.st == nil || oldName == newName {
		return
	}
	oldWho, newWho := s.scriptAccessID(ch, oldName), s.scriptAccessID(ch, newName)
	list, err := s.st.AccessList(store.Host)
	if err != nil {
		return
	}
	if a, ok := list.Users[oldWho]; ok {
		if err := s.st.ChangeAccess(store.Host, newWho, "", &a); err == nil {
			_ = s.st.ChangeAccess(store.Host, oldWho, "", nil)
			s.accessUpdated(store.Host, newWho)
			s.accessUpdated(store.Host, oldWho)
		}
	}
}

func (s *Server) syncCronAccess(c caller, ch, session string, on, old []api.Trigger) {
	if s.st == nil || ch == "" || session == "" {
		return
	}
	oldSet := map[string]bool{}
	for _, t := range old {
		if t.Cron != "" {
			oldSet[s.cronAccessID(ch, session, t.Cron, t.Text)] = true
		}
	}
	newSet := map[string]bool{}
	for _, t := range on {
		if t.Cron == "" {
			continue
		}
		who := s.cronAccessID(ch, session, t.Cron, t.Text)
		newSet[who] = true
		if !oldSet[who] {
			s.seedActorAccess(who, c)
		}
	}
	for who := range oldSet {
		if !newSet[who] {
			s.dropActorAccess(who)
		}
	}
}

// scriptActorCaller resolves the caller for script x to its own unified host access identity (#200).
// Never fall back to x.Changed when the row is absent: deleting the row revokes host access instead
// of restoring the creator's privileges.
func (s *Server) scriptActorCaller(x store.Script) (caller, bool) {
	who := s.scriptAccessID(x.Channel, x.Name)
	seeded := false
	if s.st != nil {
		if list, err := s.st.AccessList(store.Host); err == nil {
			_, seeded = list.Users[who]
		}
	}
	return caller{Identity: s.actorIdentity(who, x.Name), agent: true, script: x.Channel + "/" + x.Name}, seeded
}

// cronActorOrigin resolves the triggering Origin for a due cron trigger to its own unified host
// access identity (#200). Never fall back to t.By when the row is absent: deleting the row revokes
// host access instead of restoring the creator's privileges.
func (s *Server) cronActorOrigin(ch, session string, t api.Trigger) *gate.Identity {
	if t.Cron == "" {
		return nil
	}
	id := s.actorIdentity(s.cronAccessID(ch, session, t.Cron, t.Text), "定时 "+t.Cron)
	return &id
}

// upgradeActorAccess seeds unified host access rows for existing scripts and cron triggers so
// upgrading preserves their previous effective access (#80, #200, #216).
func (s *Server) upgradeActorAccess() error {
	if s.st == nil {
		return nil
	}
	list, err := s.st.AccessList(store.Host)
	if err != nil {
		return err
	}
	scripts, err := s.st.Scripts("")
	if err != nil {
		return err
	}
	seeded := 0
	for _, x := range scripts {
		who := s.scriptAccessID(x.Channel, x.Name)
		if _, ok := list.Users[who]; ok {
			continue
		}
		s.seedActorAccess(who, s.scriptCaller(x))
		list.Users[who] = store.Access{}
		seeded++
	}
	if s.ch != nil {
		for _, m := range s.ch.Subscribers() {
			for _, t := range m.On() {
				if t.Cron == "" {
					continue
				}
				who := s.cronAccessID(m.Channel, m.Session, t.Cron, t.Text)
				if _, ok := list.Users[who]; ok {
					continue
				}
				from := caller{Identity: gate.HostIdentity}
				if app, login, ok := ident.Login(t.By); ok {
					id := s.identity(app, login, s.Tag(t.By))
					id.Limited = t.Limited
					from = caller{Identity: id}
				}
				s.seedActorAccess(who, from)
				list.Users[who] = store.Access{}
				seeded++
			}
		}
	}
	if seeded > 0 {
		s.logf("server: upgrade: seeded host access for %d scripts and crons", seeded)
	}
	return nil
}

// actorsGet serves GET /v1/internal/actors[?node=<ref>]: read-only listing of approved bots,
// channel scripts, and cron triggers (kumo #202, #216 — strictly read-only, no cross-node edits).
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
	list, err := s.st.AccessList(store.Host)
	if err != nil {
		s.fault(w, r, err)
		return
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
			a := list.Users[who]
			out.Bots = append(out.Bots, api.ActorInfo{
				Who:     who,
				Name:    cmp.Or(l.Name, l.ID),
				App:     info.Name,
				Enabled: true,
				Admin:   a.Admin,
				All:     a.All,
				Guilds:  a.Guilds,
			})
		}
	}
	if xs, err := s.st.Scripts(""); err == nil {
		for _, x := range xs {
			if !s.seesID(c, x.Channel) {
				continue
			}
			who := s.scriptAccessID(x.Channel, x.Name)
			a := list.Users[who]
			out.Scripts = append(out.Scripts, api.ActorInfo{
				Who:     who,
				Name:    x.Name,
				Channel: cmp.Or(s.channelName(x.Channel), x.Channel),
				Enabled: x.Enabled,
				Admin:   a.Admin,
				All:     a.All,
				Guilds:  a.Guilds,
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
				a := list.Users[who]
				out.Crons = append(out.Crons, api.ActorInfo{
					Who:     who,
					Name:    "@" + shown,
					Channel: chName,
					Cron:    t.Cron,
					Enabled: true,
					Admin:   a.Admin,
					All:     a.All,
					Guilds:  a.Guilds,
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

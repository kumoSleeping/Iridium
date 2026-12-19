package server

import (
	"cmp"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/kumoSleeping/iridium/internal/access"
	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/gate"
	"github.com/kumoSleeping/iridium/internal/ident"
	serverlink "github.com/kumoSleeping/iridium/internal/link"
	"github.com/kumoSleeping/iridium/internal/session"
	"github.com/kumoSleeping/iridium/internal/store"
)

func accessMember(who string, a store.Access) api.MachineMember {
	h := a.Harness
	if h == nil {
		h = []string{}
	}
	return api.MachineMember{Who: who, Admin: a.Admin, Bash: a.Bash, All: a.All, Guilds: a.Guilds, Harness: h, ShareLink: a.ShareLink}
}

// rosterRole returns whether caller c owns machine (host, credentials, and outgoing links: the
// host Master or local host entry; a computer: its Master) and c's own access grant governing
// machine.
func (s *Server) rosterRole(c caller, machine string, list store.MachineAccess) (own bool, grant store.Access) {
	who := c.ID()
	if strings.HasPrefix(machine, "link:") {
		return s.isMasterCaller(c), s.can(c.Identity, store.Host)
	}
	host := machine == store.Host || strings.HasPrefix(machine, "secret:")
	return c.Host() && host || list.Master != "" && who == list.Master, s.can(c.Identity, machine)
}

// useRoster: machine is a Computer or a credential, whose rows are use (bash) and, with admin,
// managing its roster.
func useRoster(machine string) bool {
	return machine != store.Host && !strings.HasPrefix(machine, "link:")
}

// canManageAccess reports whether caller c may edit or revoke user's grant on machine.
// Shared by machineAccess and memberAccessOf so roster enforcement and UI affordance stay aligned.
func (s *Server) canManageAccess(c caller, machine, user string, list store.MachineAccess) bool {
	if !s.inPerson(c) || (!c.Host() && !c.Web()) || user == list.Master {
		return false
	}
	own, grant := s.rosterRole(c, machine, list)
	if machine == store.Host && user == c.ID() && !c.Host() {
		return false
	}
	return own || grant.Admin
}

// The roster is always edited on the node giving access. Links have no
// Master; the provider manages each outgoing Link's access roster directly.
type roster struct {
	store.MachineAccess
	machine, node string
	link          *serverlink.Link
}

func (s *Server) machineAccess(w http.ResponseWriter, r *http.Request) {
	c, m := callerOf(r), r.PathValue("m")
	writing := r.Method != http.MethodGet
	setMaster := strings.HasSuffix(r.Pattern, "/master")
	if writing && c.byAgent() {
		s.forbid(w, r, errApprove)
		return
	}
	// Keep authorization and the write together. Never hold the lock across a network hop.
	if writing {
		s.accessMu.Lock()
		defer s.accessMu.Unlock()
	}
	target := roster{machine: m, node: s.self}
	switch {
	case strings.HasPrefix(m, "link:"):
		if !s.panel(c) {
			s.forbid(w, r, access.ErrManage)
			return
		}
		if setMaster {
			fail(w, 400, "a Link has no Master")
			return
		}
		l, ok := s.links.Outgoing(strings.TrimPrefix(m, "link:"))
		if !ok || l.App == "" {
			refuse(w, 422, "no_such_link", "no paired Link")
			return
		}
		target.node, target.link = l.App, &l
	case (writing || m != store.Host) && !c.Host() && !c.Web():
		s.forbid(w, r, access.ErrManage)
		return
	case strings.HasPrefix(m, "secret:"):
		if _, err := s.st.Secret(strings.TrimPrefix(m, "secret:")); err != nil {
			s.gateDone(w, r, err)
			return
		}
	case m != store.Host:
		if info, ok := s.gate().Endpoint(m); !ok || !s.isComputer(info) {
			refuse(w, 422, "no_such_computer", "no such computer")
			return
		}
	}
	list, err := s.st.AccessList(target.machine)
	if err != nil {
		s.error(w, r, err)
		return
	}
	target.MachineAccess = list
	if setMaster {
		s.setMaster(w, r, c, target)
		return
	}
	who := c.ID()
	_, member := target.Users[who]
	own, grant := s.rosterRole(c, target.machine, target.MachineAccess)
	if !writing {
		if !own && !grant.Admin && !member {
			s.forbid(w, r, access.ErrManage)
			return
		}
		out := api.MachineAccess{Users: []api.MachineMember{}}
		if own || grant.Admin {
			out.Master = target.Master
		}
		for id, a := range target.Users {
			if own || grant.Admin || id == who {
				out.Users = append(out.Users, accessMember(id, a))
			}
		}
		slices.SortFunc(out.Users, func(a, b api.MachineMember) int { return strings.Compare(a.Who, b.Who) })
		reply(w, 200, out)
		return
	}
	user := r.PathValue("who")
	if !s.canManageAccess(c, target.machine, user, target.MachineAccess) {
		label := s.machineLabel(m)
		d := &access.Denied{What: "changing " + user + "'s role on " + label, Need: access.NeedAdmin}
		switch {
		case user == target.Master:
			d.Need, d.Rule = access.NeedRule, "the Master's role on "+label+" cannot be changed here"
		case m == store.Host && user == who:
			d.Need, d.Rule = access.NeedRule, "ask another Member or the Master of "+s.ownName()+" to change your role"
		}
		s.forbid(w, r, d)
		return
	}
	if !s.rosterLogin(target, user, true) && !(r.Method == http.MethodDelete && hasKey(target.Users, user)) {
		refuse(w, 422, "no_such_login", "not a valid login for "+s.machineLabel(m))
		return
	}
	var next *store.Access
	var memberWrite bool
	if r.Method == http.MethodPut {
		// Harness and ShareLink not said: the row's own (a tier, an invite); said, the whole row
		// (keeping existing group scope if neither all nor guilds was sent in a partial write).
		var body struct {
			store.Access
			All       *bool    `json:"all"`
			Guilds    *[]int64 `json:"guilds"`
			ShareLink *bool    `json:"shareLink"`
		}
		if !readJSON(w, r, &body) {
			return
		}
		a := body.Access
		if body.All != nil {
			a.All = *body.All
		}
		if body.Guilds != nil {
			a.Guilds = *body.Guilds
		}
		had, exists := target.Users[user]
		memberWrite = body.ShareLink != nil || a.Harness != nil
		if memberWrite {
			if body.All == nil && body.Guilds == nil {
				if exists {
					a.All, a.Guilds = had.All, had.Guilds
				} else if a.Admin {
					a.All = true
				}
			}
			if a.Harness == nil {
				a.Harness = had.Harness
				if !exists {
					a.Harness = []string{api.AllHarness}
				}
			}
			a.ShareLink = had.ShareLink
			if body.ShareLink != nil {
				a.ShareLink = *body.ShareLink
			}
			if err := s.checkHarness(&a, target.link); err != nil {
				s.error(w, r, err)
				return
			}
			if target.link != nil {
				if err := s.mayOffer(c, harnessToAgents(a.Harness), offerKinds(target.link.Offered)); err != nil {
					s.forbid(w, r, err)
					return
				}
			}
		}
		switch {
		case useRoster(m) && user == target.node+"/*" && a.Admin:
			s.forbid(w, r, &access.Denied{What: "giving Manage to everyone on " + s.machineLabel(m), Rule: "a wildcard row on a computer or credential gives Use alone"})
			return
		case useRoster(m):
			// A row uses it; admin manages its roster too.
			a = store.Access{Admin: a.Admin, Bash: true, Harness: []string{}}
		case user == target.node+"/*" && (a.Admin || (!memberWrite && a.Bash)):
			s.forbid(w, r, &access.Denied{What: "giving Member to all of an Iridium on " + s.machineLabel(m), Rule: "a wildcard row on a Link gives Restricted access alone"})
			return
		default:
			if err := s.checkGrant(&a, grant, own, target.link, memberWrite); err != nil {
				s.error(w, r, err)
				return
			}
		}
		next = &a
	}
	if err := s.st.ChangeAccess(target.machine, user, target.Master, next); err != nil {
		s.gateDone(w, r, err)
		return
	}
	var syncErr error
	if target.link != nil && (next == nil || memberWrite) {
		syncErr = s.syncLinkScopeFromMembers(target.link.ID, next != nil)
	}
	s.accessUpdated(target.machine, user)
	if syncErr != nil {
		s.error(w, r, syncErr)
		return
	}
	if next == nil {
		reply(w, 200, map[string]bool{"ok": true})
		return
	}
	reply(w, 200, accessMember(user, *next))
}

// checkGrant validates and normalizes a grant: on a member write (Harness or ShareLink given),
// host Bash follows having any Harness (or 管理成员), Link Bash follows 管理成员, and 管理成员
// keeps its own group selection (kumo #766, #810, #930, #935).
func (s *Server) checkGrant(a *store.Access, by store.Access, master bool, l *serverlink.Link, memberWrite bool) error {
	if memberWrite {
		if l == nil {
			a.Bash = a.Admin || len(a.Harness) > 0
		} else {
			a.Bash = a.Admin
		}
	} else if a.Admin {
		a.Bash = true
		if len(a.Guilds) == 0 {
			a.All = true
		}
	}
	master = master || by.Admin
	if !master {
		switch {
		case a.Admin || a.Bash:
			where := s.ownName()
			if l != nil {
				where = "Link " + cmp.Or(s.nodeName(l.App), l.Name, l.ID) + " on " + where
			}
			return &access.Denied{What: "granting Member on " + where, Need: access.NeedAdmin}
		case a.All && !by.All:
			return &access.Denied{What: "granting all groups on " + s.ownName(), Need: access.NeedUser}
		}
	}
	if a.All {
		a.Guilds = nil
		return nil
	}
	gs, err := serverlink.CheckGroups(a.Guilds)
	if err != nil {
		return fmt.Errorf("%w: %v", session.ErrBadRequest, err)
	}
	for _, g := range gs {
		if !master && !by.Allows(g) || (l != nil && !memberWrite && !l.Shares(g)) {
			return &access.Denied{What: "giving a folder group", Rule: "a group given is one the giver has and, on a Link, one it shares"}
		}
	}
	if err := s.checkGroups(gs); err != nil {
		return fmt.Errorf("%w: %v", session.ErrBadRequest, err)
	}
	a.Guilds = gs
	return nil
}

// checkHarness: a's Harness is known kinds, or "*" alone; on a Link, ShareLink is always cleared
// (one of another Iridium offers nothing of this one's), and the Link's wire scope auto-syncs as
// the union of its member rows (kumo #1022).
func (s *Server) checkHarness(a *store.Access, l *serverlink.Link) error {
	if slices.Contains(a.Harness, api.AllHarness) {
		a.Harness = []string{api.AllHarness}
	}
	seen := map[string]bool{}
	kinds := []string{}
	for _, k := range a.Harness {
		switch {
		case seen[k]:
			continue
		case k != api.AllHarness && !api.Agent(k).Known():
			return fmt.Errorf("%w: no such Harness %q (GET internal/agents)", session.ErrBadRequest, k)
		}
		seen[k] = true
		kinds = append(kinds, k)
	}
	a.Harness = kinds
	if l != nil {
		a.ShareLink = false
	}
	return nil
}

// syncLinkScopeFromMembers updates an outgoing Link's wire Offered/All/Groups from the union of
// its member rows so per-person configuration never requires a separate ceiling card (kumo #1022).
// When allowExpand is false (DELETE), the scope may only shrink, never widen from stale rows.
func (s *Server) syncLinkScopeFromMembers(linkID string, allowExpand bool) error {
	if s.links == nil || s.st == nil {
		return nil
	}
	l, ok := s.links.Outgoing(linkID)
	if !ok {
		return nil
	}
	m, err := s.st.AccessList("link:" + linkID)
	if err != nil {
		return err
	}
	wantKind := map[api.Agent]bool{}
	unionAll := false
	seenGroup := map[int64]bool{}
	var unionGroups []int64
	for _, row := range m.Users {
		if slices.Contains(row.Harness, api.AllHarness) {
			for _, k := range api.Agents {
				wantKind[k] = true
			}
		} else {
			for _, k := range row.Harness {
				if api.Agent(k).Known() {
					wantKind[api.Agent(k)] = true
				}
			}
		}
		if row.All {
			unionAll = true
		} else {
			for _, g := range row.Guilds {
				if !seenGroup[g] {
					seenGroup[g] = true
					unionGroups = append(unionGroups, g)
				}
			}
		}
	}
	if !allowExpand && !l.All {
		if unionAll {
			unionAll = false
			unionGroups = slices.Clone(l.Groups)
		} else {
			unionGroups = slices.DeleteFunc(unionGroups, func(g int64) bool { return !l.Shares(g) })
		}
	}
	if unionAll {
		unionGroups = []int64{}
	} else {
		slices.Sort(unionGroups)
		if unionGroups == nil {
			unionGroups = []int64{}
		}
	}
	var unionOffers []api.ServerLinkOffer
	keptKind := map[api.Agent]bool{}
	for _, o := range l.Offered {
		if wantKind[o.Agent] {
			unionOffers = append(unionOffers, api.ServerLinkOffer{Login: o.Login, Agent: o.Agent, Cwd: o.Cwd})
			keptKind[o.Agent] = true
		}
	}
	if allowExpand {
		for _, k := range api.Agents {
			if wantKind[k] && !keptKind[k] {
				unionOffers = append(unionOffers, api.ServerLinkOffer{Login: string(k), Agent: k})
			}
		}
	}
	if unionOffers == nil {
		unionOffers = []api.ServerLinkOffer{}
	}
	if sameOffers(l.Offered, unionOffers) && l.All == unionAll && slices.Equal(l.Groups, unionGroups) {
		return nil
	}
	return s.links.SetScope(linkID, api.ServerLinkPatch{
		Offered: &unionOffers,
		All:     &unionAll,
		Groups:  &unionGroups,
	})
}

func sameOffers(a []serverlink.Offer, b []api.ServerLinkOffer) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Login != b[i].Login || a[i].Agent != b[i].Agent || a[i].Cwd != b[i].Cwd {
			return false
		}
	}
	return true
}

func hasKey(m map[string]store.Access, k string) bool {
	_, ok := m[k]
	return ok
}

func (s *Server) rosterLogin(t roster, who string, wildcard bool) bool {
	if wildcard && t.machine != store.Host && who == t.node+"/*" {
		return true
	}
	if t.machine == store.Host && wildcard {
		if ident.KindOf(who) == ident.Script {
			return s.actorExists(who)
		}
		if node, app, login, ok := ident.BotLogin(who); ok && node == t.node {
			info, exists := s.gate().Endpoint(app)
			if !exists || !s.appMayManageLogins(info) {
				return false
			}
			l, exists, err := s.st.Login(app, login)
			return err == nil && exists && !l.ApprovedAt.IsZero()
		}
	}
	node, id, ok := ident.Login(who)
	if !ok {
		return false
	}
	validRemote := func() bool {
		return serverlink.ValidLogin(id) && !api.Agent(id).Known() && !strings.HasPrefix(id, ident.AgentPrefix)
	}
	if t.link != nil {
		if node == t.node || (wildcard && ident.ValidNode(node) && node != s.self) {
			return validRemote()
		}
		return false
	}
	if node == t.node {
		e, ok := s.gate().Endpoint(id)
		return ok && e.Kind == gate.KindPanel
	}
	// Personal computers accept explicit remote <node>/<login> entries without account binding (#295, #300).
	if wildcard && t.machine != store.Host && !strings.HasPrefix(t.machine, "secret:") && ident.ValidNode(node) && node != s.self {
		return validRemote()
	}
	return false
}

func (s *Server) setMaster(w http.ResponseWriter, r *http.Request, c caller, t roster) {
	var req api.SetMaster
	if !readJSON(w, r, &req) {
		return
	}
	if t.machine != store.Host {
		s.transferMaster(w, r, c, t, req.Who)
		return
	}
	// Only ir master on the local socket, never a browser on the same machine.
	if !c.machine() {
		s.forbid(w, r, &access.Denied{What: "setting the Master", Need: access.NeedHost, Rule: "run ir master in the local terminal"})
		return
	}
	who := req.Who
	if t.machine == store.Host && !strings.Contains(who, "/") {
		if e, ok := s.gate().Find(who); ok && e.Kind == gate.KindPanel {
			who = s.personID(e.ID)
		}
	}
	if who != "" && !s.rosterLogin(t, who, false) {
		refuse(w, 422, "no_such_login", "name one login on the target node")
		return
	}
	if who == "" {
		fail(w, 400, "name a host login")
		return
	}
	if err := s.st.SetHostMaster(who); err != nil {
		s.error(w, r, err)
		return
	}
	if t.Master != "" {
		s.watching.again(strings.TrimPrefix(t.Master, s.self+"/"))
	}
	s.accessUpdated(t.machine, t.Master)
	reply(w, 200, map[string]bool{"ok": true})
}

// transferMaster gives computer or credential t to another login of this node: only its Master
// in person; its roster is cleared (a computer's by the store's Apply, a credential's with it).
func (s *Server) transferMaster(w http.ResponseWriter, r *http.Request, c caller, t roster, who string) {
	if t.Master == "" || c.ID() != t.Master || !webPerson(c) {
		s.forbid(w, r, &access.Denied{What: "giving it to another login", Need: access.NeedOwner})
		return
	}
	if !strings.Contains(who, "/") {
		if e, ok := s.gate().Find(who); ok && e.Kind == gate.KindPanel {
			who = s.personID(e.ID)
		}
	}
	if !s.rosterLogin(t, who, false) {
		refuse(w, 422, "no_such_login", "name one login of this node")
		return
	}
	var err error
	if name, secret := strings.CutPrefix(t.machine, "secret:"); secret {
		err = s.st.TransferSecret(name, t.Master, who)
	} else {
		_, err = s.gate().SetManualOwner(t.machine, strings.TrimPrefix(t.Master, s.self+"/"), strings.TrimPrefix(who, s.self+"/"))
	}
	if err != nil {
		s.gateDone(w, r, err)
		return
	}
	s.logf("server: %s gave %s to %s", c.Name, t.machine, who)
	s.accessUpdated(t.machine, "")
	reply(w, 200, map[string]bool{"ok": true})
}

func (s *Server) accessUpdated(machine, who string) {
	switch {
	case strings.HasPrefix(machine, "secret:"):
		// What it lets each one use is asked as each uses it; the needs waiting on it change.
		if s.asks != nil {
			s.asks.poke()
		}
		return
	case machine == store.Host:
		if node, app, _, ok := ident.BotLogin(who); ok && node == s.self {
			s.watching.again(app)
		} else {
			s.watching.again(strings.TrimPrefix(who, s.self+"/"))
		}
		s.publishList()
	case strings.HasPrefix(machine, "link:"):
		id := strings.TrimPrefix(machine, "link:")
		s.publishLinkAccess(id)
		l, ok := s.links.Get(id)
		if !ok || l.App == "" {
			s.refreshAllTurnHolders()
			return
		}
		machine = "link:" + l.App
	}
	s.enforce(accessChange{machine: machine, who: who})
	if s.asks != nil {
		s.asks.poke()
	}
	s.terminalsChanged()
}

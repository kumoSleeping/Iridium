package server

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/kumoSleeping/iridium/internal/access"
	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/fault"
	"github.com/kumoSleeping/iridium/internal/gate"
	"github.com/kumoSleeping/iridium/internal/ident"
	serverlink "github.com/kumoSleeping/iridium/internal/link"
	"github.com/kumoSleeping/iridium/internal/satori"
	"github.com/kumoSleeping/iridium/internal/sessions"
	"github.com/kumoSleeping/iridium/internal/store"
)

func (s *Server) linkRights(c caller) store.Access {
	l, _, ok := s.turnLink(c)
	if !ok || !l.On {
		return store.Access{}
	}
	id, valid := s.turnIdentity(c)
	if !valid {
		return store.Access{}
	}
	return s.linkGrant(l, id, !c.Limited)
}

func (s *Server) linkGrant(l serverlink.Link, id gate.Identity, wildcard bool) store.Access {
	if !l.On || !id.Node || !ident.IsPerson(id.ID()) {
		return store.Access{}
	}
	if strings.HasPrefix(id.Login, ident.BotLinkPrefix) {
		f, ok := s.linkForOf(s.botUser(id.App, id.Login))
		if !ok || f.ID == "" {
			return store.Access{}
		}
		ownerNode, ownerLogin, ok := ident.Login(f.ID)
		if !ok {
			return store.Access{}
		}
		g := s.linkGrantNode(l, gate.Identity{Self: s.self, Node: true, App: ownerNode, Login: ownerLogin}, wildcard)
		g.Admin, g.Bash, g.ShareLink = false, false, false
		return g
	}
	return s.linkGrantNode(l, id, wildcard)
}

func (s *Server) linkGrantNode(l serverlink.Link, id gate.Identity, wildcard bool) store.Access {
	if id.App == l.App {
		return s.boundLink(l, id.ID(), s.linkRow(l, id.ID(), wildcard))
	}
	// Forwarded 3-node caller: exact <originNode>/<login> row on this Link only (no wildcard, no binding).
	if ident.ValidNode(id.App) && id.App != s.self {
		return s.linkRow(l, id.ID(), false)
	}
	return store.Access{}
}

// receivedExact reports whether peer app's cached active Link roster explicitly lists who.
func (s *Server) receivedExact(who, app string) bool {
	if who == "" || app == "" {
		return false
	}
	v, ok := s.receivedAccess.Load(app)
	if !ok {
		return false
	}
	a := v.(api.LinkAccess)
	if !a.On {
		return false
	}
	return slices.ContainsFunc(a.Users, func(u api.MachineMember) bool { return u.Who == who })
}

// The receiving node may hide entries but the provider still checks each request.
func (s *Server) receivedGrant(c caller, app string) (store.Access, bool) {
	v, ok := s.receivedAccess.Load(app)
	if !ok {
		return store.Access{}, false
	}
	a := v.(api.LinkAccess)
	if !a.On {
		return store.Access{}, true
	}
	var wildcard store.Access
	for _, u := range a.Users {
		all := u.All || (a.All && u.Harness == nil && (u.Admin || u.Bash) && len(u.Guilds) == 0)
		harness := u.Harness
		// Keep older providers that predate MachineMember.Harness (e.g. b.ebb858b on
		// codex-a/b/c) working in the receiver's view; providers themselves read DB rows directly.
		if harness == nil && all {
			harness = []string{api.AllHarness}
		}
		g := store.Access{Admin: u.Admin, Bash: u.Bash, All: all, Guilds: u.Guilds, Harness: harness}
		if u.Who == c.ID() {
			return g, true
		}
		if u.Who == ident.People(s.self) && (c.Web() || c.Host()) && s.hasAll(c) {
			wildcard = g
		}
	}
	return wildcard, true
}

func (s *Server) receivedLinkOS(app string) string {
	v, ok := s.receivedAccess.Load(app)
	if !ok {
		return ""
	}
	return v.(api.LinkAccess).OS
}

func (s *Server) linkHasAgent(l serverlink.Link, agent string) bool {
	if !l.On || !linkOffersAgent(l, agent) {
		return false
	}
	kind := api.Agent(agent)
	a, err := s.st.AccessList("link:" + l.ID)
	if err != nil {
		return false
	}
	for who, row := range a.Users {
		if api.MachineGrant(s.boundLink(l, who, row)).Uses(kind) {
			return true
		}
	}
	for _, b := range s.bindRows() {
		if b.State == store.BindBound && b.Peer == l.App {
			if _, had := a.Users[b.There]; !had && api.MachineGrant(s.boundLink(l, b.There, store.Access{})).Uses(kind) {
				return true
			}
		}
	}
	return false
}

func (s *Server) linkHasGroup(l serverlink.Link, g int64) bool {
	if !l.Shares(g) {
		return false
	}
	a, err := s.st.AccessList("link:" + l.ID)
	if err != nil {
		return false
	}
	for who, row := range a.Users {
		if s.boundLink(l, who, row).Allows(g) {
			return true
		}
	}
	for _, b := range s.bindRows() {
		if b.State == store.BindBound && b.Peer == l.App {
			if _, had := a.Users[b.There]; !had && s.boundLink(l, b.There, store.Access{}).Allows(g) {
				return true
			}
		}
	}
	return false
}

func (s *Server) linkAccess(l serverlink.Link) (api.LinkAccess, error) {
	a, err := s.st.AccessList("link:" + l.ID)
	if err != nil {
		return api.LinkAccess{}, err
	}
	out := api.LinkAccess{OS: hostOS, On: l.On, Declined: l.Declined, Users: []api.MachineMember{}}
	out.Offered = []string{}
	for _, o := range l.Offered {
		out.Offered = append(out.Offered, o.Login)
	}
	for who, g := range a.Users {
		eff := s.boundLink(l, who, g)
		out.Users = append(out.Users, accessMember(who, eff))
	}
	// A bound pair's login there with no row of its own: by its pair (docs/link.md "账号绑定").
	for _, b := range s.bindRows() {
		if _, had := a.Users[b.There]; b.State == store.BindBound && b.Peer == l.App && !had {
			if g := s.linkGrant(l, gate.Identity{Self: s.self, Node: true, App: l.App, Login: strings.TrimPrefix(b.There, l.App+"/")}, true); g.Admin || g.Bash || g.All || len(g.Guilds) > 0 || hasOfferedHarness(l, g) {
				out.Users = append(out.Users, accessMember(b.There, g))
			}
		}
	}
	slices.SortFunc(out.Users, func(a, b api.MachineMember) int { return strings.Compare(a.Who, b.Who) })
	groupSet := map[int64]bool{}
	for _, u := range out.Users {
		if u.All {
			out.All = true
		} else {
			for _, gid := range u.Guilds {
				if !slices.Contains(l.Declined, gid) {
					groupSet[gid] = true
				}
			}
		}
	}
	if !out.All && len(groupSet) > 0 {
		for gid := range groupSet {
			out.Groups = append(out.Groups, gid)
		}
		slices.Sort(out.Groups)
	}
	if l.On && (out.All || len(groupSet) > 0) {
		ws, err := s.st.Workspaces()
		if err != nil {
			return api.LinkAccess{}, err
		}
		faces, err := s.st.Faces()
		if err != nil {
			return api.LinkAccess{}, err
		}
		for _, w := range ws {
			if l.Shares(w.ID) && (out.All || groupSet[w.ID]) {
				g := api.LinkGroup{ID: w.ID, Name: w.Name, Color: api.Color(w.Color)}
				if v := faces.Versions[store.GuildAvatarKey(w.ID)]; v != "" {
					g.Avatar = fmt.Sprintf("/v1/internal/guilds/%d/avatar?v=%s", w.ID, v)
				}
				out.Folders = append(out.Folders, g)
			}
		}
	}
	return out, nil
}
func (s *Server) getLinkAccess(w http.ResponseWriter, r *http.Request) {
	c := callerOf(r)
	l, ok := s.linkOf(c)
	if !ok || !s.ownLinkToken(c) {
		s.forbid(w, r, errLinkToken)
		return
	}
	out, err := s.linkAccess(l)
	if err != nil {
		s.error(w, r, err)
		return
	}
	reply(w, 200, out)
}

// getLinkLogins is GET /v1/internal/link/logins: returns this node's person logins (id, name,
// avatar, online) to a paired peer over its bare Link token so the peer can list all people when
// configuring its Link, computer, or credential rosters.
func (s *Server) getLinkLogins(w http.ResponseWriter, r *http.Request) {
	c := callerOf(r)
	if !s.ownLinkToken(c) {
		s.forbid(w, r, errLinkToken)
		return
	}
	out := []api.Login{}
	for _, e := range s.gate().Access().Endpoints {
		if e.Kind != gate.KindPanel {
			continue
		}
		out = append(out, api.Login{
			App:        s.self,
			ID:         e.ID,
			Name:       e.Name,
			Avatar:     e.Avatar,
			Online:     e.Online > 0,
			LastSeenAt: ms(e.LastSeenAt),
			ApprovedAt: ms(e.ApprovedAt),
		})
	}
	slices.SortFunc(out, func(a, b api.Login) int {
		return cmp.Or(strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), strings.Compare(a.ID, b.ID))
	})
	reply(w, 200, out)
}

// nodeLogins is GET /v1/internal/nodes/{node}/logins: lists the person logins of a linked peer
// (fetching live from the peer's /v1/internal/link/logins when connected and merging with any
// locally cached logins so offline or older peers still work).
func (s *Server) nodeLogins(w http.ResponseWriter, r *http.Request) {
	c := callerOf(r)
	if c.byAgent() || (!c.Web() && !c.Host()) {
		s.forbid(w, r, access.ErrManage)
		return
	}
	app, err := s.nodeRef(r.PathValue("node"))
	if err == nil && app == "" {
		err = errNoNode
	}
	if placeError(w, err) {
		return
	}
	byID := map[string]api.Login{}
	if others, err := s.st.Logins(); err == nil {
		for _, l := range others {
			if l.App != app || l.ID == "" || l.ID == gate.HostID || api.Agent(l.ID).Known() || strings.HasPrefix(l.ID, ident.AgentPrefix) || strings.HasPrefix(l.ID, "script:") {
				continue
			}
			byID[l.ID] = api.Login{
				App:        app,
				ID:         l.ID,
				Name:       l.Name,
				Avatar:     s.loginAvatarURL(app, l.ID),
				CreatedAt:  ms(l.CreatedAt),
				LastSeenAt: ms(l.LastActive),
				ApprovedAt: ms(l.ApprovedAt),
			}
		}
	}
	if s.linkc != nil {
		if id, linked := s.linkc.Of(app); linked && s.linkc.Online(id) {
			qctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
			req, err := http.NewRequestWithContext(qctx, http.MethodGet, "/v1/internal/link/logins", nil)
			if err == nil {
				if resp, err := s.linkc.Send(qctx, id, nil, req); err == nil {
					if resp.StatusCode == http.StatusOK {
						var remote []api.Login
						if raw, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20)); err == nil && json.Unmarshal(raw, &remote) == nil {
							for _, l := range remote {
								if l.ID == "" || l.ID == gate.HostID || api.Agent(l.ID).Known() || strings.HasPrefix(l.ID, ident.AgentPrefix) || strings.HasPrefix(l.ID, "script:") {
									continue
								}
								l.App = app
								if l.Avatar != "" {
									l.Avatar = nodeFaceURL(app, l.Avatar)
								}
								byID[l.ID] = l
							}
						}
					}
					_ = resp.Body.Close()
				}
			}
			cancel()
		}
	}
	out := make([]api.Login, 0, len(byID))
	for _, l := range byID {
		if b, ok := s.boundOf(app + "/" + l.ID); ok {
			l.OwnName, l.OwnAvatar = l.Name, l.Avatar
			l.Name, l.Avatar = s.bindShown(b)
		}
		out = append(out, l)
	}
	slices.SortFunc(out, func(a, b api.Login) int {
		return cmp.Or(strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), strings.Compare(a.ID, b.ID))
	})
	reply(w, 200, out)
}

func (s *Server) publishAllLinkAccess() {
	if s.links == nil {
		return
	}
	for _, v := range s.links.List() {
		if _, ok := s.links.Outgoing(v.ID); ok {
			s.publishLinkAccess(v.ID)
		}
	}
}

func (s *Server) publishLinkAccess(id string) {
	l, ok := s.links.Get(id)
	if !ok {
		return
	}
	out, err := s.linkAccess(l)
	if err != nil {
		s.logf("link access: %v", err)
		return
	}
	s.linkFeed.Set(id, out)
	s.watching.again(l.App)
	if s.gate() != nil {
		for _, e := range s.gate().Access().Endpoints {
			if s.appMayManageLogins(e) {
				s.watching.again(e.ID)
			}
		}
	}
}

// Push the same snapshot on the private sessions connection, outside the public watch keys.
func (p linkPeer) WatchAccess(ctx context.Context, c sessions.Conn) {
	id := p.l.ID
	sub := p.s.linkFeed.Subscribe([]string{id})
	// Do not hold a grant behind the UI coalescing interval while channel events flow.
	sub.MinInterval = 0
	defer sub.Close()
	p.s.publishLinkAccess(id)
	_ = sub.Run(ctx, func(event string, b []byte) error {
		if event != "state" {
			return nil
		}
		var ev struct{ Value json.RawMessage }
		if err := json.Unmarshal(b, &ev); err != nil {
			return err
		}
		return c.Write(ctx, sessions.Msg{Access: ev.Value})
	}, func() error { return nil }, func() {})
}

func (s *Server) linkActor(ctx context.Context) (string, bool) {
	id, ok := gate.FromContext(ctx)
	if !ok {
		return "", false
	}
	return s.linkPerson(id)
}

func (s *Server) linkPerson(id gate.Identity) (string, bool) {
	if id.Host() {
		if id.Login == "" {
			return "", false
		}
		return s.personID(id.Login), false
	}
	if id.Node && !id.Web() {
		if id.Login != "" && !id.Limited {
			if b, ok := s.boundOf(ident.PersonOf(id.App, id.Login)); ok {
				_, here, _ := ident.Login(b.Here)
				return b.Here, !s.hasAllID(s.webWho(here, ""))
			}
		}
		if !id.Limited && s.linkRights(caller{Identity: id}).Bash {
			// A linked Admin without a bound local login still maps to this node's host ID for
			// explicit routes (e.g. joining a teammate); the destination node decides live.
			return s.personID(gate.HostID), false
		}
	}
	return id.ID(), !s.hasAllID(id)
}

func hasOfferedHarness(l serverlink.Link, grant store.Access) bool {
	return len(offeredHarness(l, grant)) > 0
}

func offersHarness(l serverlink.Link, grant store.Access, kind api.Agent) bool {
	return kind != "" && slices.Contains(offeredHarness(l, grant), string(kind))
}

func receivedShares(grant store.Access, offered []string) []string {
	g := api.MachineGrant(grant)
	var shares []string
	for _, login := range offered {
		if login == "" {
			continue
		}
		// Live offers set Login == Agent; LinkAccess only carries Offer.Login today, so
		// custom mismatched logins would need LinkAccess to carry the kind as well.
		if g.Uses(api.Agent(login)) {
			shares = append(shares, login)
		}
	}
	return shares
}

func (s *Server) receivedHasShares(grant store.Access, app string) bool {
	v, ok := s.receivedAccess.Load(app)
	if !ok {
		return false
	}
	a := v.(api.LinkAccess)
	return a.On && len(receivedShares(grant, a.Offered)) > 0
}

func allowsPeerCall(l serverlink.Link, method string, grant store.Access) bool {
	switch method {
	case "Choices", "Open", "PeerSessions", "PeerQuota":
		return hasOfferedHarness(l, grant)
	case "Close":
		return grant.Admin || grant.Bash || grant.All || len(grant.Guilds) > 0 || hasOfferedHarness(l, grant)
	case "Decline":
		return grant.All
	default:
		return false
	}
}

func (p linkPeer) allowsKind(kind api.Agent) bool {
	return offersHarness(p.now(), p.callerGrant, kind)
}

func (p linkPeer) denyKind(kind api.Agent) error {
	return &access.Denied{
		What: "using " + string(kind) + " on " + p.s.ownName(),
		Need: access.NeedRule,
		Rule: "requires " + string(kind) + " in this login's Harness, granted by an Admin on " + p.s.ownName(),
	}
}

func (p linkPeer) peerCallDenied(l serverlink.Link, method string) *access.Denied {
	what := "calling " + method + " over the Link"
	switch method {
	case "Choices", "Open", "PeerSessions", "PeerQuota":
		return &access.Denied{
			What: what,
			Need: access.NeedRule,
			Rule: "requires an installed kind in this login's Harness, granted by an Admin on " + p.s.ownName(),
		}
	default:
		return &access.Denied{What: what, Need: access.NeedUser}
	}
}

func (p linkPeer) CheckCall(m sessions.Msg) (sessions.Peer, error) {
	// PeerUsage only reads rows already counted to the calling peer (p.whose()), so a peer can
	// always read its own usage even when this Link is off or scoped to specific callers.
	// PeerSync is that Iridium's own setting with this one, as PUT apps/{it}/sync by it is.
	if m.M == "PeerUsage" || m.M == "PeerSync" || m.M == "PeerGitHub" {
		return p, nil
	}
	l := p.now()
	what := "calling " + m.M + " over the Link"
	if !l.On {
		return nil, &access.Denied{What: what, Rule: "the Link is off"}
	}
	// What that Iridium's people do to an agent this one runs for it (sessions.PeerMay, Drives
	// checked in answer before any runs): that Iridium judges by its own rules, this one does it
	// (docs/link.md "会话接口" :219, :220; "记录和停", #4276). The record's calls carry no one.
	if sessions.PeerMay[m.M] {
		return p, nil
	}
	if m.Who == "" {
		// A peer predating login-aware calls acts under the migrated wildcard.
		a, err := p.s.st.AccessList("link:" + l.ID)
		if err != nil {
			return nil, err
		}
		if !m.Limited {
			grant := a.Users[l.App+"/*"]
			if allowsPeerCall(l, m.M, grant) {
				p.callerGrant = grant
				p.callerAdmin = grant.Admin || grant.Bash
				return p, nil
			}
		}
	} else if node, login, ok := ident.Login(m.Who); ok && (node == l.App || (ident.ValidNode(node) && node != p.s.self)) {
		id := gate.Identity{Node: true, App: node, Login: login, Self: p.s.self, Limited: m.Limited}
		grant := p.s.linkGrant(l, id, !m.Limited)
		if allowsPeerCall(l, m.M, grant) {
			p.callerGrant = grant
			p.callerAdmin = grant.Admin || grant.Bash
			return p, nil
		}
		return nil, p.s.deny(caller{Identity: id}, p.peerCallDenied(l, m.M))
	}
	return nil, p.s.deny(caller{Identity: gate.Identity{App: l.App, Self: p.s.self, Limited: m.Limited}}, p.peerCallDenied(l, m.M))
}

// A return visit follows an active offer in the opposite direction and
// exists only while an agent from the caller's node is in this channel.
func (s *Server) returnChannel(c caller, id string) bool {
	if c.Limited || s.ch == nil || s.far == nil {
		return false
	}
	v, ok := s.receivedAccess.Load(c.App)
	if !ok || !v.(api.LinkAccess).On {
		return false
	}
	return slices.ContainsFunc(s.ch.Agents(id), func(sid string) bool { return s.far.Far(sid) == c.App })
}

func (s *Server) offersTo(app string) bool {
	l, ok := s.linkOfWhose(app)
	return ok && l.On
}

// Looking up a session's face requires a shared channel. A return visit
// only conveys the messages and mentions inside the channel itself.
func (s *Server) seesAgentFace(c caller, id string) bool {
	if l, ok := s.linkOf(c); ok {
		return slices.ContainsFunc(s.ch.Of(id), func(ch string) bool {
			g, found := s.guildOf(ch)
			return found && s.sharedChannel(c, l, g)
		})
	}
	return s.seesUser(c, ident.AgentOf(s.self, id))
}

func (s *Server) sharedChannel(c caller, l serverlink.Link, g int64) bool {
	if c.Login == "" {
		return s.linkHasGroup(l, g)
	}
	return l.Shares(g) && s.linkRights(c).Allows(g)
}

func (b satoriBackend) PeerAudience(c satori.Caller, id string) *satori.Audience {
	l, ok := b.s.linkOf(b.s.callerAs(c))
	if !ok {
		return nil
	}
	g, _ := b.s.guildOf(id)
	if !b.s.linkHasGroup(l, g) {
		g = 0
	}
	// Snapshot the peer, independent of the login requesting this page.
	peer := caller{Identity: gate.Identity{App: l.App}}
	var bots []string
	if b.s.ch != nil {
		prefix := l.App + "/" + ident.BotLinkPrefix
		for _, p := range b.s.ch.People(id) {
			if strings.HasPrefix(p, prefix) {
				bots = append(bots, p)
			}
		}
		slices.Sort(bots)
	}
	return &satori.Audience{Guild: g, Return: b.s.returnChannel(peer, id), Bots: bots}
}

func (s *Server) seesRemote(c caller, app string, a satori.Audience) bool {
	if !c.Web() && !c.Host() {
		if s.isBotApp(c.App) {
			owner, ok := s.botOwnerCaller(c)
			return ok && s.seesRemote(owner, app, a)
		}
		return false
	}
	if a.Return && s.hasAll(c) && s.offersTo(app) {
		return true
	}
	if a.Guild == 0 {
		return false
	}
	grant, known := s.receivedGrant(c, app)
	if !known {
		return s.hasAll(c)
	}
	return grant.Allows(a.Guild)
}

// Live events carry the provider's scope at emission. Cached rows must
// instead be checked against the most recent scope received from the peer.
func (s *Server) cachedGuild(app string, group int64) int64 {
	if v, ok := s.receivedAccess.Load(app); ok {
		a := v.(api.LinkAccess)
		if !a.Shares(group) {
			return 0
		}
	}
	return group
}

// Only roster managers receive other logins' grants. A connection manager
// may still disconnect a peer without seeing or using its capabilities.
func (s *Server) receivedView(c caller, a *api.App) {
	v, ok := s.receivedAccess.Load(a.ID)
	if !ok {
		return
	}
	access := v.(api.LinkAccess)
	grant, _ := s.receivedGrant(c, a.ID)
	g := api.MachineGrant{Admin: grant.Admin, Bash: grant.Bash, All: grant.All && access.All, Harness: grant.Harness}
	if access.All {
		g.Guilds = grant.Guilds
	} else if grant.All {
		g.Guilds = slices.Clone(access.Groups)
	} else {
		for _, id := range grant.Guilds {
			if access.Shares(id) {
				g.Guilds = append(g.Guilds, id)
			}
		}
	}
	a.LinkGrant = &g
	shares := receivedShares(grant, access.Offered)
	if len(shares) == 0 {
		if a.Far {
			a.Far, a.Why = false, fault.NotShared.Code
		}
		a.Shares = nil
	} else {
		a.Shares = shares
	}
	if !c.Web() && !c.Host() {
		return
	}
	full := s.panel(c) || grant.Admin
	if !full && !grant.All && len(grant.Guilds) == 0 && len(shares) == 0 {
		return
	}
	// The groups' faces are the sharing node's: fetched through it here (nodeFaceURL).
	access.Folders = slices.Clone(access.Folders)
	for i := range access.Folders {
		access.Folders[i].Avatar = nodeFaceURL(a.ID, access.Folders[i].Avatar)
	}
	if !full {
		prev := access
		access.Users = []api.MachineMember{accessMember(c.ID(), grant)}
		if len(shares) == 0 {
			access.Offered = nil
		} else {
			access.Offered = shares
		}
		if !grant.All {
			access.All = false
			access.Groups = nil
			for _, id := range grant.Guilds {
				if prev.Shares(id) {
					access.Groups = append(access.Groups, id)
				}
			}
			access.Folders = slices.DeleteFunc(slices.Clone(access.Folders), func(g api.LinkGroup) bool { return !grant.Allows(g.ID) })
		}
	}
	a.Received = &access
}

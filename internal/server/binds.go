package server

// A login of this node bound to a login of a linked node (docs/link.md "账号绑定"): one person on
// both. Asked by the login here (POST internal/binds), told the other node over their Link
// (POST internal/link/binds, op ask), answered there by that login alone (its 请求: a link_bind
// need), told back (yes, no); both nodes keep the pair. Either login unbinds it on both (drop),
// and sets whose name and face the pair shows (looks), the same on both. On each machine the pair
// has the higher grant of the two logins' (can, linkGrant); everywhere it is one person by the
// login here (oneID), its chosen name and face (personProfile).

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kumoSleeping/iridium/internal/access"
	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/ctx/assemble"
	"github.com/kumoSleeping/iridium/internal/fault"
	"github.com/kumoSleeping/iridium/internal/gate"
	"github.com/kumoSleeping/iridium/internal/ident"
	serverlink "github.com/kumoSleeping/iridium/internal/link"
	"github.com/kumoSleeping/iridium/internal/place"
	"github.com/kumoSleeping/iridium/internal/store"
)

// bindsKey is the carried state of the pairs (api.Binds).
const bindsKey = "binds"

// bindPath is where one node tells another of a pair (api.PeerBind).
const bindPath = "/v1/internal/link/binds"

func (s *Server) bindRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/internal/binds", s.bindAsk)
	mux.HandleFunc("DELETE /v1/internal/binds", s.bindDrop)
	mux.HandleFunc("PUT /v1/internal/binds/looks", s.bindLooks)
	mux.HandleFunc("GET /v1/internal/binds/github", s.bindGitHubs)
	mux.HandleFunc("POST /v1/internal/link/binds", s.peerBind) // bindPath
	s.linkAskRoutes(mux)
}

// bindRows is every pair as kept (asked, sent and bound).
func (s *Server) bindRows() []store.Bind {
	if s.st == nil {
		return nil
	}
	rows, err := s.st.Binds()
	if err != nil {
		s.logf("server: binds: %v", err)
		return nil
	}
	return rows
}

// boundOf is the bound pair id (a whole ID) is one of.
func (s *Server) boundOf(id string) (store.Bind, bool) {
	if id == "" {
		return store.Bind{}, false
	}
	for _, b := range s.bindRows() {
		if b.State == store.BindBound && (b.Here == id || b.There == id) {
			return b, true
		}
	}
	return store.Bind{}, false
}

// boundPairs are the bound pairs' logins, each to the other of its pair, both ways: a set of people
// (a wake list, approvers) naming one names the other too (deliver.Paired).
func (s *Server) boundPairs() map[string]string {
	var out map[string]string
	for _, b := range s.bindRows() {
		if b.State != store.BindBound {
			continue
		}
		if out == nil {
			out = map[string]string{}
		}
		out[b.Here], out[b.There] = b.There, b.Here
	}
	return out
}

// oneID is the ID person id is one by here: a bound pair's login here, else id itself.
func (s *Server) oneID(id string) string {
	if b, ok := s.boundOf(id); ok {
		return b.Here
	}
	return id
}

// samePerson: a and b are one person here (the same ID, or a bound pair).
func (s *Server) samePerson(a, b string) bool {
	return a == b || a != "" && b != "" && s.oneID(a) == s.oneID(b)
}

// isOrigin: c is the person o (a turn's origin) is, by the same login or the other of its bound pair.
func (s *Server) isOrigin(o gate.Identity, c caller) bool {
	return o.App == c.App && o.Login == c.Login || o.Login != "" && c.Login != "" && s.samePerson(o.ID(), c.ID())
}

// bindLooks is what pair b shows: the chosen node's login's name and face.
func (s *Server) bindShown(b store.Bind) (name, avatar string) {
	nameID, faceID := b.Here, b.Here
	if b.NameNode == b.Peer {
		nameID = b.There
	}
	if b.FaceNode == b.Peer {
		faceID = b.There
	}
	n, _ := s.ownProfile(nameID)
	f, _ := s.ownProfile(faceID)
	_, login, _ := ident.Login(nameID)
	return cmp.Or(n.Name, login), f.Avatar
}

// personProfile is person id's name and face here: a bound pair's as it chose (bindShown).
func (s *Server) personProfile(id string) (api.Profile, bool) {
	p, ok := s.ownProfile(id)
	if b, bound := s.boundOf(id); bound {
		p.Name, p.Avatar = s.bindShown(b)
		p.Kind = api.CardKindPerson
		return p, true
	}
	return p, ok
}

// hostGrantOf is what the host gives who (a whole ID) by itself: whether it is the Master, its grant.
func (s *Server) hostGrantOf(who string) (bool, store.Access) {
	m, err := s.st.AccessList(store.Host)
	if err != nil {
		return false, store.Access{}
	}
	return m.Master != "" && who == m.Master, m.Users[who]
}

// linkRow is what link l's roster gives who by itself (its row, else its node's 默认权限 wildcard row
// where wildcard, capped by l's 开放范围).
func (s *Server) linkRow(l serverlink.Link, who string, wildcard bool) store.Access {
	m, err := s.st.AccessList("link:" + l.ID)
	if err != nil {
		return store.Access{}
	}
	if a, ok := m.Users[who]; ok {
		return a
	}
	if wildcard {
		return m.Users[ident.People(l.App)]
	}
	return store.Access{}
}

// boundHost is the host's grant to the login here of a bound pair, raised to what this node's
// Link to the other node gives the login there, as the host has it (access.ToHost: the groups the
// Link shares, never admin or bash).
func (s *Server) boundHost(who string, a store.Access) store.Access {
	if who == "" {
		return a
	}
	cur := api.MachineGrant(a)
	for _, b := range s.bindRows() {
		if b.State != store.BindBound || b.Here != who {
			continue
		}
		l, ok := s.linkOfWhose(b.Peer)
		if !ok || !l.On || l.App != b.Peer {
			continue
		}
		cur = access.Higher(cur, s.linkAsHost(l, b.There))
	}
	return store.Access(cur)
}

// linkAsHost is what link l's roster gives who, as the host has it (access.ToHost).
func (s *Server) linkAsHost(l serverlink.Link, who string) api.MachineGrant {
	return access.ToHost(api.MachineGrant(s.linkRow(l, who, true)), l.Declined)
}

// boundLink is link l's grant to the login there of a bound pair, raised to the host's to the
// login here (the Master's as Member).
func (s *Server) boundLink(l serverlink.Link, who string, a store.Access) store.Access {
	b, ok := s.boundOf(who)
	if !ok || b.There != who || b.Peer != l.App {
		return a
	}
	master, h := s.hostGrantOf(b.Here)
	return store.Access(access.Higher(api.MachineGrant(a), access.FromHost(master, api.MachineGrant(h))))
}

// bindChanges is how binding here (this node's login) and there changes their tiers on this
// node's machines: the host's to here, this node's Link's to there.
func (s *Server) bindChanges(here, there string) []api.BindChange {
	var out []api.BindChange
	peer := ident.Node(there)
	l, linked := s.linkOfWhose(peer)
	linked = linked && l.On && l.App == peer
	var row store.Access
	if linked {
		row = s.linkRow(l, there, true)
	}
	master, h := s.hostGrantOf(here)
	node := s.ownName()
	if !master && linked {
		after := access.Higher(api.MachineGrant(h), s.linkAsHost(l, there))
		if from, to := access.Tier(false, api.MachineGrant(h)), access.Tier(false, after); from != to {
			out = append(out, api.BindChange{Node: node, Who: s.loginName(here), From: from, To: to})
		}
	}
	if linked {
		after := access.Higher(api.MachineGrant(row), access.FromHost(master, api.MachineGrant(h)))
		if from, to := access.Tier(false, api.MachineGrant(row)), access.Tier(false, after); from != to {
			out = append(out, api.BindChange{Node: node, Who: s.loginName(there), From: from, To: to})
		}
	}
	return out
}

// loginName is a login's own name here (not a pair's).
func (s *Server) loginName(id string) string {
	p, _ := s.ownProfile(id)
	_, login, _ := ident.Login(id)
	return cmp.Or(p.Name, login)
}

// bindView is pair b as the page has it.
func (s *Server) bindView(b store.Bind) api.Bind {
	hp, _ := s.ownProfile(b.Here)
	tp, _ := s.ownProfile(b.There)
	name, avatar := s.bindShown(b)
	return api.Bind{Here: b.Here, There: b.There, Peer: b.Peer, PeerName: s.nodeName(b.Peer), State: api.BindState(b.State),
		NameNode: b.NameNode, FaceNode: b.FaceNode, GitHubNode: b.GitHubNode, Name: name, Avatar: avatar,
		HereName: s.loginName(b.Here), ThereName: s.loginName(b.There), HereAvatar: hp.Avatar, ThereAvatar: tp.Avatar}
}

// publishBinds carries the pairs (bound and sent; asked ones are needs), and tells what shows or
// grants by them: the needs, the lists, the Links' rosters.
func (s *Server) publishBinds() {
	out := api.Binds{Binds: []api.Bind{}}
	for _, b := range s.bindRows() {
		if b.State == store.BindSent || b.State == store.BindBound {
			out.Binds = append(out.Binds, s.bindView(b))
		}
	}
	s.hub.Set(bindsKey, out)
	if s.asks != nil {
		s.asks.poke()
	}
}

// bindsChanged: pair here–there was made, changed or ended: its grants and what shows it.
func (s *Server) bindsChanged(here, there string) {
	s.publishBinds()
	s.pairPlacesSoon()
	if s.links != nil {
		if l, ok := s.linkOfWhose(ident.Node(there)); ok {
			s.accessUpdated("link:"+l.ID, there)
		}
	}
	s.accessUpdated(store.Host, here)
	s.membersChanged()
	s.cardsChanged(true)
	s.listSoon()
}

// bindsFor is the carried pairs as c sees them: the bound ones, and its own sent one.
func (s *Server) bindsFor(c caller, v []byte) []byte {
	var in api.Binds
	if json.Unmarshal(v, &in) != nil {
		return v
	}
	out := api.Binds{Binds: []api.Bind{}}
	for _, b := range in.Binds {
		if b.State == api.BindBound || c.Web() && b.Here == c.ID() {
			out.Binds = append(out.Binds, b)
		}
	}
	raw, _ := json.Marshal(out)
	return raw
}

// bindNeeds are the asks kept here, each a link_bind need of the login asked.
func (s *Server) bindNeeds() []api.Need {
	var out []api.Need
	for _, b := range s.bindRows() {
		if b.State != store.BindAsked {
			continue
		}
		var ask api.PeerBind
		_ = json.Unmarshal([]byte(b.Ask), &ask)
		hp, _ := s.ownProfile(b.Here)
		tp, _ := s.ownProfile(b.There)
		master, h := s.hostGrantOf(b.Here)
		_, login, _ := ident.Login(b.Here)
		name := cmp.Or(tp.Name, ask.Name, ask.From)
		bn := &api.BindNeed{There: b.There, Name: name, Avatar: tp.Avatar, Node: s.nodeName(b.Peer), Tier: ask.Tier,
			Here: b.Here, HereName: s.loginName(b.Here), HereAvatar: hp.Avatar, HereNode: s.ownName(), HereTier: access.Tier(master, api.MachineGrant(h))}
		// The asking node names the login here as it knows it: by its ID where it has not seen it
		// (loginName); here, by its name.
		theirs := slices.Clone(ask.Changes)
		for i, x := range theirs {
			if x.Who == login {
				theirs[i].Who = s.loginName(b.Here)
			}
		}
		bn.Changes = append(s.bindChanges(b.Here, b.There), theirs...)
		if bn.Changes == nil {
			bn.Changes = []api.BindChange{}
		}
		out = append(out, api.Need{ID: "bind:" + strings.Replace(b.There, "/", ":", 1), Kind: api.NeedLinkBind, Name: name, Asker: b.There, Login: login, CreatedAt: b.At, Bind: bn})
	}
	return out
}

// bindRow is the row of here (this node's login) with there's node.
func (s *Server) bindRow(here, peer string) (store.Bind, bool) {
	for _, b := range s.bindRows() {
		if b.Here == here && b.Peer == peer {
			return b, true
		}
	}
	return store.Bind{}, false
}

// tellPeer tells the node of a pair op, as c's login there where c is a person here.
func (s *Server) tellPeer(ctx context.Context, c caller, peer string, m api.PeerBind) error {
	if s.linkc == nil {
		return s.nodeDown(peer)
	}
	id, ok := s.linkc.Of(peer)
	if !ok || !s.linkc.Online(id) {
		return s.nodeDown(peer)
	}
	body, err := json.Marshal(m)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, bindPath, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	var as *serverlink.Login
	if c.Web() {
		l := s.linkLogin(c, peer)
		as = &l
	}
	resp, err := s.linkc.Send(ctx, id, as, req)
	if errors.Is(err, serverlink.ErrOffline) {
		return s.nodeDown(peer)
	}
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return &nodeAnswer{status: resp.StatusCode, body: raw}
	}
	return nil
}

// bindFault answers err of a pair's change.
func (s *Server) bindFault(w http.ResponseWriter, r *http.Request, err error) {
	var na *nodeAnswer
	switch {
	case placeError(w, err):
	case errors.Is(err, store.ErrBound):
		refuse(w, fault.Bound, "bound already")
	case errors.As(err, &na):
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(na.status)
		_, _ = w.Write(na.body)
	default:
		s.error(w, r, err)
	}
}

// bindAsk is POST internal/binds: the caller, a person here, asks a login of a linked node to be
// it there.
func (s *Server) bindAsk(w http.ResponseWriter, r *http.Request) {
	c := callerOf(r)
	var req api.NewBind
	if !webPerson(c) {
		s.forbid(w, r, &access.Denied{What: "binding an account", Need: access.NeedPerson, Rule: "a person of this Iridium binds their own login"})
		return
	}
	if !readJSON(w, r, &req) {
		return
	}
	peer, login, ok := ident.Login(req.There)
	if !ok || peer == s.self || !ident.IsPerson(req.There) {
		refuse(w, fault.BadThere, "not a person of a linked node")
		return
	}
	if info, ok := s.gate().Endpoint(peer); !ok || !isNode(info) {
		refuse(w, fault.BadThere, "not a person of a linked node")
		return
	}
	here := c.ID()
	if b, ok := s.bindRow(here, peer); ok && b.State == store.BindBound {
		bindFaultConflict(w)
		return
	}
	// What ended here and is not told there yet goes first: an ask in its place would forget it.
	if err := s.tellDrops(r.Context(), peer); err != nil {
		s.bindFault(w, r, err)
		return
	}
	if b, ok := s.bindRow(here, peer); ok && b.State == store.BindSent && b.There != req.There {
		_, old, _ := ident.Login(b.There)
		if err := s.tellPeer(r.Context(), c, peer, api.PeerBind{Op: "drop", From: c.Login, To: old}); err != nil {
			s.bindFault(w, r, err)
			return
		}
	}
	master, h := s.hostGrantOf(here)
	m := api.PeerBind{Op: "ask", From: c.Login, To: login, Name: s.loginName(here), Tier: access.Tier(master, api.MachineGrant(h)),
		Changes: s.bindChanges(here, req.There)}
	if err := s.tellPeer(r.Context(), c, peer, m); err != nil {
		s.bindFault(w, r, err)
		return
	}
	if err := s.st.PutBind(store.Bind{Here: here, Peer: peer, There: req.There, State: store.BindSent, NameNode: s.self, FaceNode: s.self}); err != nil {
		s.bindFault(w, r, err)
		return
	}
	s.logf("server: %s asked %s to be bound", here, req.There)
	s.publishBinds()
	reply(w, http.StatusOK, api.Binds{Binds: []api.Bind{}})
}

func bindFaultConflict(w http.ResponseWriter) {
	refuse(w, fault.Bound, "bound already")
}

// bindDrop is DELETE internal/binds?there=: the caller's pair with there unbound (or its ask
// taken back), on both nodes.
func (s *Server) bindDrop(w http.ResponseWriter, r *http.Request) {
	c := callerOf(r)
	if !webPerson(c) {
		s.forbid(w, r, &access.Denied{What: "unbinding an account", Need: access.NeedPerson, Rule: "a person of this Iridium unbinds their own login"})
		return
	}
	there := r.URL.Query().Get("there")
	peer, _, _ := ident.Login(there)
	b, ok := s.bindRow(c.ID(), peer)
	if !ok || b.There != there || b.State == store.BindAsked {
		refuse(w, fault.NoSuchBind, "no such pair")
		return
	}
	if err := s.unbind(b); err != nil {
		s.error(w, r, err)
		return
	}
	s.logf("server: %s and %s unbound", b.Here, b.There)
	w.WriteHeader(http.StatusNoContent)
}

// unbind ends pair (or ask) b here at once; the other node is told now where it is reached, else
// as it next is (a BindDrop row till then: tellDrops).
func (s *Server) unbind(b store.Bind) error {
	if err := s.st.EndBind(b.Here, b.There); err != nil {
		return err
	}
	s.bindsChanged(b.Here, b.There)
	s.dropsSoon()
	return nil
}

// tellDrops tells peer ("" each one reached) of each pair ended here (BindDrop), forgetting each
// it took. A peer not reached: why (nodeDown), the rest kept for later.
func (s *Server) tellDrops(ctx context.Context, peer string) error {
	var offline error
	for _, b := range s.bindRows() {
		if b.State != store.BindDrop || peer != "" && b.Peer != peer {
			continue
		}
		_, from, _ := ident.Login(b.Here)
		_, to, _ := ident.Login(b.There)
		err := s.tellPeer(ctx, caller{}, b.Peer, api.PeerBind{Op: "drop", From: from, To: to})
		var na *nodeAnswer
		if err != nil && !(errors.As(err, &na) && na.status < 500) {
			offline = cmp.Or(offline, err)
			continue
		}
		if _, err := s.st.DropBind(b.Here, b.There); err != nil {
			return err
		}
	}
	return offline
}

// dropsSoon tells the pairs ended here to the nodes reached, off the caller's goroutine: as a
// pair ends, and as a Link's connection comes up (links.go OnChange). One run at a time; asked
// meanwhile, once more.
func (s *Server) dropsSoon() {
	if !slices.ContainsFunc(s.bindRows(), func(b store.Bind) bool { return b.State == store.BindDrop }) {
		return
	}
	s.drops.mu.Lock()
	if s.drops.busy {
		s.drops.again = true
		s.drops.mu.Unlock()
		return
	}
	s.drops.busy = true
	s.drops.mu.Unlock()
	go func() {
		for {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			_ = s.tellDrops(ctx, "")
			cancel()
			s.drops.mu.Lock()
			if !s.drops.again {
				s.drops.busy = false
				s.drops.mu.Unlock()
				return
			}
			s.drops.again = false
			s.drops.mu.Unlock()
		}
	}()
}

// dropBinds ends the pairs of who: a login of this node (told to the other nodes as they are
// reached), or a linked node's app (its Link gone: nothing to tell).
func (s *Server) dropBinds(who string) {
	changed := false
	for _, b := range s.bindRows() {
		switch {
		case b.Here == who && b.State != store.BindDrop:
			if err := s.st.EndBind(b.Here, b.There); err != nil {
				s.logf("server: unbinding %s: %v", who, err)
			}
		case b.Peer == who:
			if _, err := s.st.DropBind(b.Here, b.There); err != nil {
				s.logf("server: unbinding %s: %v", who, err)
			}
		default:
			continue
		}
		changed = true
	}
	if changed {
		s.logf("server: the pairs of %s ended", who)
		s.publishBinds()
		s.membersChanged()
		s.cardsChanged(true)
		s.dropsSoon()
	}
}

// theirChannel is channel ch (this node's, or "<peer>/<id>" one of peer's) as peer keys it: ""
// one of a third node's.
func (s *Server) theirChannel(ch, peer string) string {
	if app, id, remote := s.remoteID(ch); remote {
		if app == peer {
			return id
		}
		return ""
	}
	return s.self + "/" + ch
}

// tellPair tells the other login of reader's pair m (at, read) of channel ch, off the caller's
// way: what names or is read by one of the pair here, the other's mark there.
func (s *Server) tellPair(reader, ch string, m api.PeerBind) {
	if reader == "" {
		return
	}
	for _, b := range s.bindRows() {
		if b.State != store.BindBound || b.Here != reader {
			continue
		}
		msg := m
		if msg.Channel = s.theirChannel(ch, b.Peer); msg.Channel == "" {
			continue
		}
		_, msg.From, _ = ident.Login(b.Here)
		_, msg.To, _ = ident.Login(b.There)
		peer, there := b.Peer, b.There
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			if err := s.tellPeer(ctx, caller{}, peer, msg); err != nil && !notReached(err) {
				s.logf("server: %s of %s on %s: %v", msg.Op, there, ch, err)
			}
		}()
	}
}

// placesChanged: computer id here connected, went or said itself anew (WatchMachines): each pair
// of its owner reads its computers here again at the other node (op places), off the caller's way,
// so that a turn there lists them as they are (pairComputers).
func (s *Server) placesChanged(id string) {
	info, ok := s.gate().Endpoint(id)
	if !ok || info.Owner == "" {
		return
	}
	owner := s.personID(info.Owner)
	for _, b := range s.bindRows() {
		if b.State != store.BindBound || b.Here != owner {
			continue
		}
		m := api.PeerBind{Op: "places"}
		_, m.From, _ = ident.Login(b.Here)
		_, m.To, _ = ident.Login(b.There)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			if err := s.tellPeer(ctx, caller{}, b.Peer, m); err != nil && !notReached(err) {
				s.logf("server: places of %s to %s: %v", b.Here, b.There, err)
			}
		}()
	}
}

// linkedComputers combines bound peer computers of the active holders without
// a network request at the start of a turn.
func (s *Server) linkedComputers(c caller) []assemble.Computer {
	hs, _ := s.holders(c)
	var out []assemble.Computer
	for _, h := range hs {
		id := h.Identity
		if !id.Web() && !id.Limited {
			if b, ok := s.boundOf(id.ID()); ok {
				_, login, _ := ident.Login(b.Here)
				id = s.webWho(login, "")
			}
		}
		if !id.Web() {
			continue
		}
		out = append(out, s.pairComputers(id)...)
	}
	slices.SortFunc(out, func(a, b assemble.Computer) int { return cmp.Compare(a.Name, b.Name) })
	return slices.CompactFunc(out, func(a, b assemble.Computer) bool { return a.Name == b.Name })
}

// pairComputers are the computers of o's pair at the other node (o a person here), each by its
// place there, as last read (pairPlaces): no network at a turn's start. ir sh, files and
// terminals at them go there as o (linkLogin), whose they are there (can).
func (s *Server) pairComputers(o gate.Identity) []assemble.Computer {
	who := o.ID()
	s.pairPCs.mu.Lock()
	var groups []pairPlacesOf
	for k, v := range s.pairPCs.of {
		if k[0] == who {
			groups = append(groups, v)
		}
	}
	s.pairPCs.mu.Unlock()
	if len(groups) == 0 {
		return nil
	}
	s.pairPlacesSoon() // read again for the next turn, not waited on
	var out []assemble.Computer
	for _, k := range groups {
		for _, x := range k.computers {
			// By the name the other node has here: a place in this node's own turns (placeRef).
			out = append(out, assemble.Computer{Name: place.At(x.Name, s.nodeName(k.peer)), OS: x.OS, Offline: x.Offline})
		}
	}
	slices.SortFunc(out, func(a, b assemble.Computer) int { return cmp.Compare(a.Name, b.Name) })
	return out
}

// pairPlaces keeps, by (login here, peer node app ID) of each bound pair, its pair's computers at
// the other node (pairComputers): read there as that node lists them to the login here
// (GET internal/apps, as callerComputers does; computersOf), in the background as a Link's
// connection or a pair changes. One read at a time; asked meanwhile, once more.
type pairPlaces struct {
	mu          sync.Mutex
	of          map[[2]string]pairPlacesOf
	busy, again bool
}

type pairPlacesOf struct {
	peer      string // the other node's app ID here
	node      string // the other node's own name, a place there is written with
	computers []api.CallComputer
}

// pairPlace is computer comp of the pair of c's person at Iridium node (its app ID here) as that
// one writes it, <comp>@<its own name> (as last read: pairPlaces); false: c's person is bound to
// no login there, or that login has no such computer.
func (s *Server) pairPlace(c caller, node, comp string) (string, bool) {
	who := c.ID()
	if !c.Web() || c.Login == "" {
		if id, ok := s.turnIdentity(c); ok && id.Node && id.Login != "" && !c.Limited {
			if b, bound := s.boundOf(ident.PersonOf(id.App, id.Login)); bound {
				who = b.Here
			} else {
				return "", false
			}
		} else {
			return "", false
		}
	}
	s.pairPCs.mu.Lock()
	k, ok := s.pairPCs.of[[2]string{who, node}]
	s.pairPCs.mu.Unlock()
	if !ok {
		return "", false
	}
	for _, x := range k.computers {
		if gate.NameKey(x.Name) == gate.NameKey(comp) {
			return place.At(x.Name, k.node), true
		}
	}
	return "", false
}

func (s *Server) pairPlacesSoon() {
	s.pairPCs.mu.Lock()
	if len(s.pairPCs.of) == 0 && !slices.ContainsFunc(s.bindRows(), func(b store.Bind) bool { return b.State == store.BindBound }) {
		s.pairPCs.mu.Unlock()
		return
	}
	if s.pairPCs.busy {
		s.pairPCs.again = true
		s.pairPCs.mu.Unlock()
		return
	}
	s.pairPCs.busy = true
	s.pairPCs.mu.Unlock()
	go func() {
		for {
			s.readPairPlaces()
			s.pairPCs.mu.Lock()
			if !s.pairPCs.again {
				s.pairPCs.busy = false
				s.pairPCs.mu.Unlock()
				return
			}
			s.pairPCs.again = false
			s.pairPCs.mu.Unlock()
		}
	}()
}

// readPairPlaces reads each bound pair's computers there; one not reached keeps what was read.
func (s *Server) readPairPlaces() {
	next := map[[2]string]pairPlacesOf{}
	s.pairPCs.mu.Lock()
	was := s.pairPCs.of
	s.pairPCs.mu.Unlock()
	for _, b := range s.bindRows() {
		if b.State != store.BindBound {
			continue
		}
		key := [2]string{b.Here, b.Peer}
		_, here, _ := ident.Login(b.Here)
		o := s.webWho(here, s.loginName(b.Here))
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		var apps api.Apps
		err := s.nodeGet(ctx, caller{Identity: o}, b.Peer, "/v1/internal/apps", &apps)
		cancel()
		if err != nil {
			if k, ok := was[key]; ok {
				next[key] = k
			}
			continue
		}
		next[key] = pairPlacesOf{peer: b.Peer, node: cmp.Or(apps.OwnName, s.nodeName(b.Peer)), computers: computersOf(apps)}
	}
	s.pairPCs.mu.Lock()
	s.pairPCs.of = next
	s.pairPCs.mu.Unlock()
}

// bindDrops: what tells the pairs ended here (dropsSoon) runs one at a time.
type bindDrops struct {
	mu          sync.Mutex
	busy, again bool
}

// bindLooks is PUT internal/binds/looks: whose name and face the caller's pair shows, on both.
func (s *Server) bindLooks(w http.ResponseWriter, r *http.Request) {
	c := callerOf(r)
	var req api.BindLooks
	if !webPerson(c) {
		s.forbid(w, r, &access.Denied{What: "setting a bound pair's name and face", Need: access.NeedPerson, Rule: "a person of this Iridium sets their own pair's"})
		return
	}
	if !readJSON(w, r, &req) {
		return
	}
	peer, login, _ := ident.Login(req.There)
	b, ok := s.bindRow(c.ID(), peer)
	if !ok || b.There != req.There || b.State != store.BindBound {
		refuse(w, fault.NoSuchBind, "no such pair")
		return
	}
	name, face, hub := cmp.Or(req.NameNode, b.NameNode), cmp.Or(req.FaceNode, b.FaceNode), cmp.Or(req.GitHubNode, b.GitHubNode)
	for _, n := range []string{name, face, cmp.Or(hub, s.self)} {
		if n != s.self && n != peer {
			refuse(w, fault.BadNode, "a node of the pair only")
			return
		}
	}
	if err := s.tellPeer(r.Context(), c, peer, api.PeerBind{Op: "looks", From: c.Login, To: login, NameNode: name, FaceNode: face, GitHubNode: hub}); err != nil {
		s.bindFault(w, r, err)
		return
	}
	if _, err := s.st.SetBindLooks(b.Here, b.There, name, face, hub); err != nil {
		s.error(w, r, err)
		return
	}
	s.bindsChanged(b.Here, b.There)
	reply(w, http.StatusOK, s.bindView(store.Bind{Here: b.Here, Peer: b.Peer, There: b.There, State: b.State, NameNode: name, FaceNode: face, GitHubNode: hub}))
}

// pairGitHubs are the GitHub accounts of b's two logins, the other's asked at its node. One of an
// Iridium that does not tell it before they are bound (from before it could) is not known: none.
func (s *Server) pairGitHubs(ctx context.Context, b store.Bind) (api.BindGitHub, error) {
	var out api.BindGitHub
	g, _, ok, err := s.st.GitHubToken(b.Here)
	if err != nil {
		return out, err
	}
	if ok {
		out.Here = &api.GitHubBinding{Member: b.Here, Name: s.loginName(b.Here), Login: g.Login, ID: g.ID, Avatar: g.Avatar, At: g.At}
	}
	_, login, _ := ident.Login(b.There)
	p, ok, err := s.peerGitHubLookup(ctx, b.Peer, login, false)
	if errors.Is(err, errPeerNoGitHub) {
		return out, nil
	}
	if err != nil {
		return out, s.nodeDown(b.Peer)
	}
	if ok {
		out.There = &api.GitHubBinding{Member: b.There, Name: s.loginName(b.There), Login: p.Login, ID: p.ID, Avatar: p.Avatar, At: p.At, Node: s.nodeName(b.Peer)}
	}
	return out, nil
}

// bindGitHubs is GET internal/binds/github?there=.
func (s *Server) bindGitHubs(w http.ResponseWriter, r *http.Request) {
	c := callerOf(r)
	if !webPerson(c) {
		s.forbid(w, r, &access.Denied{What: "reading a bound pair's GitHub accounts", Need: access.NeedPerson, Rule: "a person of this Iridium reads their own pair's"})
		return
	}
	there := r.URL.Query().Get("there")
	peer, _, _ := ident.Login(there)
	b, ok := s.bindRow(c.ID(), peer)
	if !ok || b.There != there || b.State != store.BindAsked && b.State != store.BindBound {
		refuse(w, fault.NoSuchBind, "no such pair")
		return
	}
	out, err := s.pairGitHubs(r.Context(), b)
	if err != nil {
		s.bindFault(w, r, err)
		return
	}
	reply(w, http.StatusOK, out)
}

// answerBind answers the link_bind need id ("bind:<node>:<login>" of the login there) as c, the login asked.
func (s *Server) answerBind(w http.ResponseWriter, r *http.Request, c caller, id string, a api.NeedAnswer) {
	allow := a.Allow
	there := strings.Replace(strings.TrimPrefix(id, "bind:"), ":", "/", 1)
	peer, login, _ := ident.Login(there)
	b, ok := s.bindRow(c.ID(), peer)
	if !webPerson(c) || !ok || b.There != there || b.State != store.BindAsked {
		refuse(w, fault.NoSuchNeed, "no such need waiting")
		return
	}
	st := api.NeedState{ID: id, Kind: api.NeedLinkBind, Name: s.loginName(there), State: "denied"}
	op := "no"
	if allow {
		op = "yes"
		if b.GitHubNode = a.GitHubNode; b.GitHubNode != "" && b.GitHubNode != s.self && b.GitHubNode != peer {
			refuse(w, fault.BadNode, "a node of the pair only")
			return
		}
		if b.GitHubNode == "" {
			if g, err := s.pairGitHubs(r.Context(), b); err != nil {
				s.bindFault(w, r, err)
				return
			} else if g.Here != nil && g.There != nil && g.Here.ID != g.There.ID {
				refuse(w, fault.GitHubChoice, "@"+g.Here.Login+" here, @"+g.There.Login+" there: choose one (githubNode)")
				return
			}
		}
	}
	err := s.tellPeer(r.Context(), c, peer, api.PeerBind{Op: op, From: c.Login, To: login, GitHubNode: b.GitHubNode})
	switch {
	case allow && err != nil:
		st.State, st.Error = "failed", err.Error()
	case allow:
		b.State, b.Ask, b.At = store.BindBound, "", 0
		if err = s.st.PutBind(b); err != nil {
			st.State, st.Error = "failed", err.Error()
		} else {
			st.State = "allowed"
		}
	case err != nil:
		// Not told there: as it is next reached.
		err = s.st.EndBind(b.Here, b.There)
	default:
		_, err = s.st.DropBind(b.Here, b.There)
	}
	s.logf("server: %s answered %s's bind: %s", c.ID(), there, st.State)
	s.bindsChanged(b.Here, b.There)
	reply(w, http.StatusOK, api.NeedReply{NeedState: st})
}

// peerBind is POST internal/link/binds: a linked node tells this one of a pair (api.PeerBind).
func (s *Server) peerBind(w http.ResponseWriter, r *http.Request) {
	c := callerOf(r)
	info, ok := s.gate().Endpoint(c.App)
	if c.byAgent() || c.Host() || c.Web() || c.App == "" || c.App == s.self || !ok || !isNode(info) {
		s.forbid(w, r, errLinkToken)
		return
	}
	var m api.PeerBind
	if !readJSON(w, r, &m) {
		return
	}
	peer := c.App
	there := ident.PersonOf(peer, m.From)
	here := s.personID(m.To)
	if !ident.IsPerson(there) || !ident.IsPerson(here) || strings.Contains(m.From+m.To, "/") {
		refuse(w, fault.BadLogin, "bad login")
		return
	}
	b, had := s.bindRow(here, peer)
	had = had && b.There == there
	var err error
	switch m.Op {
	case "ask":
		if _, found, e := s.st.Login(s.self, m.To); e != nil || !found {
			refuse(w, fault.NoSuchLogin.At(http.StatusNotFound), "no such person here")
			return
		}
		raw, _ := json.Marshal(m)
		err = s.st.PutBind(store.Bind{Here: here, Peer: peer, There: there, State: store.BindAsked, NameNode: peer, FaceNode: peer, Ask: string(raw)})
	case "yes":
		if !had || b.State != store.BindSent {
			refuse(w, fault.NoSuchBind, "not asked")
			return
		}
		if m.GitHubNode != "" && m.GitHubNode != s.self && m.GitHubNode != peer {
			refuse(w, fault.BadNode, "a node of the pair only")
			return
		}
		b.State, b.At, b.GitHubNode = store.BindBound, 0, m.GitHubNode
		err = s.st.PutBind(b)
	case "no", "drop":
		if had {
			_, err = s.st.DropBind(here, there)
		}
	case "at", "read":
		if !had || b.State != store.BindBound || m.Channel == "" || m.Seq <= 0 {
			refuse(w, fault.NoSuchBind, "not bound")
			return
		}
		if m.Op == "at" {
			err = s.st.AddChannelAt(m.Channel, here, m.Seq, m.Everyone)
		} else {
			_, err = s.st.ClearChannelAts(m.Channel, here, m.Seq)
		}
		if err == nil {
			s.atsChanged()
			reply(w, http.StatusOK, struct{}{})
			return
		}
	case "places":
		// The pair's computers there came or went: read them again (pairPlaces), not waited on.
		if !had || b.State != store.BindBound {
			refuse(w, fault.NoSuchBind, "not bound")
			return
		}
		s.pairPlacesSoon()
		reply(w, http.StatusOK, struct{}{})
		return
	case "looks":
		for _, n := range []string{m.NameNode, m.FaceNode, cmp.Or(m.GitHubNode, s.self)} {
			if n != s.self && n != peer {
				refuse(w, fault.BadNode, "a node of the pair only")
				return
			}
		}
		if !had || b.State != store.BindBound {
			refuse(w, fault.NoSuchBind, "not bound")
			return
		}
		_, err = s.st.SetBindLooks(here, there, m.NameNode, m.FaceNode, cmp.Or(m.GitHubNode, b.GitHubNode))
	default:
		refuse(w, fault.BadOp, "bad op")
		return
	}
	if err != nil {
		s.bindFault(w, r, err)
		return
	}
	s.logf("server: %s tells %s of %s: %s", peer, here, there, m.Op)
	s.bindsChanged(here, there)
	reply(w, http.StatusOK, struct{}{})
}

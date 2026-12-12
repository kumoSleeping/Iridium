package server

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"github.com/kumoSleeping/iridium/internal/access"
	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/gate"
	"github.com/kumoSleeping/iridium/internal/ident"
	serverlink "github.com/kumoSleeping/iridium/internal/link"
	"github.com/kumoSleeping/iridium/internal/sessions"
	"github.com/kumoSleeping/iridium/internal/store"
)

func (s *Server) linkRights(c caller) store.Access {
	l, p, ok := s.turnLink(c)
	if !ok || !l.On {
		return store.Access{}
	}
	if strings.HasPrefix(p.Login, ident.AgentPrefix) {
		if node, login, ok := ident.Login(c.linkFor); ok && node == l.App {
			p.Login = login
		} else {
			p.Login = gate.HostID
		}
	}
	return s.linkGrant(l, p.Identity, !c.limited)
}

func (s *Server) linkGrant(l serverlink.Link, id gate.Identity, wildcard bool) store.Access {
	if !l.On || !id.Node || id.App != l.App || !ident.IsPerson(id.ID()) {
		return store.Access{}
	}
	if l.Master == id.ID() {
		return store.Access{Admin: true, Bash: true}
	}
	m, err := s.st.AccessList("link:" + l.ID)
	if err != nil {
		return store.Access{}
	}
	if a, ok := m.Users[id.ID()]; ok {
		return a
	}
	if wildcard {
		return m.Users[ident.People(id.App)]
	}
	return store.Access{}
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
	if a.Master != "" && a.Master == c.ID() {
		return store.Access{Bash: true, Admin: true}, true
	}
	var wildcard store.Access
	for _, u := range a.Users {
		g := store.Access{Admin: u.Admin, Bash: u.Bash, Guilds: u.Guilds}
		if u.Who == c.ID() {
			return g, true
		}
		if u.Who == ident.People(s.self) && s.nonGuest(c) {
			wildcard = g
		}
	}
	return wildcard, true
}

func (s *Server) linkAccess(l serverlink.Link) (api.LinkAccess, error) {
	a, err := s.st.AccessList("link:" + l.ID)
	if err != nil {
		return api.LinkAccess{}, err
	}
	out := api.LinkAccess{On: l.On, Master: l.Master, All: l.All, Groups: l.Groups, Users: []api.MachineMember{}}
	for who, g := range a.Users {
		out.Users = append(out.Users, accessMember(who, g))
	}
	slices.SortFunc(out.Users, func(a, b api.MachineMember) int { return strings.Compare(a.Who, b.Who) })
	return out, nil
}
func (s *Server) getLinkAccess(w http.ResponseWriter, r *http.Request) {
	c := callerOf(r)
	l, ok := s.linkOf(c)
	if !ok || !s.ownLinkToken(c) {
		forbid(w, access.ErrManage)
		return
	}
	out, err := s.linkAccess(l)
	if err != nil {
		s.error(w, err)
		return
	}
	reply(w, 200, out)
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
}

// Push the same snapshot on the private sessions connection, outside the public watch keys.
func (p linkPeer) WatchAccess(ctx context.Context, c sessions.Conn) {
	id := p.l.ID
	sub := p.s.linkFeed.Subscribe([]string{id})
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
	return id.ID(), !s.nonGuestID(id)
}

func (p linkPeer) CheckCall(m sessions.Msg) error {
	l := p.now()
	if !l.On {
		return access.ErrManage
	}
	switch m.M {
	case "SendAs", "Answer", "AnswerCard", "State", "Where", "AskKind", "InTurn", "RunsItself", "IsCommand":
		return nil
	}
	if m.Who == "" {
		// A peer predating login-aware calls acts under the migrated wildcard.
		a, err := p.s.st.AccessList("link:" + l.ID)
		if err != nil {
			return err
		}
		if !m.Limited && a.Users[l.App+"/*"].Bash {
			return nil
		}
	} else if node, login, ok := ident.Login(m.Who); ok && node == l.App {
		if p.s.linkGrant(l, gate.Identity{Node: true, App: node, Login: login, Self: p.s.self}, !m.Limited).Bash {
			return nil
		}
	}
	return access.ErrManage
}

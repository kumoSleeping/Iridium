package server

import (
	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/gate"
	"github.com/kumoSleeping/iridium/internal/store"
	"slices"
	"testing"
	"time"
)

func TestUpgradeLinkAccess(t *testing.T) {
	w := newAccessWorldAs(t, true)
	s := w.l.s
	if err := s.st.DropAccess("link:peerlink"); err != nil {
		t.Fatal(err)
	}
	off := false
	if err := s.links.SetScope("peerlink", api.ServerLinkPatch{On: &off}); err != nil {
		t.Fatal(err)
	}
	if err := s.upgradeLinkAccess(); err != nil {
		t.Fatal(err)
	}
	l, ok := s.links.Get("peerlink")
	if !ok || !l.On || l.Master != "" || !l.Shares(w.groupA) {
		t.Fatal("old group lost")
	}
	a, err := s.st.AccessList("link:peerlink")
	if err != nil || len(a.Users) != 1 || !a.Users[w.peer.App.ID+"/*"].Bash {
		t.Fatalf("old grants: %v, %v", a, err)
	}
}

func TestLinkScopeChanges(t *testing.T) {
	a, b := start(t), start(t)
	rm, _ := pairBoth(t, a, b)
	guest := b.addGuest("limited")
	ctx := gate.NewContext(t.Context(), b.s.webWho(guest, "limited"))
	if _, err := rm.Choices(ctx, "claude"); err == nil {
		t.Fatal("restricted login used wildcard")
	}

	id, ok := a.s.links.Of(b.s.self)
	if !ok {
		t.Fatal("no Link")
	}
	l, ok := b.s.links.ByApp(a.s.self)
	if !ok {
		t.Fatal("no reverse transport")
	}
	get := func() api.LinkAccess {
		var out api.LinkAccess
		if code := a.asLogin(l.Token, "", "GET", "/v1/internal/link/access", nil, &out); code != 200 {
			t.Fatalf("access: %d", code)
		}
		return out
	}
	who := b.s.personID(b.s.meID())
	user := gate.Identity{Self: a.s.self, Node: true, App: b.s.self, Login: b.s.meID()}
	if snap := get(); !snap.On || snap.Master != "" || !slices.ContainsFunc(snap.Users, func(x api.MachineMember) bool { return x.Who == b.s.self+"/*" && x.Bash }) {
		t.Fatal("missing migrated grant")
	}
	all := true
	a.want(200, "socket", "PATCH", "/v1/internal/serverlinks/"+id, api.ServerLinkPatch{All: &all}, nil)
	g, err := a.s.st.CreateWorkspace("later", a.work+"/new")
	if err != nil {
		t.Fatal(err)
	}
	if lk, _ := a.s.links.Get(id); !lk.Shares(g) || len(lk.Groups) != 0 {
		t.Fatal("new workspace excluded")
	}
	a.want(200, "socket", "PUT", "/v1/internal/machines/link:"+id+"/master", api.SetMaster{Who: who}, nil)
	if err := a.s.st.DropAccess("link:" + id); err != nil {
		t.Fatal(err)
	}
	cli := gate.HostIdentity
	cli.Login = b.s.meID()
	if _, err := rm.Choices(gate.NewContext(t.Context(), cli), "claude"); err != nil {
		t.Fatalf("signed-in CLI: %v", err)
	}
	if err := a.s.st.ChangeAccess("link:"+id, b.s.self+"/*", "", &store.Access{Bash: true}); err != nil {
		t.Fatal(err)
	}
	for _, on := range []bool{false, true} {
		a.want(200, "socket", "PATCH", "/v1/internal/serverlinks/"+id, api.ServerLinkPatch{On: &on}, nil)
		if snap := get(); snap.On != on || snap.Master != who || !snap.All || len(snap.Users) != 1 {
			t.Fatal("switch discarded state")
		}
		if a.s.can(user, "link:"+id).Bash != on {
			t.Fatal("switch ignored")
		}
		for until := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			if v, ok := b.s.receivedAccess.Load(a.s.self); ok {
				got := v.(api.LinkAccess)
				if got.Master == who && got.All && got.On == on {
					break
				}
			}
			if time.Now().After(until) {
				t.Fatalf("access push on=%v", on)
			}
		}
	}
}

package server

import (
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
)

func TestHostRoster(t *testing.T) {
	l := start(t)
	master := l.addPanel("master")
	admin := l.addGuest("admin")
	member := l.addGuest("member")
	other := l.addGuest("other")
	id := l.s.personID
	group, err := l.s.st.CreateWorkspace("one", l.work+"/one")
	if err != nil {
		t.Fatal(err)
	}
	second, err := l.s.st.CreateWorkspace("two", l.work+"/two")
	if err != nil {
		t.Fatal(err)
	}
	const prefix = "/v1/internal/machines/host/"
	grant := func(login string) string { return grantPath("host", id(login)) }
	call := func(login, method, path string, body, out any, want int) {
		t.Helper()
		if code := l.asLogin(l.s.webToken, login, method, path, body, out); code != want {
			t.Fatalf("%s %s by %s: %d, want %d", method, path, login, code, want)
		}
	}
	set := api.SetMaster{Who: id(master)}
	call(master, "PUT", prefix+"master", set, nil, 403)
	l.want(200, "socket", "PUT", prefix+"master", set, nil)
	var me api.Me
	call(master, "GET", "/v1/internal/me", nil, &me, 200)
	if !me.Master || !me.Bash || !me.Admin {
		t.Fatal("Master lacks host access")
	}
	call(master, "PUT", grant(master), api.MachineGrant{}, nil, 403)
	call(master, "PUT", grant(other), api.MachineGrant{Guilds: []int64{second + 100}}, nil, 400)
	call(admin, "PUT", grant(other), api.MachineGrant{}, nil, 403)
	call(master, "PUT", grant(admin), api.MachineGrant{Admin: true, Guilds: []int64{group}}, nil, 200)
	call(admin, "PUT", grant(other), api.MachineGrant{Admin: true}, nil, 403)
	call(admin, "PUT", grant(other), api.MachineGrant{Bash: true}, nil, 403)
	call(admin, "PUT", grant(other), api.MachineGrant{Guilds: []int64{second}}, nil, 403)
	call(admin, "PUT", grant(member), api.MachineGrant{Guilds: []int64{group, group}}, nil, 200)
	var list api.MachineAccess
	list = api.MachineAccess{}
	call(member, "GET", prefix+"access", nil, &list, 200)
	if list.Master != "" || len(list.Users) != 1 || list.Users[0].Who != id(member) || !slices.Equal(list.Users[0].Guilds, []int64{group}) {
		t.Fatalf("own grant: %+v", list)
	}
	call(member, "DELETE", grant(member), nil, nil, 403)
	call(admin, "DELETE", grant(admin), nil, nil, 403)
	call(admin, "DELETE", grant(master), nil, nil, 403)
	call(admin, "GET", prefix+"access", nil, &list, 200)
	listed := func(login string) bool {
		return slices.ContainsFunc(list.Users, func(u api.MachineMember) bool { return u.Who == id(login) })
	}
	if list.Master != id(master) || !listed(member) || !listed(admin) || listed(master) {
		t.Fatalf("admin list: %+v", list)
	}
	call(master, "PUT", grant(member), api.MachineGrant{Bash: true, Guilds: []int64{group}}, nil, 200)
	me = api.Me{}
	call(member, "GET", "/v1/internal/me", nil, &me, 200)
	if !me.Bash || me.Admin || len(me.Guilds) != 0 {
		t.Fatalf("bash login: %+v", me)
	}
	list = api.MachineAccess{}
	call(member, "GET", prefix+"access", nil, &list, 200)
	if len(list.Users) != 1 || len(list.Users[0].Guilds) != 0 {
		t.Fatalf("redundant groups: %+v", list)
	}
	call(master, "DELETE", grant(member), nil, nil, 200)
	call(member, "GET", prefix+"access", nil, nil, 403)
	l.want(200, "socket", "PUT", prefix+"master", api.SetMaster{Who: id(admin)}, nil)
	call(admin, "GET", prefix+"access", nil, &list, 200)
	if list.Master != id(admin) || listed(admin) || listed(master) || listed(member) {
		t.Fatalf("new Master still listed: %+v", list)
	}
	call(master, "PUT", grant(other), api.MachineGrant{Bash: true}, nil, 403)
}

func TestLinkRoster(t *testing.T) {
	a, b := start(t), start(t)
	pairBoth(t, a, b)
	link, ok := a.s.links.Of(b.s.self)
	if !ok {
		t.Fatal("missing Link")
	}
	master := b.addGuest("receiver")
	reader := b.addGuest("reader")
	localAdmin := b.addPanel("localAdmin")
	key := a.s.self + "/link"
	base := "/v1/internal/machines/" + url.PathEscape(key)
	path := grantPath(key, b.s.personID(reader))
	grant := api.MachineGrant{Bash: true}
	call := func(login, method, path string, body, out any, want int) {
		t.Helper()
		if code := b.asLogin(b.s.webToken, login, method, path, body, out); code != want {
			t.Fatalf("%s %s by %s: %d, want %d", method, path, login, code, want)
		}
	}
	designate := "/v1/internal/machines/link:" + link + "/master"
	a.want(422, "socket", "PUT", designate, api.SetMaster{Who: a.s.personID(master)}, nil)
	for _, invalid := range []string{"agent:session", "claude"} {
		a.want(422, "socket", "PUT", designate, api.SetMaster{Who: b.s.self + "/" + invalid}, nil)
	}
	a.want(200, "socket", "PUT", designate, api.SetMaster{Who: b.s.personID(master)}, nil)
	call(localAdmin, "PUT", base+"/master", api.SetMaster{Who: b.s.personID(localAdmin)}, nil, 403)
	call(localAdmin, "PUT", path, grant, nil, 403)
	call(master, "PUT", grantPath(key, b.s.personID(localAdmin)), api.MachineGrant{Admin: true}, nil, 200)
	call(localAdmin, "PUT", path, grant, nil, 403)
	call(localAdmin, "DELETE", grantPath(key, b.s.personID(localAdmin)), nil, nil, 403)
	call(master, "DELETE", grantPath(key, b.s.personID(localAdmin)), nil, nil, 200)
	call(master, "PUT", grantPath(key, a.s.personID(reader)), grant, nil, 422)
	group, err := a.s.st.CreateWorkspace("limited", a.work+"/limited")
	if err != nil {
		t.Fatal(err)
	}
	specific := api.MachineGrant{Guilds: []int64{group}}
	call(master, "PUT", path, specific, nil, 403)
	if err := a.s.links.SetGroups(link, []int64{group}); err != nil {
		t.Fatal(err)
	}
	call(master, "PUT", path, specific, nil, 200)
	// The settings window receives the scope with the connection list. A
	// group member sees their own grant and no machine actions or other users.
	waitApp := func(login string, test func(api.App) bool) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); ; time.Sleep(25 * time.Millisecond) {
			var apps api.Apps
			call(login, "GET", "/v1/internal/apps", nil, &apps, 200)
			if slices.ContainsFunc(apps.Apps, func(x api.App) bool { return x.ID == a.s.self && test(x) }) {
				return
			}
			if time.Now().After(end) {
				t.Fatalf("no matching incoming view for %s", login)
			}
		}
	}
	waitApp(reader, func(app api.App) bool {
		r := app.Received
		return app.LinkGrant != nil && !app.LinkGrant.Bash && slices.Equal(app.LinkGrant.Guilds, []int64{group}) && !app.Far && len(app.Shares) == 0 && r != nil && r.Master == "" && len(r.Users) == 1 && r.Users[0].Who == b.s.personID(reader) && len(r.Folders) == 1 && r.Folders[0].ID == group
	})
	waitApp(master, func(app api.App) bool {
		return app.LinkGrant != nil && app.LinkGrant.Admin && app.LinkGrant.Bash && app.Received != nil && app.Received.Master == b.s.personID(master) && len(app.Received.Users) == 2 && app.Far
	})
	call(master, "PUT", path, grant, nil, 200)
	call(master, "PUT", grantPath(key, b.s.self+"/*"), specific, nil, 200)
	waitApp(localAdmin, func(app api.App) bool {
		return app.LinkGrant != nil && !app.LinkGrant.Bash && slices.Equal(app.LinkGrant.Guilds, []int64{group})
	})
	call(master, "PUT", grantPath(key, b.s.self+"/*"), grant, nil, 200)
	var list api.MachineAccess
	call(master, "GET", base+"/access", nil, &list, 200)
	if list.Master != b.s.personID(master) || len(list.Users) != 2 {
		t.Fatalf("Link roster: %+v", list)
	}
	call(reader, "GET", base+"/access", nil, &list, 200)
	if len(list.Users) != 1 || !list.Users[0].Bash || list.Users[0].Who != b.s.personID(reader) {
		t.Fatalf("reader: %+v", list)
	}
	call(master, "DELETE", path, nil, nil, 200)
	call(reader, "GET", base+"/access", nil, nil, 403)
	a.want(403, "socket", "PUT", grantPath("link:"+link, b.s.personID(reader)), grant, nil)
	// The peer can never relay this request through a second Link.
	peer, ok := a.s.links.Get(link)
	if !ok {
		t.Fatal("missing connection")
	}
	if code := b.asLogin(peer.Token, reader, "GET", base+"/access", nil, nil); code != 403 {
		t.Fatalf("forwarding one more hop: %d", code)
	}
}

func TestInviteGrantCeiling(t *testing.T) {
	l := start(t)
	l.want(200, "socket", "PUT", "/v1/internal/public", api.SetPublic{Origin: "https://ir.example.com"}, nil)
	m := l.addGuest("keeper")
	d := l.addPanel("admin")
	l.want(200, "socket", "PUT", "/v1/internal/machines/host/master", api.SetMaster{Who: "keeper"}, nil)
	var invite api.Invite
	issue := func(login string, grant api.NewInvite, want int) {
		t.Helper()
		if code := l.asLogin(l.s.webToken, login, "POST", "/v1/internal/invites", grant, &invite); code != want {
			t.Fatalf("invite by %s: %d, want %d", login, code, want)
		}
	}
	issue(d, api.NewInvite{Admin: true}, 403)
	issue(m, api.NewInvite{Bash: true, Guilds: []int64{1}}, 400)
	issue(m, api.NewInvite{Name: "alice", Admin: true}, 200)
	b := enter(l, invite.URL)
	var me api.Me
	if code := b.do("GET", "/v1/internal/me", nil, &me); code != 200 || !me.Admin || me.Bash || me.Master {
		t.Fatalf("admin-only invite: %d admin=%v bash=%v master=%v", code, me.Admin, me.Bash, me.Master)
	}
	issue(me.Login, api.NewInvite{Bash: true}, 403)
	pending := l.s.asks.add(api.NeedInvite, "delegation", "agent", "")
	path := "/v1/internal/needs/" + pending.ID
	if code := b.do("POST", path, api.NeedAnswer{Allow: true, Bash: true}, nil); code != 403 {
		t.Fatalf("excess delegation: %d", code)
	}
	if code := b.do("POST", path, api.NeedAnswer{}, nil); code != 200 {
		t.Fatalf("unauthorized answer consumed the request: %d", code)
	}
}

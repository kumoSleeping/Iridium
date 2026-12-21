package server

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/gate"
	"github.com/kumoSleeping/iridium/internal/store"
)

// A person of A asks B's to be bound (docs/link.md "账号绑定"): B's login alone has the ask in its
// 请求, confirms it, and both nodes keep the pair; the looks set at one are the other's too; one
// side unbinds it on both.
func TestBindPair(t *testing.T) {
	a, b := start(t), start(t)
	pairBoth(t, a, b)
	aMe, bMe := a.s.personID(a.s.meID()), b.s.personID(b.s.meID())
	a.want(200, "web", "POST", "/v1/internal/binds", api.NewBind{There: bMe}, nil)
	if r, ok := a.s.bindRow(aMe, b.s.self); !ok || r.State != store.BindSent || r.There != bMe {
		t.Fatalf("A's ask: %+v", r)
	}
	// A names B's login by its ID in the changes it sends (it has not seen it: loginName); B
	// shows its name.
	row, ok := b.s.bindRow(bMe, a.s.self)
	if !ok {
		t.Fatal("no ask at B")
	}
	var ask api.PeerBind
	json.Unmarshal([]byte(row.Ask), &ask)
	ask.Changes = append(ask.Changes, api.BindChange{Node: "A", Who: b.s.meID(), From: "user", To: "admin"})
	raw, _ := json.Marshal(ask)
	row.Ask = string(raw)
	if err := b.s.st.PutBind(row); err != nil {
		t.Fatal(err)
	}
	var needs api.Needs
	b.want(200, "web", "GET", "/v1/internal/needs", nil, &needs)
	i := slices.IndexFunc(needs.Pending, func(n api.Need) bool { return n.Kind == api.NeedLinkBind })
	if i < 0 || needs.Pending[i].Bind == nil || needs.Pending[i].Bind.There != aMe || needs.Pending[i].Bind.Here != bMe {
		t.Fatalf("B's needs: %+v", needs.Pending)
	}
	if ch := needs.Pending[i].Bind.Changes; !slices.ContainsFunc(ch, func(x api.BindChange) bool { return x.Who == b.s.loginName(bMe) }) ||
		slices.ContainsFunc(ch, func(x api.BindChange) bool { return x.Who == b.s.meID() }) {
		t.Errorf("B's login in the changes: %+v", ch)
	}
	// Not another login's to see or answer.
	if b.s.mayHandleNeed(caller{Identity: b.s.webWho(b.addGuest("other"), "other")}, needs.Pending[i]) {
		t.Fatal("another login may answer the ask")
	}
	b.want(200, "web", "POST", "/v1/internal/needs/"+needs.Pending[i].ID, api.NeedAnswer{Allow: true}, nil)
	for _, l := range []*live{a, b} {
		if p, ok := l.s.boundOf(aMe); !ok || p.Here != l.s.oneID(bMe) || !l.s.samePerson(aMe, bMe) {
			t.Fatalf("%s: not bound: %+v", l.s.self, p)
		}
		// The page's stream carries the pairs.
		if carried, ignored := l.s.stateKeys(caller{Identity: l.s.webWho(l.s.meID(), meName)}, []string{bindsKey}); len(carried) != 1 || len(ignored) != 0 {
			t.Fatalf("%s: binds not carried: %v", l.s.self, ignored)
		}
	}
	// One name, one face: A's by default (the asker's), then B's as set at A.
	pa, _ := a.s.personProfile(bMe)
	if own, _ := a.s.ownProfile(aMe); pa.Name != own.Name {
		t.Fatalf("A shows %q for B's login, not A's %q", pa.Name, own.Name)
	}
	// B's computer of its login: A's turns of the pair have it, as last read (no network at a
	// turn's start).
	pc, _, err := b.s.gate().CreateApp("box", api.TypeComputer)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.s.gate().SetOwner(pc.ID, b.s.meID()); err != nil {
		t.Fatal(err)
	}
	// Use the same serialized refresh as the running server. Calling the
	// reader directly could race the refresh started by binding.
	waitPlaces := func(want int) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			a.s.pairPCs.mu.Lock()
			n := len(a.s.pairPCs.of[[2]string{aMe, b.s.self}].computers)
			a.s.pairPCs.mu.Unlock()
			if n == want {
				return
			}
			if time.Now().After(end) {
				t.Fatalf("A's pair computers: got %d, want %d", n, want)
			}
		}
	}
	a.s.pairPlacesSoon()
	waitPlaces(1)
	o := a.s.webWho(a.s.meID(), meName)
	got := a.s.pairComputers(o)
	if len(got) != 1 || got[0].Name != "box@"+a.s.nodeName(b.s.self) {
		t.Fatalf("A's turn of the pair: %+v", got)
	}
	// ir sh at it from A: asked at B as A's login, B's to decide (it lets the pair's owner in:
	// box has no executor, not connected there), not refused at A as another's computer.
	var e struct{ Code, Message string }
	a.do("web", "POST", "/v1/internal/terms/run", api.TermRun{Computer: got[0].Name, Line: "true"}, &e)
	if e.Code != "offline" || !strings.Contains(e.Message, "box") {
		t.Fatalf("ir sh at the pair's computer: %+v", e)
	}
	// A computer of B's login coming (WatchMachines): B tells A, which reads them again, no turn
	// asking (pairComputers would read again itself).
	pc2, _, err := b.s.gate().CreateApp("box2", api.TypeComputer)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.s.gate().SetOwner(pc2.ID, b.s.meID()); err != nil {
		t.Fatal(err)
	}
	b.s.placesChanged(pc2.ID)
	waitPlaces(2)
	// Named at A: marked at B too, by A's channel as B keys it; read at A, the mark goes.
	a.s.tellPair(aMe, "ch1", api.PeerBind{Op: "at", Seq: 3})
	key := a.s.self + "/ch1"
	marked := func(want bool) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			if _, ok := b.s.marksOf(bMe)[key]; ok == want {
				return
			}
			if time.Now().After(end) {
				t.Fatalf("B's mark of %s: want %v, %+v", key, want, b.s.marksOf(bMe))
			}
		}
	}
	marked(true)
	a.s.tellPair(aMe, "ch1", api.PeerBind{Op: "read", Seq: 3})
	marked(false)
	a.want(200, "web", "PUT", "/v1/internal/binds/looks", api.BindLooks{There: bMe, NameNode: b.s.self}, nil)
	if p, _ := b.s.boundOf(bMe); p.NameNode != b.s.self || p.FaceNode != a.s.self {
		t.Fatalf("B's looks: %+v", p)
	}
	b.want(204, "web", "DELETE", "/v1/internal/binds?there="+aMe, nil, nil)
	if _, ok := b.s.boundOf(aMe); ok {
		t.Fatal("B: still bound")
	}
	// A is told off the request's way.
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		_, bound := a.s.boundOf(aMe)
		_, kept := b.s.bindRow(bMe, a.s.self)
		if !bound && !kept {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("A still bound %v, B's drop kept %v", bound, kept)
		}
	}
}

// The pair has on each machine the higher grant of its two logins': the host's to the login
// here, the Link's to the login there (the Master's as Admin[Bash]); unbound, each its own again.
func TestBindGrants(t *testing.T) {
	a, b := start(t), start(t)
	pairBoth(t, a, b)
	lid, ok := a.s.links.Of(b.s.self)
	if !ok {
		t.Fatal("no Link")
	}
	own, err := a.s.st.AddWorkspace("own", a.work+"/own")
	if err != nil {
		t.Fatal(err)
	}
	shared, err := a.s.st.AddWorkspace("shared", a.work+"/shared")
	if err != nil {
		t.Fatal(err)
	}
	l, _ := a.s.links.Get(lid)
	g := a.addGuest("Gina")
	if err := a.s.setHostAccess(g, store.Access{Guilds: []int64{own}}); err != nil {
		t.Fatal(err)
	}
	there := b.s.personID("h")
	remote := gate.Identity{Self: a.s.self, Node: true, App: b.s.self, Login: "h"}
	if err := a.s.st.ChangeAccess("link:"+lid, there, "", &store.Access{Guilds: []int64{shared}}); err != nil {
		t.Fatal(err)
	}
	if got := a.s.can(a.s.webWho(g, "Gina"), store.Host); got.All || got.Admin || !slices.Equal(got.Guilds, []int64{own}) {
		t.Fatalf("unbound User[Guild]: %+v", got)
	}
	bind := store.Bind{Here: a.s.personID(g), Peer: b.s.self, There: there, State: store.BindBound}
	if err := a.s.st.PutBind(bind); err != nil {
		t.Fatal(err)
	}
	// Bound to one the Link gives User: on the host, the Link's shared groups more, nothing else.
	if got := a.s.can(a.s.webWho(g, "Gina"), store.Host); got.All || got.Admin || got.Bash || !slices.Equal(got.Guilds, []int64{own, shared}) {
		t.Fatalf("bound User[Guild] on the host: %+v", got)
	}
	// Admin by the Link is no admin of the host.
	if err := a.s.st.ChangeAccess("link:"+lid, there, "", &store.Access{Admin: true, Guilds: []int64{shared}}); err != nil {
		t.Fatal(err)
	}
	if got := a.s.can(a.s.webWho(g, "Gina"), store.Host); got.All || got.Admin || got.Bash {
		t.Fatalf("bound to a Link admin, on the host: %+v", got)
	}
	// The Master bound: Admin[Bash] by the Link, its own row only User (the wildcard).
	if _, err := a.s.st.DropBind(bind.Here, bind.There); err != nil {
		t.Fatal(err)
	}
	other := b.s.personID("x")
	if got := a.s.linkGrant(l, gate.Identity{Self: a.s.self, Node: true, App: b.s.self, Login: "x"}, true); got.Admin {
		t.Fatalf("unbound wildcard: %+v", got)
	}
	if err := a.s.st.PutBind(store.Bind{Here: a.s.personID(a.s.meID()), Peer: b.s.self, There: other, State: store.BindBound}); err != nil {
		t.Fatal(err)
	}
	if got := a.s.linkGrant(l, gate.Identity{Self: a.s.self, Node: true, App: b.s.self, Login: "x"}, true); !got.Bash || !got.Admin {
		t.Fatalf("bound to the Master: %+v", got)
	}
	if got := a.s.linkGrant(l, remote, true); !got.Admin || !got.Bash {
		t.Fatalf("h's own row: %+v", got)
	}
	// The Master's computer here is its pair's too (a turn there uses it as here).
	pc, _, err := a.s.gate().CreateApp("box", api.TypeComputer)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.gate().SetOwner(pc.ID, a.s.meID()); err != nil {
		t.Fatal(err)
	}
	if got := a.s.can(gate.Identity{Self: a.s.self, Node: true, App: b.s.self, Login: "x"}, pc.ID); !got.Bash {
		t.Fatalf("the pair there on the computer here: %+v", got)
	}
	if got := a.s.can(remote, pc.ID); got.Bash || got.All {
		t.Fatalf("another there on the computer here: %+v", got)
	}
	// The Link off: nothing by it.
	off := false
	a.want(200, "socket", "PATCH", "/v1/internal/serverlinks/"+lid, api.ServerLinkPatch{On: &off}, nil)
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if l, _ := a.s.links.Get(lid); !l.On {
			if got := a.s.linkGrant(l, gate.Identity{Self: a.s.self, Node: true, App: b.s.self, Login: "x"}, true); got.All {
				t.Fatalf("Link off: %+v", got)
			}
			break
		}
		if time.Now().After(end) {
			t.Fatal("Link not off")
		}
	}
}

// Binding a local Master or Member to a peer login must NOT leak local folder groups (All/Guilds)
// or Harness onto the Link: which folders and Harnesses cross a Link come strictly from link:<id>.
func TestBindDoesNotLeakLocalGroupsOverLink(t *testing.T) {
	a, b := start(t), start(t)
	pairBoth(t, a, b)
	lid, ok := a.s.links.Of(b.s.self)
	if !ok {
		t.Fatal("no Link")
	}
	own, err := a.s.st.AddWorkspace("own", a.work+"/own")
	if err != nil {
		t.Fatal(err)
	}
	shared, err := a.s.st.AddWorkspace("shared", a.work+"/shared")
	if err != nil {
		t.Fatal(err)
	}
	// Replace every existing row on link:<lid> with explicit group-scoped rows (none with All=true).
	cur, err := a.s.st.AccessList("link:" + lid)
	if err != nil {
		t.Fatal(err)
	}
	for who := range cur.Users {
		if err := a.s.st.ChangeAccess("link:"+lid, who, "", nil); err != nil {
			t.Fatal(err)
		}
	}
	bMaster := b.s.personID(b.s.meID())
	bUnlisted := b.s.personID("unlisted")
	if err := a.s.st.ChangeAccess("link:"+lid, bMaster, "", &store.Access{Admin: true, Bash: true, Guilds: []int64{shared}, Harness: []string{"claude"}}); err != nil {
		t.Fatal(err)
	}
	// Bind local Master to bMaster (explicit row with only [shared]) and local Member to bUnlisted (no Link row).
	if err := a.s.st.PutBind(store.Bind{Here: a.s.personID(a.s.meID()), Peer: b.s.self, There: bMaster, State: store.BindBound}); err != nil {
		t.Fatal(err)
	}
	member := a.addGuest("Member")
	if err := a.s.setHostAccess(member, store.Access{Admin: true, Bash: true, All: true, Harness: []string{api.AllHarness}}); err != nil {
		t.Fatal(err)
	}
	if err := a.s.st.PutBind(store.Bind{Here: a.s.personID(member), Peer: b.s.self, There: bUnlisted, State: store.BindBound}); err != nil {
		t.Fatal(err)
	}

	l, _ := a.s.links.Get(lid)
	// Explicit bound Master keeps Admin+Bash, stays strictly within [shared] and [claude].
	gotMaster := a.s.linkGrant(l, gate.Identity{Self: a.s.self, Node: true, App: b.s.self, Login: b.s.meID()}, true)
	if !gotMaster.Admin || !gotMaster.Bash || gotMaster.All || !slices.Equal(gotMaster.Guilds, []int64{shared}) || !slices.Equal(gotMaster.Harness, []string{"claude"}) {
		t.Fatalf("bound Master explicit Link row: %+v", gotMaster)
	}
	// Unlisted bound Member gets Admin+Bash, leaks ZERO folders and ZERO harnesses.
	gotUnlisted := a.s.linkGrant(l, gate.Identity{Self: a.s.self, Node: true, App: b.s.self, Login: "unlisted"}, true)
	if !gotUnlisted.Admin || !gotUnlisted.Bash || gotUnlisted.All || len(gotUnlisted.Guilds) != 0 || len(gotUnlisted.Harness) != 0 {
		t.Fatalf("bound Member with no Link row: %+v", gotUnlisted)
	}
	// linkAccess & linkHasGroup must expose ONLY [shared], never [own] or All.
	snap, err := a.s.linkAccess(l)
	if err != nil {
		t.Fatal(err)
	}
	if snap.All || !slices.Equal(snap.Groups, []int64{shared}) || a.s.linkHasGroup(l, own) || !a.s.linkHasGroup(l, shared) {
		t.Fatalf("linkAccess leaked local folders: all=%v groups=%v own=%v shared=%v", snap.All, snap.Groups, a.s.linkHasGroup(l, own), a.s.linkHasGroup(l, shared))
	}
	// On the receiver side, receivedGrant must NOT inflate the bound unlisted Admin row to All=true.
	b.s.receivedAccess.Store(a.s.self, snap)
	rg, ok := b.s.receivedGrant(caller{Identity: b.s.webWho("unlisted", "Unlisted")}, a.s.self)
	if !ok || rg.All || len(rg.Guilds) != 0 {
		t.Fatalf("receiver inflated bound unlisted admin grant: ok=%v grant=%+v", ok, rg)
	}
}

// Unbinding never waits for the other node: ended here at once, told there as it is next reached.
// A login removed ends its pairs; a new one is none of them.
func TestBindEnds(t *testing.T) {
	a, b := start(t), start(t)
	pairBoth(t, a, b)
	aMe, bMe := a.s.personID(a.s.meID()), b.s.personID(b.s.meID())
	if err := a.s.st.PutBind(store.Bind{Here: aMe, Peer: b.s.self, There: bMe, State: store.BindBound}); err != nil {
		t.Fatal(err)
	}
	g := a.addGuest("Gina")
	gone := store.Bind{Here: a.s.personID(g), Peer: b.s.self, There: b.s.personID("h"), State: store.BindBound}
	if err := a.s.st.PutBind(gone); err != nil {
		t.Fatal(err)
	}
	if err := a.s.gate().Revoke(g); err != nil {
		t.Fatal(err)
	}
	if _, ok := a.s.boundOf(gone.Here); ok {
		t.Fatal("a removed login still bound")
	}
	if _, ok := a.s.boundOf(gone.There); ok {
		t.Fatal("its pair there still bound here")
	}
	b.stop()
	a.want(204, "web", "DELETE", "/v1/internal/binds?there="+bMe, nil, nil)
	if _, ok := a.s.boundOf(aMe); ok {
		t.Fatal("still bound, the other node away")
	}
	if r, ok := a.s.bindRow(aMe, b.s.self); !ok || r.State != store.BindDrop {
		t.Fatalf("not kept to be told: %+v", r)
	}
}

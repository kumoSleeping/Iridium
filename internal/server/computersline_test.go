package server

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/config"
	"github.com/kumoSleeping/iridium/internal/ctx/assemble"
	"github.com/kumoSleeping/iridium/internal/gate"
	"github.com/kumoSleeping/iridium/internal/place"
	"github.com/kumoSleeping/iridium/internal/remote"
	"github.com/kumoSleeping/iridium/internal/store"
)

// The computers a person's turn is told (docs/inputs.md "电脑", kumo 2026-12-08): those its ir
// may use, each person their own, by name, with its system, one not connected said so; none for
// no one, another Iridium's person, an app.
func TestComputersOfPerson(t *testing.T) {
	t.Parallel()
	l := startWith(t, func(s *Server, _ config.Config, _ string) {
		s.Remote = &remote.Hub{}
		s.WatchMachines()
	})
	l.want(200, "socket", "PUT", "/v1/internal/public", api.SetPublic{Origin: "https://ir.example.com"}, nil)
	kumo, err := l.s.gate().CreateWebLogin("kumo")
	if err != nil {
		t.Fatal(err)
	}
	otae, err := l.s.gate().CreateWebLogin("otae")
	if err != nil {
		t.Fatal(err)
	}
	pair := func(req api.PairRequest, pairer string) api.App {
		t.Helper()
		if code, _, e := l.pairFrom("", req); code != 200 {
			t.Fatalf("pair: %d %+v", code, e)
		}
		nd := l.pending()
		l.s.asks.take(nd.ID)
		tok, err := l.s.pairAllowed(nd, pairer)
		if err != nil {
			t.Fatal(err)
		}
		if err := l.s.st.SetMachine(tok.App.ID, mustJSON(keptComputer{Computer: api.Computer{OS: req.OS, Home: req.Home, Sep: "/", Agents: []api.ExecAgent{}}, MachineID: req.MachineID})); err != nil {
			t.Fatal(err)
		}
		if _, err := l.s.gate().SetType(tok.App.ID, api.TypeComputer); err != nil {
			t.Fatal(err)
		}
		return tok.App
	}
	pair(api.PairRequest{Name: "kumodeMacBoo", OS: "darwin", Home: "/Users/kumo", MachineID: "mac-hash"}, kumo.ID)
	pair(api.PairRequest{Name: "kumo-win", OS: "windows", Home: `C:\Users\kumo`, MachineID: "win-hash"}, kumo.ID)
	pair(api.PairRequest{Name: "otae-pc", OS: "linux", Home: "/home/otae", MachineID: "otae-hash"}, otae.ID)

	f := relayFacts{l.s}
	line := func(o gate.Identity) (string, bool) {
		who, cs, ok := f.Computers("s1", o)
		return assemble.ComputersLine(who, cs), ok
	}
	if got, ok := line(l.s.webWho(kumo.ID, "")); !ok || got != "kumo's Lite Bash: "+atRef("kumo-win")+" (Windows, not connected), "+atRef("kumodeMacBoo")+" (macOS, not connected)" {
		t.Errorf("kumo: %v %q", ok, got)
	}
	if got, ok := line(l.s.webWho(otae.ID, "Otae")); !ok || got != "otae's Lite Bash: "+atRef("otae-pc")+" (Linux, not connected)" {
		t.Errorf("otae: %v %q", ok, got)
	}
	// No one, an app's login, a person of another Iridium (its node's login): nothing to tell.
	for _, o := range []gate.Identity{gate.HostIdentity, {App: api.SystemID}, {App: "node-east", Login: "kumo", Name: "kumo"}} {
		if who, cs, ok := f.Computers("s1", o); ok {
			t.Errorf("%+v told %s %+v", o, who, cs)
		}
	}
}

func TestComputersIncludesLinkHosts(t *testing.T) {
	t.Parallel()
	provider, client := start(t), start(t)
	_, node := pairBoth(t, provider, client)
	wantHost := place.At(place.Host, client.s.nodeName(node))
	me := client.s.webWho(client.s.meID(), "")

	waitUntil := func(desc string, fn func() bool) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if fn() {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s", desc)
	}

	// With Bash grant on the Link, relayFacts.Computers injects host@<node> with OS and localPlaces lists it.
	waitUntil("link OS and Bash grant", func() bool {
		if client.s.receivedLinkOS(node) != hostOS {
			return false
		}
		_, cs, ok := relayFacts{client.s}.Computers("s1", me)
		if !ok {
			return false
		}
		for _, c := range cs {
			if c.Name == wantHost && c.Link && c.OS == hostOS && !c.Offline {
				return true
			}
		}
		return false
	})
	who, cs, ok := relayFacts{client.s}.Computers("s1", me)
	if !ok {
		t.Fatal("expected computers for local web user")
	}
	line := assemble.ComputersLine(who, cs)
	if !strings.Contains(line, "'s links: "+wantHost+" (") || strings.Contains(line, "files only") || strings.Contains(line, "not connected") {
		t.Fatalf("unexpected links line with Bash grant: %q (cs=%+v)", line, cs)
	}
	if places := client.s.localPlaces(caller{Identity: me, agent: true, session: "s1"}); !slices.Contains(places, wantHost) {
		t.Fatalf("localPlaces missing Link host %q: %+v", wantHost, places)
	}

	// Revoking Admin on the provider's Link drops host@<node> even when a folder group is shared:
	// shared groups govern channel visibility only, not files-only machine access (#112, #198, #208).
	lid, _ := provider.s.links.Of(client.s.self)
	provider.want(200, "socket", "PUT", grantPath("link:"+lid, client.s.personID(client.s.meID())), api.MachineGrant{All: true}, nil)
	waitUntil("non-admin Link host omitted", func() bool {
		_, cs, _ := relayFacts{client.s}.Computers("s1", me)
		return !slices.ContainsFunc(cs, func(c assemble.Computer) bool { return c.Name == wantHost })
	})
	gid, err := provider.s.st.AddWorkspace("shared", provider.work)
	if err != nil {
		t.Fatal(err)
	}
	provider.want(200, "socket", "PUT", grantPath("link:"+lid, client.s.personID(client.s.meID())), api.MachineGrant{Guilds: []int64{gid}}, nil)
	provider.s.publishLinkAccess(lid)
	waitUntil("shared group pushed without re-listing host", func() bool {
		v, ok := client.s.receivedAccess.Load(node)
		return ok && slices.ContainsFunc(v.(api.LinkAccess).Folders, func(f api.LinkGroup) bool { return f.ID == gid })
	})
	if _, cs, _ := (relayFacts{client.s}).Computers("s1", me); slices.ContainsFunc(cs, func(c assemble.Computer) bool { return c.Name == wantHost }) {
		t.Fatalf("shared folder group must not list non-admin Link host: %+v", cs)
	}
	if places := client.s.localPlaces(caller{Identity: me, agent: true, session: "s1"}); slices.Contains(places, wantHost) {
		t.Fatalf("localPlaces should omit non-admin Link host %q: %+v", wantHost, places)
	}

	// A guest with no grant on the Link does not see host@<node>.
	guest, err := client.s.gate().CreateWebLogin("guest")
	if err != nil {
		t.Fatal(err)
	}
	client.want(200, "socket", "PUT", grantPath(store.Host, client.s.personID(guest.ID)), api.MachineGrant{}, nil)
	_, guestCS, _ := relayFacts{client.s}.Computers("s1", client.s.webWho(guest.ID, "guest"))
	for _, c := range guestCS {
		if c.Name == wantHost {
			t.Fatalf("guest unexpectedly saw Link host: %+v", guestCS)
		}
	}
}

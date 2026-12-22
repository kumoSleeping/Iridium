package server

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/ctx/assemble"
	"github.com/kumoSleeping/iridium/internal/gate"
	"github.com/kumoSleeping/iridium/internal/ident"
	serverlink "github.com/kumoSleeping/iridium/internal/link"
	"github.com/kumoSleeping/iridium/internal/passthrough"
	"github.com/kumoSleeping/iridium/internal/place"
	"github.com/kumoSleeping/iridium/internal/satori"
	"github.com/kumoSleeping/iridium/internal/store"
)

func waitLinkGrant(t *testing.T, on *live, login, peer string) {
	t.Helper()
	for end := time.Now().Add(8 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		g, ok := on.s.receivedGrant(caller{Identity: on.s.webWho(login, "")}, peer)
		if ok && g.Admin {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("timed out waiting for Admin grant from %s on %s", peer, on.s.self)
		}
	}
}

func pairNamed(t *testing.T, from, to *live, nameOnFrom, asOnTo string) {
	t.Helper()
	from.s.linkOrigin = from.base
	from.want(200, "socket", "POST", "/v1/internal/serverlinks", serverlink.NewLink{
		Name: nameOnFrom, URL: to.base, As: asOnTo,
	}, nil)
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		var ns api.Needs
		to.want(200, "socket", "GET", "/v1/internal/needs", nil, &ns)
		if i := slices.IndexFunc(ns.Pending, func(n api.Need) bool { return n.Kind == api.NeedAppJoin && n.Name == asOnTo }); i >= 0 {
			to.want(200, "socket", "POST", "/v1/internal/needs/"+ns.Pending[i].ID, api.NeedAnswer{Allow: true}, nil)
			break
		}
		if time.Now().After(end) {
			t.Fatalf("no pairing need %s at %s", asOnTo, to.s.self)
		}
	}
	waitLinkOnline(t, from, to)
	waitLinkOnline(t, to, from)
}

func waitLinkOnline(t *testing.T, from, to *live) {
	t.Helper()
	for end := time.Now().Add(15 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if id, ok := from.s.linkc.Of(to.s.self); ok && from.s.linkc.Online(id) {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("timed out waiting for link %s -> %s", from.s.self, to.s.self)
		}
	}
}

// Reproduces #129 and #135: a far agent running on A (codex-a) in a turn called by B (Kumo-2)
// reaches C (Winsov8-2) and C's attached Lite Bash (aliyunlinux) through B — both when A is NOT
// directly linked to C, and when A IS linked to C under a different display name.
func TestThreeHopHubAndAttachedComputer(t *testing.T) {
	t.Parallel()
	r := newFarRig(t)
	waitFarBack(t, r)
	a, b := r.a, r.b

	pc := startBoxNamed(t, "aliyunlinux")
	pc.computer()
	on := true
	b.t.Helper()
	pc.l.want(200, "socket", "PUT", "/v1/internal/public", api.SetPublic{Origin: "https://ir-c.example.com"}, nil)
	c := pc.l
	if err := c.s.st.Keep(serverNameKey, "Winsov8-2"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.s.gate().SetOwner(pc.id, c.s.meID()); err != nil {
		t.Fatal(err)
	}
	if err := c.s.st.ChangeAccess(pc.id, "", c.s.personID(c.s.meID()), nil); err != nil {
		t.Fatal(err)
	}
	c.want(200, "socket", "POST", "/v1/internal/computers/aliyunlinux/grant", api.ComputerGrant{Shell: &on}, nil)
	c.s.linkOrigin = c.base

	pairNamed(t, c, b, "Bravo", "west")
	lc, ok := c.s.links.Of(b.s.self)
	if !ok {
		t.Fatal("missing C -> B link")
	}
	c.want(200, "socket", "PUT", grantPath("link:"+lc, b.s.personID(r.kumo)), api.MachineGrant{Admin: true}, nil)
	waitLinkGrant(t, b, r.kumo, c.s.self)

	// Share a channel on C with B.
	gc, err := c.s.st.AddWorkspace("gc", filepath.Join(c.work, "gc"))
	if err != nil {
		t.Fatal(err)
	}
	var cCh satori.Channel
	c.wantSat(200, "web", "channel.create", map[string]any{"data": map[string]any{"name": "c-room"}, "_data": map[string]any{"cwd": place.Join("host@Winsov8-2", c.work)}}, &cCh)
	if err := c.s.st.Assign(cCh.ID, gc, true); err != nil {
		t.Fatal(err)
	}

	// Bind B's kumo to C's owner so aliyunlinux@Winsov8-2 is kumo's bound computer.
	bindLogins(t, c, c.s.meID(), b, r.kumo)
	for end := time.Now().Add(8 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		b.s.readPairPlaces()
		if _, ok := b.s.pairPlace(caller{Identity: b.s.webWho(r.kumo, "")}, c.s.self, "aliyunlinux"); ok {
			break
		}
		if time.Now().After(end) {
			t.Fatal("B never loaded aliyunlinux from bound pair on C")
		}
	}

	cNameOnB := b.s.nodeName(c.s.self)
	hostC := place.At("", cNameOnB)
	pcC := place.At("aliyunlinux", cNameOnB)
	if err := os.WriteFile(filepath.Join(c.work, "hello.txt"), []byte("from-c"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Verify callComputers pushed to A includes C's host and aliyunlinux, not A itself.
	comps := b.s.callComputers(r.far, r.kumo)
	if !slices.ContainsFunc(comps, func(x api.CallComputer) bool { return x.Name == hostC }) {
		t.Fatalf("callComputers missing %s: %+v", hostC, comps)
	}
	if !slices.ContainsFunc(comps, func(x api.CallComputer) bool { return x.Name == pcC }) {
		t.Fatalf("callComputers missing %s: %+v", pcC, comps)
	}
	aNameOnB := b.s.nodeName(a.s.self)
	if slices.ContainsFunc(comps, func(x api.CallComputer) bool { return strings.HasSuffix(x.Name, "@"+aNameOnB) }) {
		t.Fatalf("callComputers should exclude agent host %s: %+v", aNameOnB, comps)
	}

	r.call(r.kumo)
	defer r.done(r.kumo)

	checkAll := func(label, targetHost, targetPC string) {
		t.Helper()
		if code, raw := r.ir("GET", "/v1/internal/files?path="+url.QueryEscape(place.Join(targetHost, c.work)), nil); code != 200 {
			t.Fatalf("%s ls %s: %d %s", label, targetHost, code, raw)
		}
		dst := filepath.Join(a.work, label+"-copy.txt")
		if code, raw := r.ir("POST", "/v1/internal/files/copy", api.Copy{
			From: place.Join(targetHost, filepath.Join(c.work, "hello.txt")),
			To:   place.Join(place.At("", a.s.ownName()), dst),
		}); code != 200 {
			t.Fatalf("%s cp %s: %d %s", label, targetHost, code, raw)
		}
		if got, err := os.ReadFile(dst); err != nil || string(got) != "from-c" {
			t.Fatalf("%s copied content: %q %v", label, got, err)
		}
		if code, raw := r.ir("POST", "/v1/internal/terms/run", api.TermRun{Computer: targetHost, Line: "echo host-ok"}); code != 200 || !strings.Contains(raw, "host-ok") {
			t.Fatalf("%s sh %s: %d %s", label, targetHost, code, raw)
		}
		if code, raw := r.ir("POST", "/v1/internal/terms/run", api.TermRun{Computer: targetPC, Line: "echo pc-ok"}); code != 200 || !strings.Contains(raw, "pc-ok") {
			t.Fatalf("%s sh %s: %d %s", label, targetPC, code, raw)
		}
		if code, raw := a.irSatori("agent-in:"+r.far, "", "message.list", map[string]any{"channel_id": c.s.self + "/" + cCh.ID}, nil); code != 200 {
			t.Fatalf("%s message.list %s: %d %s", label, c.s.self, code, raw)
		}
	}

	// 1. A is NOT directly linked to C (A -> B -> C).
	checkAll("linear", hostC, pcC)

	// 2. Also link A directly to C under a different name; A must still route via hub B (#129).
	pairNamed(t, c, a, "Alpha", "winsov")
	checkAll("triangle", place.At("", a.s.nodeName(c.s.self)), place.At("aliyunlinux", a.s.nodeName(c.s.self)))
}

// Verifies hop counting across A <-> B <-> C <-> D:
// - Missing Iridium-Link-Hops header from an older peer counts as hop 1 (#176).
// - 3 Iridium nodes (2 Link hops) succeed; a 4th Iridium node is refused with 403 fourth_hop_refused (#135).
// - Bound user on A reaches C through B using B's bound login.
// - Non-Link callers cannot spoof Iridium-Link-Hops.
func TestHopLimitAndOldPeerHeader(t *testing.T) {
	t.Parallel()
	b, c, d := start(t), start(t), start(t)
	pairNamed(t, b, c, "NodeC", "NodeB")
	pairNamed(t, c, d, "NodeD", "NodeC2")

	lc, _ := c.s.links.Of(b.s.self)
	ld, _ := d.s.links.Of(c.s.self)
	c.want(200, "socket", "PUT", grantPath("link:"+lc, b.s.personID(b.s.meID())), api.MachineGrant{Admin: true}, nil)
	d.want(200, "socket", "PUT", grantPath("link:"+ld, c.s.personID(c.s.meID())), api.MachineGrant{Admin: true}, nil)
	d.want(200, "socket", "PUT", grantPath("link:"+ld, c.s.personID(gate.HostID)), api.MachineGrant{Admin: true}, nil)
	waitLinkGrant(t, b, b.s.meID(), c.s.self)
	waitLinkGrant(t, c, c.s.meID(), d.s.self)

	// Bind B's owner to C's owner so B -> C -> D resolves as C's owner on D.
	bindLogins(t, c, c.s.meID(), b, b.s.meID())
	// Also grant C's owner direct access check via unit/HTTP calls on C.
	if err := os.WriteFile(filepath.Join(d.work, "d.txt"), []byte("on-d"), 0o600); err != nil {
		t.Fatal(err)
	}
	hostD := place.At("", c.s.nodeName(d.s.self))
	lbc, _ := b.s.linkc.Of(c.s.self)

	// 1. Old peer B omitting Iridium-Link-Hops (counts as 1 hop: [B]) -> C -> D (3 nodes) succeeds!
	reqOld, _ := http.NewRequest(http.MethodGet, "/v1/internal/files?path="+url.QueryEscape(place.Join(hostD, d.work)), nil)
	asB := b.s.linkLogin(caller{Identity: b.s.webWho(b.s.meID(), "")}, c.s.self)
	asB.Hops = nil // simulate older peer that sends no HopsHeader
	respOld, err := b.s.linkc.Send(t.Context(), lbc, &asB, reqOld)
	if err != nil {
		t.Fatal(err)
	}
	respOld.Body.Close()
	if respOld.StatusCode != 200 {
		t.Fatalf("old peer B -> C -> D (no HopsHeader): got %d, want 200", respOld.StatusCode)
	}

	// 2. Request arriving at C already carrying prior node A (Hops: [A, B]) -> C -> D (4th node) is refused 403 fourth_hop_refused!
	req4, _ := http.NewRequest(http.MethodGet, "/v1/internal/files?path="+url.QueryEscape(place.Join(hostD, d.work)), nil)
	as4 := asB
	as4.Hops = []string{"aaaaaaaaaaaaaaaa", b.s.self}
	resp4, err := b.s.linkc.Send(t.Context(), lbc, &as4, req4)
	if err != nil {
		t.Fatal(err)
	}
	defer resp4.Body.Close()
	var buf [1024]byte
	n, _ := resp4.Body.Read(buf[:])
	body4 := string(buf[:n])
	if resp4.StatusCode != 403 || !strings.Contains(body4, "fourth_hop_refused") {
		t.Fatalf("4th hop A -> B -> C -> D: got %d %s, want 403 fourth_hop_refused", resp4.StatusCode, body4)
	}

	// 3. Same 4th hop rejected on POST /v1/internal/terms/run, while C itself stays allowed.
	req4Sh, _ := http.NewRequest(http.MethodPost, "/v1/internal/terms/run", strings.NewReader(`{"computer":"`+hostD+`","line":"echo no"}`))
	req4Sh.Header.Set("Content-Type", "application/json")
	resp4Sh, err := b.s.linkc.Send(t.Context(), lbc, &as4, req4Sh)
	if err != nil {
		t.Fatal(err)
	}
	n, _ = resp4Sh.Body.Read(buf[:])
	resp4Sh.Body.Close()
	if resp4Sh.StatusCode != 403 || !strings.Contains(string(buf[:n]), "fourth_hop_refused") {
		t.Fatalf("4th hop sh: got %d %s, want 403 fourth_hop_refused", resp4Sh.StatusCode, string(buf[:n]))
	}
	hostC := place.At("", c.s.ownName())
	req3Sh, _ := http.NewRequest(http.MethodPost, "/v1/internal/terms/run", strings.NewReader(`{"computer":"`+hostC+`","line":"echo ok"}`))
	req3Sh.Header.Set("Content-Type", "application/json")
	resp3Sh, err := b.s.linkc.Send(t.Context(), lbc, &as4, req3Sh)
	if err != nil {
		t.Fatal(err)
	}
	resp3Sh.Body.Close()
	if resp3Sh.StatusCode != 200 {
		t.Fatalf("3rd node C local sh with 2 hops: got %d, want 200", resp3Sh.StatusCode)
	}

	// 4. Untrusted non-Link web caller cannot spoof Iridium-Link-Hops.
	var raw string
	if code := c.doWith("web", "GET", "/v1/internal/web/files?path="+url.QueryEscape(place.Join(hostD, d.work)), nil, &raw, http.Header{
		serverlink.HopsHeader: {"aaaaaaaaaaaaaaaa,bbbbbbbbbbbbbbbb"},
	}); code != 200 {
		t.Fatalf("web caller with spoofed HopsHeader: got %d %s, want 200", code, raw)
	}
	_ = store.Host
}

// Reproduces #257: Otae (leaf, channel host) <-> Kumo-2 (hub, runs agent) <-> kumodeMac (direct
// Link on Kumo-2, NOT linked to Otae). A bound user with Admin on kumodeMac can reach host@kumodeMac
// (files read/write, shell run/screen/stop, computers prompt) with hops [Otae, Kumo-2] so a 4th hop
// off kumodeMac is still refused; unbound, User-only, and guest callers on Otae are refused (403).
func TestThreeHopLeafChannelToHubPeer(t *testing.T) {
	t.Parallel()
	r := newFarRig(t)
	waitFarBack(t, r)
	hub, otae := r.a, r.b
	waitLinkOnline(t, hub, otae)

	mac := start(t)
	if err := mac.s.st.Keep(serverNameKey, "kumodeMac"); err != nil {
		t.Fatal(err)
	}
	pairNamed(t, mac, hub, "Kumo-2", "kumodeMac")

	d := start(t)
	pairNamed(t, d, mac, "kumodeMac", "fourth")

	kumoHub := hub.s.meID()
	bindLogins(t, hub, kumoHub, otae, r.kumo)

	lMac, ok := mac.s.links.Of(hub.s.self)
	if !ok {
		t.Fatal("missing kumodeMac -> Kumo-2 link")
	}
	mac.want(200, "socket", "PUT", grantPath("link:"+lMac, hub.s.personID(kumoHub)), api.MachineGrant{Admin: true}, nil)
	waitLinkGrant(t, hub, kumoHub, mac.s.self)

	// Bind kumoHub to kumodeMac's owner and grant kumodeMac Admin on 4th node D so the 4th-hop
	// check below proves hop-limit enforcement rather than a missing grant.
	bindLogins(t, mac, mac.s.meID(), hub, kumoHub)
	lD, ok := d.s.links.Of(mac.s.self)
	if !ok {
		t.Fatal("missing D -> kumodeMac link")
	}
	d.want(200, "socket", "PUT", grantPath("link:"+lD, mac.s.personID(mac.s.meID())), api.MachineGrant{Admin: true}, nil)
	waitLinkGrant(t, mac, mac.s.meID(), d.s.self)

	// Bound User-only caller: All on Otae, Kumo-2, and kumodeMac, but NOT Admin on kumodeMac.
	userOtae := otae.addGuest("user-otae")
	if err := otae.s.setHostAccess(userOtae, store.Access{All: true}); err != nil {
		t.Fatal(err)
	}
	otae.nameLogin(r.ch, userOtae)
	userHub := hub.addGuest("user-hub")
	if err := hub.s.setHostAccess(userHub, store.Access{All: true}); err != nil {
		t.Fatal(err)
	}
	bindLogins(t, hub, userHub, otae, userOtae)
	mac.want(200, "socket", "PUT", grantPath("link:"+lMac, hub.s.personID(userHub)), api.MachineGrant{All: true}, nil)
	for end := time.Now().Add(8 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		g, known := hub.s.receivedGrant(caller{Identity: hub.s.webWho(userHub, "")}, mac.s.self)
		if known && g.All && !g.Admin {
			break
		}
		if time.Now().After(end) {
			t.Fatal("timed out waiting for User grant on kumodeMac")
		}
	}

	macFile := filepath.Join(mac.work, "mac.txt")
	if err := os.WriteFile(macFile, []byte("from-mac"), 0o600); err != nil {
		t.Fatal(err)
	}
	macNameOnHub := hub.s.nodeName(mac.s.self)
	hostMac := place.At("", macNameOnHub)
	irMacFile := "/@ir/" + hostMac + filepath.ToSlash(macFile)

	// 1. Bound kumo wakes agent on Kumo-2 from Otae's channel.
	r.call(r.kumo)
	who, ok := hub.s.actsAs(r.far)
	if !ok {
		t.Fatal("missing actsAs for bound kumo turn")
	}
	call, ok := hub.s.route.WorkChannel(r.far)
	if !ok || call.Ir == "" {
		t.Fatal("missing WorkChannel for bound kumo turn")
	}
	_, told, _ := hub.s.farComputersFor(r.far, call.Ir, who)
	if !slices.ContainsFunc(told, func(x assemble.Computer) bool { return x.Name == hostMac && x.Link }) {
		t.Fatalf("farComputersFor missing %s: %+v", hostMac, told)
	}

	// Verify linkLogin forwards as Kumo-2's bound login with Hops [Otae, Kumo-2].
	turnCaller := caller{Identity: who, socket: true, agent: true, session: r.far}
	asMac := hub.s.linkLogin(turnCaller, mac.s.self)
	if asMac.For != hub.s.personID(kumoHub) {
		t.Fatalf("linkLogin.For = %q, want %q", asMac.For, hub.s.personID(kumoHub))
	}
	if len(asMac.Hops) != 2 || !slices.Contains(asMac.Hops, otae.s.self) || !slices.Contains(asMac.Hops, hub.s.self) {
		t.Fatalf("linkLogin.Hops = %v, want [%s %s]", asMac.Hops, otae.s.self, hub.s.self)
	}

	// File list, read, and write on host@kumodeMac.
	if code, raw := r.ir("GET", "/v1/internal/files?path="+url.QueryEscape(place.Join(hostMac, mac.work)), nil); code != 200 {
		t.Fatalf("ls %s: %d %s", hostMac, code, raw)
	}
	var readGot passthrough.FileReply
	if code, raw := r.ir("POST", "/v1/internal/files/tool", passthrough.FileRequest{Path: irMacFile}); code != 200 || json.Unmarshal([]byte(raw), &readGot) != nil || string(readGot.Data) != "from-mac" {
		t.Fatalf("read %s: %d %s", irMacFile, code, raw)
	}
	if code, raw := r.ir("POST", "/v1/internal/files/tool", passthrough.FileRequest{
		Path: irMacFile,
		Base: passthrough.Hash(readGot.Data),
		Data: []byte("from-mitsunori"),
	}); code != 200 {
		t.Fatalf("write %s: %d %s", irMacFile, code, raw)
	}
	if got, err := os.ReadFile(macFile); err != nil || string(got) != "from-mitsunori" {
		t.Fatalf("macFile after write: %q %v", got, err)
	}

	// Shell run, screen read, and stop on host@kumodeMac.
	if code, raw := r.ir("POST", "/v1/internal/terms/run", api.TermRun{Computer: hostMac, Line: "echo mac-ok"}); code != 200 || !strings.Contains(raw, "mac-ok") {
		t.Fatalf("sh %s: %d %s", hostMac, code, raw)
	}
	var sc api.TermScreen
	if code, raw := r.ir("POST", "/v1/internal/terms/run", api.TermRun{Computer: hostMac, Line: "printf 'go on? '; read x", Wait: 1}); code != 200 || json.Unmarshal([]byte(raw), &sc) != nil || !sc.Running || !strings.HasPrefix(sc.Term, mac.s.self+"/") {
		t.Fatalf("start long sh %s: %d %s", hostMac, code, raw)
	}
	if code, raw := r.ir("GET", "/v1/internal/terms/"+url.PathEscape(sc.Term)+"/screen?now=1", nil); code != 200 {
		t.Fatalf("screen %s: %d %s", sc.Term, code, raw)
	}
	if code, raw := r.ir("DELETE", "/v1/internal/terms/"+url.PathEscape(sc.Term), nil); code != 200 {
		t.Fatalf("stop %s: %d %s", sc.Term, code, raw)
	}

	// 4th hop off kumodeMac (Otae -> Kumo-2 -> kumodeMac -> D) is refused with 403 fourth_hop_refused.
	lHubMac, ok := hub.s.linkc.Of(mac.s.self)
	if !ok {
		t.Fatal("missing Kumo-2 -> kumodeMac client link")
	}
	hostD := place.At("", mac.s.nodeName(d.s.self))
	req4, _ := http.NewRequest(http.MethodGet, "/v1/internal/files?path="+url.QueryEscape(place.Join(hostD, d.work)), nil)
	resp4, err := hub.s.linkc.Send(t.Context(), lHubMac, &asMac, req4)
	if err != nil {
		t.Fatal(err)
	}
	var buf [1024]byte
	n, _ := resp4.Body.Read(buf[:])
	resp4.Body.Close()
	if resp4.StatusCode != 403 || !strings.Contains(string(buf[:n]), "fourth_hop_refused") {
		t.Fatalf("4th hop Otae -> Kumo-2 -> kumodeMac -> D: got %d %s, want 403 fourth_hop_refused", resp4.StatusCode, string(buf[:n]))
	}
	r.done(r.kumo)

	// 2. Unbound, User-only, and guest callers on Otae are refused (403) and do not see host@kumodeMac.
	for _, tc := range []struct {
		label string
		login string
	}{
		{"unbound", r.other},
		{"user", userOtae},
		{"guest", r.guest},
	} {
		r.call(tc.login)
		if o, ok := hub.s.actsAs(r.far); ok {
			if c, ok := hub.s.route.WorkChannel(r.far); ok {
				_, list, _ := hub.s.farComputersFor(r.far, c.Ir, o)
				if slices.ContainsFunc(list, func(x assemble.Computer) bool { return x.Name == hostMac }) {
					t.Fatalf("%s: farComputersFor leaked %s: %+v", tc.label, hostMac, list)
				}
			}
		}
		if code, raw := r.ir("GET", "/v1/internal/files?path="+url.QueryEscape(place.Join(hostMac, mac.work)), nil); code != 403 {
			t.Fatalf("%s ls %s: got %d %s, want 403", tc.label, hostMac, code, raw)
		}
		if code, raw := r.ir("POST", "/v1/internal/files/tool", passthrough.FileRequest{
			Path: irMacFile,
			Base: passthrough.Hash([]byte("from-mitsunori")),
			Data: []byte("denied"),
		}); code != 403 {
			t.Fatalf("%s write %s: got %d %s, want 403", tc.label, hostMac, code, raw)
		}
		if code, raw := r.ir("POST", "/v1/internal/terms/run", api.TermRun{Computer: hostMac, Line: "echo nope"}); code != 403 {
			t.Fatalf("%s sh %s: got %d %s, want 403", tc.label, hostMac, code, raw)
		}
		r.done(tc.login)
	}
	if got, err := os.ReadFile(macFile); err != nil || string(got) != "from-mitsunori" {
		t.Fatalf("macFile modified after refusals: %q %v", got, err)
	}
}

// Verifies Step 3a (#295, #300): personal computer rosters accept explicit remote <node>/<login>
// entries without account binding, <self>/* wildcard never grants access to unbound remote users,
// and secret rosters remain strictly local-only.
func TestUnboundRemoteComputerRoster(t *testing.T) {
	t.Parallel()
	r := newFarRig(t)
	waitFarBack(t, r)
	a, b := r.a, r.b

	pc := startBoxNamed(t, "aliyunlinux")
	pc.computer()
	c := pc.l
	if err := c.s.st.Keep(serverNameKey, "Winsov8-2"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.s.gate().SetOwner(pc.id, c.s.meID()); err != nil {
		t.Fatal(err)
	}
	if err := c.s.st.ChangeAccess(pc.id, "", c.s.personID(c.s.meID()), nil); err != nil {
		t.Fatal(err)
	}
	on := true
	c.want(200, "socket", "POST", "/v1/internal/computers/aliyunlinux/grant", api.ComputerGrant{Shell: &on}, nil)
	pairNamed(t, c, b, "Bravo", "Winsov8-2")

	// Save a secret on C and verify remote <node>/<login> is accepted on secret rosters (#80).
	c.want(200, "socket", "PUT", "/v1/internal/secrets/API_KEY", api.SetSecret{Value: "v"}, nil)
	kumoB := b.s.personID(r.kumo)
	otherB := b.s.personID(r.other)
	c.want(200, "socket", "PUT", grantPath("secret:API_KEY", kumoB), api.MachineGrant{Bash: true}, nil)
	c.want(200, "socket", "PUT", grantPath("secret:API_KEY", c.s.self+"/*"), api.MachineGrant{Bash: true}, nil)
	if !c.s.can(gate.Identity{Self: c.s.self, Node: true, App: b.s.self, Login: r.kumo}, "secret:API_KEY").Bash {
		t.Fatal("explicit remote login should have Bash on secret:API_KEY")
	}
	if c.s.can(gate.Identity{Self: c.s.self, Node: true, App: b.s.self, Login: r.other}, "secret:API_KEY").Bash {
		t.Fatal("unlisted remote login should NOT inherit local wildcard on secret:API_KEY")
	}
	// Transferring secret Master to a remote login is still rejected.
	c.want(422, "socket", "PUT", "/v1/internal/machines/secret:API_KEY/master", api.SetMaster{Who: kumoB}, nil)

	// Enable C's local-everyone wildcard on aliyunlinux: must NOT grant access to unbound remote users.
	c.want(200, "socket", "PUT", grantPath(pc.id, c.s.self+"/*"), api.MachineGrant{Bash: true}, nil)
	// Grant unbound kumoB explicit access on aliyunlinux (no account binding!).
	c.want(200, "socket", "PUT", grantPath(pc.id, kumoB), api.MachineGrant{Bash: true}, nil)
	// Also grant kumoB and otherB Restricted (All) on C's Link to B so B forwards to C.
	lc, ok := c.s.links.Of(b.s.self)
	if !ok {
		t.Fatal("missing C -> B link")
	}
	c.want(200, "socket", "PUT", grantPath("link:"+lc, kumoB), api.MachineGrant{All: true}, nil)
	c.want(200, "socket", "PUT", grantPath("link:"+lc, otherB), api.MachineGrant{All: true}, nil)
	for end := time.Now().Add(8 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		g1, ok1 := b.s.receivedGrant(caller{Identity: b.s.webWho(r.kumo, "")}, c.s.self)
		g2, ok2 := b.s.receivedGrant(caller{Identity: b.s.webWho(r.other, "")}, c.s.self)
		if ok1 && ok2 && g1.All && g2.All {
			break
		}
		if time.Now().After(end) {
			t.Fatal("timed out waiting for Link grants on B")
		}
	}

	// kumoB succeeds via direct checkMachine & over B -> C without binding.
	idKumo := gate.Identity{Self: c.s.self, Node: true, App: b.s.self, Login: r.kumo}
	idOther := gate.Identity{Self: c.s.self, Node: true, App: b.s.self, Login: r.other}
	if err := c.s.checkMachine(caller{Identity: idKumo}, pc.id); err != nil {
		t.Fatalf("unbound kumoB denied on aliyunlinux: %v", err)
	}
	if err := c.s.checkMachine(caller{Identity: idOther}, pc.id); err == nil {
		t.Fatal("unlisted unbound otherB unexpectedly allowed via <self>/* wildcard")
	}
	// End-to-end command from agent on A through B to aliyunlinux@Winsov8-2.
	r.call(r.kumo)
	if code, raw := r.ir("POST", "/v1/internal/terms/run", api.TermRun{Computer: "aliyunlinux@Winsov8-2", Line: "echo unbound-pc-ok"}); code != 200 || !strings.Contains(raw, "unbound-pc-ok") {
		t.Fatalf("unbound kumoB sh aliyunlinux: %d %s", code, raw)
	}
	r.done(r.kumo)
	r.call(r.other)
	if code, raw := r.ir("POST", "/v1/internal/terms/run", api.TermRun{Computer: "aliyunlinux@Winsov8-2", Line: "echo nope"}); code != 403 {
		t.Fatalf("unlisted otherB sh aliyunlinux: %d %s, want 403", code, raw)
	}
	r.done(r.other)
	_ = a
}

// Verifies Step 3a (#295, #300, Genta #312): in Otae (channel) -> Kumo-2 (agent) -> kumodeMac, an
// unbound user on Otae explicitly added to kumodeMac's link:Kumo-2 roster reaches host@kumodeMac
// without binding; Kumo-2/* does not cover unlisted Otae users, Otae/* wildcard is rejected, and a
// forged kumodeMac/<login> in linkFor is rejected.
func TestThreeHopUnboundExplicitLinkRoster(t *testing.T) {
	t.Parallel()
	r := newFarRig(t)
	waitFarBack(t, r)
	hub, otae := r.a, r.b
	waitLinkOnline(t, hub, otae)

	mac := start(t)
	if err := mac.s.st.Keep(serverNameKey, "kumodeMac"); err != nil {
		t.Fatal(err)
	}
	pairNamed(t, mac, hub, "Kumo-2", "kumodeMac")

	lMac, ok := mac.s.links.Of(hub.s.self)
	if !ok {
		t.Fatal("missing kumodeMac -> Kumo-2 link")
	}
	// Remote node wildcard Otae/* is rejected; own-node entry kumodeMac/<login> is also rejected.
	mac.want(422, "socket", "PUT", grantPath("link:"+lMac, otae.s.self+"/*"), api.MachineGrant{All: true}, nil)
	mac.want(422, "socket", "PUT", grantPath("link:"+lMac, mac.s.personID(mac.s.meID())), api.MachineGrant{Admin: true}, nil)

	// Explicitly grant unbound Otae/other Member on kumodeMac's link:Kumo-2 (no bind on Kumo-2!).
	otherOtae := otae.s.personID(r.other)
	mac.want(200, "socket", "PUT", grantPath("link:"+lMac, hub.s.self+"/*"), api.MachineGrant{All: true}, nil)
	mac.want(200, "socket", "PUT", grantPath("link:"+lMac, otherOtae), api.MachineGrant{Admin: true}, nil)
	for end := time.Now().Add(8 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if hub.s.receivedExact(otherOtae, mac.s.self) {
			break
		}
		if time.Now().After(end) {
			t.Fatal("timed out waiting for explicit Otae/other row in hub receivedAccess")
		}
	}

	macFile := filepath.Join(mac.work, "unbound.txt")
	if err := os.WriteFile(macFile, []byte("ok-unbound"), 0o600); err != nil {
		t.Fatal(err)
	}
	hostMac := place.At("", hub.s.nodeName(mac.s.self))

	// Unbound r.other reaches host@kumodeMac (prompt list, read file, shell).
	r.call(r.other)
	if who, ok := hub.s.actsAs(r.far); ok {
		if call, ok := hub.s.route.WorkChannel(r.far); ok {
			_, told, _ := hub.s.farComputersFor(r.far, call.Ir, who)
			if !slices.ContainsFunc(told, func(x assemble.Computer) bool { return x.Name == hostMac && x.Link }) {
				t.Fatalf("farComputersFor missing %s for unbound explicit user: %+v", hostMac, told)
			}
		}
	}
	var readGot passthrough.FileReply
	if code, raw := r.ir("POST", "/v1/internal/files/tool", passthrough.FileRequest{Path: "/@ir/" + hostMac + filepath.ToSlash(macFile)}); code != 200 || json.Unmarshal([]byte(raw), &readGot) != nil || string(readGot.Data) != "ok-unbound" {
		t.Fatalf("unbound explicit read %s: %d %s", hostMac, code, raw)
	}
	if code, raw := r.ir("POST", "/v1/internal/terms/run", api.TermRun{Computer: hostMac, Line: "echo unbound-3hop-ok"}); code != 200 || !strings.Contains(raw, "unbound-3hop-ok") {
		t.Fatalf("unbound explicit sh %s: %d %s", hostMac, code, raw)
	}
	r.done(r.other)

	// Unlisted unbound r.kumo does NOT inherit Kumo-2/* and is refused (403).
	r.call(r.kumo)
	if code, raw := r.ir("POST", "/v1/internal/terms/run", api.TermRun{Computer: hostMac, Line: "echo nope"}); code != 403 {
		t.Fatalf("unlisted unbound r.kumo sh %s: %d %s, want 403", hostMac, code, raw)
	}
	r.done(r.kumo)

	// Forged linkFor naming kumodeMac's own login is rejected on kumodeMac.
	forged := caller{
		Identity: gate.Identity{Self: mac.s.self, Node: true, App: hub.s.self, Login: "agent:fake", Limited: true},
		linkFor:  mac.s.personID(mac.s.meID()),
	}
	if err := mac.s.checkMachine(forged, store.Host); err == nil {
		t.Fatal("forged own-node linkFor unexpectedly allowed")
	}
}

// A member on a fourth node writes in B's shared channel. A runs the agent
// and routes the request through B to C. Only the original login is on the
// computer's roster at C. No binding or extra host grant should be needed.
func TestLinkedMemberComputerThroughChannel(t *testing.T) {
	t.Parallel()
	r := newFarRig(t)
	waitFarBack(t, r)
	b, d := r.b, start(t)
	pc := startBoxNamed(t, "Bella")
	pc.computer()
	c := pc.l
	pairNamed(t, d, b, "source", "hub")
	pairNamed(t, c, b, "device-node", "relay")
	lb, _ := b.s.links.Of(d.s.self)
	src := d.s.personID(d.s.meID())
	b.want(200, "socket", "PUT", grantPath("link:"+lb, src), api.MachineGrant{Admin: true}, nil)
	waitLinkGrant(t, d, d.s.meID(), b.s.self)
	group, err := b.s.st.AddWorkspace("shared", filepath.Join(b.work, "shared"))
	if err != nil {
		t.Fatal(err)
	}
	if err = b.s.st.Assign(r.ch, group, true); err != nil {
		t.Fatal(err)
	}
	c.want(200, "socket", "PUT", grantPath(pc.id, src), api.MachineGrant{Bash: true}, nil)
	on := true
	c.want(200, "socket", "POST", "/v1/internal/computers/Bella/grant", api.ComputerGrant{Shell: &on}, nil)
	d.wantSat(200, "web", "message.create", map[string]string{"channel_id": b.s.self + "/" + r.ch, "content": "@" + r.nick + " keep working BUSY"}, nil)
	r.waitTurn()
	run := func(comp string, want int) {
		t.Helper()
		code, raw := r.ir("POST", "/v1/internal/terms/run", api.TermRun{Computer: place.At(comp, b.s.nodeName(c.s.self)), Line: "echo linked-ok"})
		if code != want || want == 200 && !strings.Contains(raw, "linked-ok") {
			t.Errorf("run %s: %d %s, want %d", comp, code, raw, want)
		}
		if want == 403 && comp == "Bella" && !strings.Contains(raw, src) {
			t.Errorf("named the relay instead of the holder: %s", raw)
		}
	}
	// B only names d's member: Bella's owner is asked once, then the roster says alone.
	run("Bella", 403)
	takeNode(t, c, b.s.self)
	run("Bella", 200)
	run("host", 403)
	// The same author can also wake an agent running on the channel node.
	local := b.create(200, "web", api.NewSession{Agent: api.AgentClaude, Cwd: place.Join(place.At("", b.s.ownName()), b.work)})
	if err := b.s.st.Assign(local, group, true); err != nil {
		t.Fatal(err)
	}
	sid := b.agentOf(local)
	states := b.watchTurn(sid)
	d.wantSat(200, "web", "message.create", map[string]string{"channel_id": b.s.self + "/" + local, "content": "@" + b.s.ch.Shown(sid) + " local BUSY"}, nil)
	wantRunningHolders(t, states, src)
	ref := place.At("Bella", b.s.nodeName(c.s.self))
	b.want(200, "agent-in:"+sid, "POST", "/v1/internal/terms/run", api.TermRun{Computer: ref, Line: "echo local"}, nil)
	b.want(200, "agent-in:"+sid, "GET", "/v1/internal/terms?node="+url.QueryEscape(b.s.nodeName(c.s.self)), nil, nil)
	b.want(200, "agent-in:"+sid, "GET", "/v1/internal/files?path="+url.QueryEscape(place.Join(ref, pc.root)), nil, nil)
	// The test computer has no desktop. A device grant reaches that capability
	// check without needing a grant on the host itself.
	b.want(501, "agent-in:"+sid, "POST", "/v1/internal/cu/run", api.CURun{Computer: ref, Script: "screen()"}, nil)
	b.want(501, "agent-in:"+sid, "POST", "/v1/internal/cu/input", api.CUInput{Computer: ref}, nil)
	b.want(403, "agent-in:"+sid, "POST", "/v1/internal/cu/run", api.CURun{Computer: place.At("host", b.s.nodeName(c.s.self)), Script: "screen()"}, nil)
	// Even without Bash on the channel Link, the personal computer grant still works.
	b.want(200, "socket", "PUT", grantPath("link:"+lb, src), api.MachineGrant{All: true}, nil)
	b.want(200, "agent-in:"+sid, "POST", "/v1/internal/terms/run", api.TermRun{Computer: ref, Line: "echo restricted-ok"}, nil)
	b.want(200, "agent-in:"+sid, "GET", "/v1/internal/files?path="+url.QueryEscape(place.Join(ref, pc.root)), nil, nil)
	b.want(501, "agent-in:"+sid, "POST", "/v1/internal/cu/run", api.CURun{Computer: ref, Script: "screen()"}, nil)
	b.want(200, "socket", "PUT", grantPath("link:"+lb, src), api.MachineGrant{Admin: true}, nil)
	if code := b.asLogin(b.s.webToken, r.kumo, "PUT", grantPath(r.g.id, src), api.MachineGrant{Bash: true}, nil); code != 200 {
		t.Fatalf("sharing box with original author: %d", code)
	}
	if places := b.s.callComputers(r.far, src); !slices.ContainsFunc(places, func(x api.CallComputer) bool { return x.Name == "box" }) {
		t.Errorf("linked holder's computer missing from agent prompt: %+v", places)
	}
	c.want(200, "socket", "DELETE", grantPath(pc.id, src), nil, nil)
	run("Bella", 403)
}

// Both holders are Members at the destination. Only the interjector may
// use the computer. Losing that holder must also stop existing file handles.
func TestLinkedComputerTurnUnion(t *testing.T) {
	t.Parallel()
	b := start(t)
	pc := startBoxNamed(t, "desk")
	pc.computer()
	c := pc.l
	pairNamed(t, c, b, "work", "source")
	lc, _ := c.s.links.Of(b.s.self)
	alice, bob := b.addPanel("alice"), b.addPanel("bob")
	for _, u := range []string{alice, bob} {
		c.want(200, "socket", "PUT", grantPath("link:"+lc, b.s.personID(u)), api.MachineGrant{Admin: true}, nil)
		waitLinkGrant(t, b, u, c.s.self)
	}
	c.want(200, "socket", "PUT", grantPath(pc.id, b.s.personID(bob)), api.MachineGrant{Bash: true}, nil)
	on := true
	c.want(200, "socket", "POST", "/v1/internal/computers/desk/grant", api.ComputerGrant{Shell: &on}, nil)
	ch := b.create(200, "web", api.NewSession{Agent: api.AgentClaude, Cwd: atHost(b.work)})
	id := b.agentOf(ch)
	states := b.watchTurn(id)
	b.speakTo(alice, ch, id, "alice BUSY")
	wantRunningHolders(t, states, b.s.personID(alice))
	ref := place.At("desk", b.s.nodeName(c.s.self))
	run := func(want, wantCU int) {
		t.Helper()
		b.want(want, "agent-in:"+id, "POST", "/v1/internal/terms/run", api.TermRun{Computer: ref, Line: "echo ok"}, nil)
		b.want(want, "agent-in:"+id, "GET", "/v1/internal/files?path="+url.QueryEscape(place.Join(ref, pc.root)), nil, nil)
		b.want(wantCU, "agent-in:"+id, "POST", "/v1/internal/cu/run", api.CURun{Computer: ref, Script: "screen()"}, nil)
	}
	run(403, 403)
	b.speakTo(bob, ch, id, "join")
	wantRunningHolders(t, states, b.s.personID(alice), b.s.personID(bob))
	run(200, 501)
	stale, err := b.s.folderFor(t.Context(), caller{Identity: b.s.webWho(bob, "bob"), agent: true, session: id}, placeAt{Kind: placeNode, ID: c.s.self, Computer: "desk"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = stale.List(t.Context(), pc.root); err != nil {
		t.Fatal(err)
	}
	b.withdraw(bob, id, true, false)
	wantRunningHolders(t, states, b.s.personID(alice))
	run(403, 403)
	if _, err = stale.List(t.Context(), pc.root); err == nil {
		t.Fatal("open folder retained the withdrawn holder's computer access")
	}
}

// Binding a visiting member on the relay must not erase that member's explicit
// personal computer grant on the destination node.
func TestBoundRelayKeepsOriginGrant(t *testing.T) {
	t.Parallel()
	r := newFarRig(t)
	waitFarBack(t, r)
	b, d := r.b, start(t)
	pc := startBoxNamed(t, "Bella")
	pc.computer()
	c := pc.l
	pairNamed(t, d, b, "source", "hub")
	pairNamed(t, c, b, "device-node", "relay")
	lb, _ := b.s.links.Of(d.s.self)
	src := d.s.personID(d.s.meID())
	b.want(200, "socket", "PUT", grantPath("link:"+lb, src), api.MachineGrant{Admin: true}, nil)
	waitLinkGrant(t, d, d.s.meID(), b.s.self)
	group, err := b.s.st.AddWorkspace("shared", filepath.Join(b.work, "shared"))
	if err != nil {
		t.Fatal(err)
	}
	if err = b.s.st.Assign(r.ch, group, true); err != nil {
		t.Fatal(err)
	}
	c.want(200, "socket", "PUT", grantPath(pc.id, src), api.MachineGrant{Bash: true}, nil)
	on := true
	c.want(200, "socket", "POST", "/v1/internal/computers/Bella/grant", api.ComputerGrant{Shell: &on}, nil)
	d.wantSat(200, "web", "message.create", map[string]string{"channel_id": b.s.self + "/" + r.ch, "content": "@" + r.nick + " keep working BUSY"}, nil)
	r.waitTurn()
	ref := place.At("Bella", b.s.nodeName(c.s.self))
	r.ir("POST", "/v1/internal/terms/run", api.TermRun{Computer: ref, Line: "echo before"})
	takeNode(t, c, b.s.self)
	bindLogins(t, b, r.other, d, d.s.meID())
	if binding, ok := b.s.boundOf(src); !ok || binding.Here != b.s.personID(r.other) {
		t.Fatal("binding missing")
	}
	if code, raw := r.ir("POST", "/v1/internal/terms/run", api.TermRun{Computer: ref, Line: "echo after"}); code != 200 || !strings.Contains(raw, "after") {
		t.Fatalf("after bind: %d %s, want 200", code, raw)
	}
}

// When only the executor node links directly to the target, a personal computer
// grant must still route directly without needing a host grant.
func TestExecutorDirectPeerDeviceOnly(t *testing.T) {
	t.Parallel()
	r := newFarRig(t)
	waitFarBack(t, r)
	a, b := r.a, r.b
	pc := startBoxNamed(t, "tablet")
	pc.computer()
	c := pc.l
	pairNamed(t, c, a, "agent", "work")
	usr := b.s.personID(r.kumo)
	c.want(200, "socket", "PUT", grantPath(pc.id, usr), api.MachineGrant{Bash: true}, nil)
	yes := true
	c.want(200, "socket", "POST", "/v1/internal/computers/tablet/grant", api.ComputerGrant{Shell: &yes}, nil)
	r.call(r.kumo)
	defer r.done(r.kumo)
	ref := place.At("tablet", a.s.nodeName(c.s.self))
	if code, raw := r.ir("POST", "/v1/internal/terms/run", api.TermRun{Computer: ref, Line: "echo asks"}); code != 403 || !strings.Contains(raw, usr) {
		t.Fatalf("before its owner is asked: %d %s", code, raw)
	}
	takeNode(t, c, a.s.self)
	if code, raw := r.ir("POST", "/v1/internal/terms/run", api.TermRun{Computer: ref, Line: "echo authorized"}); code != 200 {
		t.Fatalf("terms: %d %s, want 200", code, raw)
	}
	if code, raw := r.ir("GET", "/v1/internal/files?path="+url.QueryEscape(place.Join(ref, pc.root)), nil); code != 200 {
		t.Fatalf("files: %d %s, want 200", code, raw)
	}
	if code, raw := r.ir("POST", "/v1/internal/cu/run", api.CURun{Computer: ref, Script: "screen()"}); code != 501 {
		t.Fatalf("cu: %d %s, want 501", code, raw)
	}
}

// Host authorization uses the same active holder union as personal computers.
// An explicit empty Holders header refuses immediately without falling back to
// For, while an absent Holders header keeps legacy single-For compatibility.
func TestLinkedHostTurnUnion(t *testing.T) {
	t.Parallel()
	b, d, c := start(t), start(t), start(t)
	pairNamed(t, d, b, "origin", "visitor")
	pairNamed(t, c, b, "pc", "target")
	lb, _ := b.s.links.Of(d.s.self)
	lc, _ := c.s.links.Of(b.s.self)
	src := d.s.personID(d.s.meID())
	b.want(200, "socket", "PUT", grantPath("link:"+lb, src), api.MachineGrant{Admin: true}, nil)
	c.want(200, "socket", "PUT", grantPath("link:"+lc, src), api.MachineGrant{Admin: true}, nil)
	waitLinkGrant(t, d, d.s.meID(), b.s.self)
	alice := b.addPanel("alice")
	ch := b.create(200, "web", api.NewSession{Agent: api.AgentClaude, Cwd: atHost(b.work)})
	sid := b.agentOf(ch)
	group, err := b.s.st.AddWorkspace("shared", filepath.Join(b.work, "shared"))
	if err != nil {
		t.Fatal(err)
	}
	if err = b.s.st.Assign(ch, group, true); err != nil {
		t.Fatal(err)
	}
	states := b.watchTurn(sid)
	b.speakTo(alice, ch, sid, "alice BUSY")
	wantRunningHolders(t, states, b.s.personID(alice))
	ref := place.At("host", b.s.nodeName(c.s.self))
	run := func(phase string, want int) {
		t.Helper()
		var raw string
		if code := b.do("agent-in:"+sid, "POST", "/v1/internal/terms/run", api.TermRun{Computer: ref, Line: "echo authorized"}, &raw); code != want {
			t.Errorf("%s: got %d want %d %s", phase, code, want, raw)
		}
	}
	run("only alice", 403)
	d.wantSat(200, "web", "message.create", map[string]string{"channel_id": b.s.self + "/" + ch, "content": "@" + b.s.ch.Shown(sid) + " join"}, nil)
	wantRunningHolders(t, states, b.s.personID(alice), src)
	run("both", 200)
	b.withdraw(alice, sid, true, false)
	wantRunningHolders(t, states, src)
	run("only visitor", 200)

	// Explicit empty Holders must refuse even when For names an authorized member.
	empty := caller{
		Identity:       gate.Identity{Self: c.s.self, Node: true, App: b.s.self, Login: ident.AgentPrefix + "s1"},
		linkFor:        src,
		linkHoldersSet: true,
	}
	if err := c.s.checkMachine(empty, store.Host); err == nil || !strings.Contains(err.Error(), "revoked") {
		t.Fatalf("empty Holders = %v, want revoked denial", err)
	}
	// Absent Holders (legacy peer) still falls back to For.
	legacy := caller{
		Identity: gate.Identity{Self: c.s.self, Node: true, App: b.s.self, Login: ident.AgentPrefix + "s-legacy"},
		linkFor:  src,
	}
	if err := c.s.checkMachine(legacy, store.Host); err != nil {
		t.Fatalf("legacy absent Holders = %v, want nil", err)
	}
	// Verify HTTP wire encoding preserves an empty Holders header.
	lbc, _ := b.s.linkc.Of(c.s.self)
	asEmpty := serverlink.Login{ID: ident.AgentPrefix + "s1", Name: "agent", For: src, Holders: []string{}}
	req, _ := http.NewRequest(http.MethodPost, "/v1/internal/terms/run", strings.NewReader(`{"computer":"`+place.At("host", c.s.ownName())+`","line":"echo no"}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err := b.s.linkc.Send(t.Context(), lbc, &asEmpty, req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Fatalf("wire empty Holders got HTTP %d, want 403", resp.StatusCode)
	}
}

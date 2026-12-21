package link

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/yamux"
	"github.com/kumoSleeping/iridium/internal/api"
)

func TestNetCandidatesAndTrustedNetworks(t *testing.T) {
	ifaces := []netIface{
		{
			Name:  "wlan0",
			HasGW: true,
			GW:    "a4:5e:60:c1:22:9f",
			Addrs: []netip.Prefix{
				netip.MustParsePrefix("192.168.1.23/24"),
				netip.MustParsePrefix("169.254.1.2/16"),   // link-local excluded
				netip.MustParsePrefix("198.51.100.10/24"), // public excluded
			},
		},
		{
			Name:  "wifi-pub",
			HasGW: true,
			GW:    "bb:cc:dd:ee:ff:00",
			Addrs: []netip.Prefix{netip.MustParsePrefix("10.0.0.5/24")},
		},
		{
			Name:  "wifi-arp-pending",
			HasGW: true,
			GW:    "", // must NOT fall back to if:wifi-arp-pending
			Addrs: []netip.Prefix{netip.MustParsePrefix("10.1.0.5/24")},
		},
		{
			Name:  "vpn0",
			HasGW: false,
			Addrs: []netip.Prefix{netip.MustParsePrefix("100.87.4.12/32")},
		},
		{
			Name:      "eth-win",
			HasGW:     true,
			GW:        "11:22:33:44:55:66",
			AutoTrust: true, // Windows Private/Domain
			Addrs:     []netip.Prefix{netip.MustParsePrefix("172.16.0.9/24")},
		},
	}

	if id := ifaceNetID(ifaces[2]); id != "" {
		t.Fatalf("unresolved gateway must have empty ID, got %q", id)
	}

	cfg := DirectConfig{
		On:   true,
		Nets: []api.DirectNet{{GW: "a4:5e:60:c1:22:9f", Name: "home"}, {GW: "if:vpn0"}},
	}
	snap := buildSnapshot(ifaces, cfg)
	want := []string{"127.0.0.1", "::1", "172.16.0.9", "100.87.4.12", "192.168.1.23"}
	var got []string
	for _, a := range snap.listenAddrs {
		got = append(got, a.String())
	}
	if !slices.Equal(got, want) {
		t.Fatalf("listenAddrs = %v, want %v", got, want)
	}

	// Loopback always allowed; subnet match binds local IP; /32 uses UDP probe.
	if src, ok := selectDialSource("127.0.0.1:47810", snap.trusted, nil); !ok || src.IsValid() {
		t.Fatalf("loopback = (%v, %v)", src, ok)
	}
	if src, ok := selectDialSource("192.168.1.99:47810", snap.trusted, nil); !ok || src.String() != "192.168.1.23" {
		t.Fatalf("subnet match = (%v, %v), want 192.168.1.23", src, ok)
	}
	if src, ok := selectDialSource("100.87.9.9:47810", snap.trusted, func(string) (netip.Addr, error) {
		return netip.MustParseAddr("100.87.4.12"), nil
	}); !ok || src.String() != "100.87.4.12" {
		t.Fatalf("udp probe trusted = (%v, %v), want 100.87.4.12", src, ok)
	}
	if _, ok := selectDialSource("10.0.0.99:47810", snap.trusted, func(string) (netip.Addr, error) {
		return netip.MustParseAddr("10.0.0.5"), nil // untrusted interface
	}); ok {
		t.Fatal("untrusted candidate must be skipped")
	}
	if _, ok := selectDialSource("10.0.0.99:47810", snap.trusted, func(string) (netip.Addr, error) {
		return netip.Addr{}, errors.New("no route")
	}); ok {
		t.Fatal("failed UDP probe must skip candidate")
	}

	// Cap at 8 total addresses (loopback 2 + 6 private).
	var many []netIface
	for i := range 10 {
		many = append(many, netIface{
			Name:  "if" + string(rune('a'+i)),
			Addrs: []netip.Prefix{netip.MustParsePrefix(fmt.Sprintf("192.168.%d.2/24", i+1))},
		})
	}
	manySnap := buildSnapshot(many, DirectConfig{On: true, AnyNet: true})
	if len(manySnap.listenAddrs) != directMaxAddrs {
		t.Fatalf("len(listenAddrs) = %d, want %d", len(manySnap.listenAddrs), directMaxAddrs)
	}
}

func TestNetChangeActionTableAndWake(t *testing.T) {
	oldRead, oldNow := readNets, netNow
	t.Cleanup(func() {
		readNets = oldRead
		netNow = oldNow
	})

	homeIP := netip.MustParseAddr("192.168.1.23")
	home := []netIface{{Name: "wlan0", NetName: "wlan0", HasGW: true, GW: "a4:5e:60:c1:22:9f", Addrs: []netip.Prefix{netip.PrefixFrom(homeIP, 24)}}}
	cafe := []netIface{{Name: "wlan0", NetName: "wlan0", HasGW: true, GW: "cc:dd:ee:ff:00:11", Addrs: []netip.Prefix{netip.MustParsePrefix("10.9.0.5/24")}}}

	var stateMu sync.Mutex
	clock := time.Unix(1_700_000_000, 0)
	curNets := home
	netNow = func() time.Time {
		stateMu.Lock()
		defer stateMu.Unlock()
		return clock
	}
	readNets = func() []netIface {
		stateMu.Lock()
		defer stateMu.Unlock()
		return slices.Clone(curNets)
	}
	setState := func(nets []netIface, add time.Duration) {
		stateMu.Lock()
		curNets = nets
		clock = clock.Add(add)
		stateMu.Unlock()
	}

	m, err := New("", fakeLocal{}, t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()

	cfg := DirectConfig{On: true, Nets: []api.DirectNet{{GW: "a4:5e:60:c1:22:9f"}}}
	if _, err := m.ConfigureDirect(cfg, nil); err != nil {
		t.Fatal(err)
	}
	d := m.directMgr()

	// Row 1 & 2: direct on trusted non-loopback IP stays open on unrelated change, closes when its IP leaves.
	c1Here, c1There := net.Pipe()
	defer c1There.Close()
	c2Here, c2There := net.Pipe()
	defer c2There.Close()

	n1 := m.peerNext()
	extDone := make(chan struct{})
	go func() {
		_ = m.attachPeer("ext", "n1", c1Here, false, true)
		close(extDone)
	}()
	<-n1

	n2 := m.peerNext()
	go func() { _ = m.attachPeer("loop", "n2", c2Here, false, true) }()
	<-n2

	m.peers.mu.Lock()
	m.peers.conns["ext"].localIP = homeIP
	m.peers.conns["loop"].localIP = netip.AddrFrom4([4]byte{127, 0, 0, 1})
	m.peers.mu.Unlock()

	// Unrelated cafe adapter added alongside home -> both direct connections stay up.
	setState(append(slices.Clone(home), cafe...), 5*time.Second)
	d.pollOnce()
	if !m.PeerUp("ext") || !m.PeerUp("loop") {
		t.Fatal("unrelated change closed direct connection")
	}

	// Home disappears (only untrusted cafe left) -> non-loopback direct closes, loopback direct stays.
	setState(cafe, 5*time.Second)
	d.pollOnce()
	select {
	case <-extDone:
	case <-time.After(5 * time.Second):
		t.Fatal("ext direct did not close when its trusted network vanished")
	}
	if !m.PeerUp("loop") {
		t.Fatal("loopback direct must stay up")
	}

	// Attach a fake peer over yamux/HTTP so rows 3 and 4 are asserted directly.
	msgs := make(chan DirectMsg, 8)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != DirectPath {
			http.NotFound(w, r)
			return
		}
		var msg DirectMsg
		if err := json.NewDecoder(r.Body).Decode(&msg); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		msgs <- msg
		w.WriteHeader(http.StatusNoContent)
	})}
	pHere, pThere := net.Pipe()
	pSrv, err := yamux.Server(pThere, yamuxConfig(t.Logf))
	if err != nil {
		t.Fatal(err)
	}
	defer pSrv.Close()
	go func() { _ = srv.Serve(pSrv) }()

	n3 := m.peerNext()
	go func() { _ = m.attachPeer("pub", "n3", pHere, false, false) }()
	<-n3

	// Drain initial offer sent on attach.
	select {
	case <-msgs:
	case <-time.After(5 * time.Second):
		t.Fatal("initial attach offer not received")
	}

	// Row 3 (public + listening): incremental listener sync keeps unchanged 127.0.0.1 listener,
	// closes removed second address, re-binds it when re-added, clears backoff, and sends Ask=false offer.
	lo1 := netip.AddrFrom4([4]byte{127, 0, 0, 1})
	second := pickBindableAddr(lo1)
	var listenMu sync.Mutex
	curListen := []netip.Addr{lo1}
	if second.IsValid() {
		curListen = append(curListen, second)
	}
	d.mu.Lock()
	d.listenAddrs = func() []netip.Addr {
		listenMu.Lock()
		defer listenMu.Unlock()
		return slices.Clone(curListen)
	}
	d.backoff["pub"] = 8 * time.Minute
	_, err = d.syncListenersLocked(d.cfg.Port)
	keptBefore := d.listeners[lo1]
	secondBefore := d.listeners[second]
	d.mu.Unlock()
	if err != nil || keptBefore == nil {
		t.Fatalf("seed incremental listeners failed: err=%v kept=%v", err, keptBefore)
	}
	if second.IsValid() && secondBefore == nil {
		t.Fatalf("expected bindable second address %s to be listening", second)
	}

	// Remove second address: lo1 stays same pointer, second closes, offer fires with Ask=false.
	listenMu.Lock()
	curListen = []netip.Addr{lo1}
	listenMu.Unlock()
	setState(home, 5*time.Second)
	d.pollOnce()

	d.mu.Lock()
	keptAfter := d.listeners[lo1]
	_, hasSecondAfterRemove := d.listeners[second]
	b := d.backoff["pub"]
	d.mu.Unlock()
	if keptAfter != keptBefore || (second.IsValid() && hasSecondAfterRemove) {
		t.Fatalf("incremental remove wrong: sameLo1=%v hasSecond=%v", keptAfter == keptBefore, hasSecondAfterRemove)
	}
	if b != 0 {
		t.Fatalf("expected row 3 to clear backoff, got %v", b)
	}
	select {
	case msg := <-msgs:
		if msg.Ask || len(msg.Addrs) == 0 {
			t.Fatalf("row 3 expected offer with Ask=false and addrs, got %+v", msg)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("row 3 offer not received")
	}

	// Re-add second address: lo1 still stays same pointer and second binds again.
	if second.IsValid() {
		listenMu.Lock()
		curListen = []netip.Addr{lo1, second}
		listenMu.Unlock()
		setState(cafe, 5*time.Second)
		d.pollOnce()

		d.mu.Lock()
		keptReadd := d.listeners[lo1]
		secondAfter := d.listeners[second]
		d.mu.Unlock()
		if keptReadd != keptBefore || secondAfter == nil {
			t.Fatalf("incremental re-add wrong: sameLo1=%v hasSecond=%v", keptReadd == keptBefore, secondAfter != nil)
		}
		select {
		case msg := <-msgs:
			if msg.Ask || len(msg.Addrs) == 0 {
				t.Fatalf("row 3 re-add expected offer with Ask=false and addrs, got %+v", msg)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("row 3 re-add offer not received")
		}
	}

	// Row 4 (public + dial-only / no listener) + sleep/wake gap (>10s wall clock) clears backoff and sends Ask=true.
	listenMu.Lock()
	curListen = nil
	listenMu.Unlock()
	d.mu.Lock()
	d.backoff["pub"] = 8 * time.Minute
	d.mu.Unlock()

	setState(cafe, 30*time.Second) // identical fingerprint, wake gap triggers re-evaluation
	d.pollOnce()

	d.mu.Lock()
	b = d.backoff["pub"]
	leftListeners := len(d.listeners)
	d.mu.Unlock()
	if leftListeners != 0 {
		t.Fatalf("expected no listeners in dial-only mode, got %d", leftListeners)
	}
	if b != 0 {
		t.Fatalf("expected wake gap in row 4 to clear backoff, got %v", b)
	}
	select {
	case msg := <-msgs:
		if !msg.Ask || msg.V != DirectVersion {
			t.Fatalf("row 4 expected {v:%d, ask:true}, got %+v", DirectVersion, msg)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("row 4 ask notice not received")
	}
}

func pickBindableAddr(exclude netip.Addr) netip.Addr {
	canBind := func(ip netip.Addr) bool {
		ln, err := net.Listen("tcp", net.JoinHostPort(ip.String(), "0"))
		if err != nil {
			return false
		}
		_ = ln.Close()
		return true
	}
	if v6 := netip.IPv6Loopback(); v6 != exclude && canBind(v6) {
		return v6
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return netip.Addr{}
	}
	for _, a := range addrs {
		in, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		ip, ok := netip.AddrFromSlice(in.IP)
		if !ok {
			continue
		}
		ip = ip.Unmap()
		if ip == exclude || !ip.IsValid() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() {
			continue
		}
		if canBind(ip) {
			return ip
		}
	}
	return netip.Addr{}
}

func TestCurrentNetsFieldsSortMergeAndPeerVia(t *testing.T) {
	oldLB := readLoopback
	t.Cleanup(func() { readLoopback = oldLB })
	readLoopback = func() []netIface {
		return []netIface{{
			Name:  "lo",
			Addrs: []netip.Prefix{netip.MustParsePrefix("127.0.0.1/8"), netip.MustParsePrefix("::1/128")},
		}}
	}

	ifaces := []netIface{
		{
			Name:  "br0", // sorts alphabetically before wlan0, but has no gateway -> must come after gatewayed nets
			Addrs: []netip.Prefix{netip.MustParsePrefix("172.16.0.1/16")},
		},
		{
			Name:    "eth0",
			NetName: "eth0", // same as iface name -> cleared
			HasGW:   true,
			GW:      "00:00:5e:00:53:01",
			Addrs:   []netip.Prefix{netip.MustParsePrefix("10.10.0.2/24")},
		},
		{
			Name:    "wlan0",
			NetName: "Office",
			HasGW:   true,
			GW:      "00:00:5e:00:53:01", // same gateway MAC as eth0 -> merged
			Addrs:   []netip.Prefix{netip.MustParsePrefix("10.10.0.3/24")},
		},
		{
			Name:  "tun0",
			HasGW: false,
			Addrs: []netip.Prefix{netip.MustParsePrefix("100.64.0.9/32")},
		},
	}

	snap := buildSnapshot(ifaces, DirectConfig{On: true})
	if len(snap.current) != 3 {
		t.Fatalf("len(current) = %d, want 3: %+v", len(snap.current), snap.current)
	}
	want0 := api.DirectNet{GW: "00:00:5e:00:53:01", Name: "Office", If: "eth0 wlan0", Addrs: []string{"10.10.0.2/24", "10.10.0.3/24"}}
	if snap.current[0].GW != want0.GW || snap.current[0].Name != want0.Name || snap.current[0].If != want0.If || !slices.Equal(snap.current[0].Addrs, want0.Addrs) {
		t.Fatalf("current[0] = %+v, want %+v", snap.current[0], want0)
	}
	if snap.current[1].GW != "if:br0" || snap.current[1].If != "br0" || snap.current[1].Name != "" || !slices.Equal(snap.current[1].Addrs, []string{"172.16.0.1/16"}) {
		t.Fatalf("current[1] = %+v, want if:br0", snap.current[1])
	}
	if snap.current[2].GW != "if:tun0" || snap.current[2].If != "tun0" || !slices.Equal(snap.current[2].Addrs, []string{"100.64.0.9/32"}) {
		t.Fatalf("current[2] = %+v, want if:tun0", snap.current[2])
	}

	// PeerVia: exact NIC for multi-NIC gateway, loopback via readLoopback, nil on public.
	m, err := New("", fakeLocal{}, t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	d := m.ensureDirect()
	d.mu.Lock()
	d.on = true
	d.mu.Unlock()
	d.netMu.Lock()
	d.snap = snap
	d.netMu.Unlock()

	attach := func(app string, direct bool, localIP netip.Addr) {
		here, there := net.Pipe()
		t.Cleanup(func() { _ = there.Close() })
		next := m.peerNext()
		go func() { _ = m.attachPeer(app, "node-"+app, here, false, direct) }()
		<-next
		m.peers.mu.Lock()
		m.peers.conns[app].localIP = localIP
		m.peers.mu.Unlock()
	}
	attach("lan", true, netip.MustParseAddr("10.10.0.2"))
	attach("lo-peer", true, netip.MustParseAddr("127.0.0.1"))
	attach("pub", false, netip.MustParseAddr("10.10.0.2"))

	if got := m.PeerVia("lan"); got == nil || got.If != "eth0" || got.Addr != "10.10.0.2/24" {
		t.Fatalf("PeerVia(lan) = %+v, want eth0 10.10.0.2/24", got)
	}
	if got := m.PeerVia("lo-peer"); got == nil || got.If != "lo" || got.Addr != "127.0.0.1/8" {
		t.Fatalf("PeerVia(lo-peer) = %+v, want lo 127.0.0.1/8", got)
	}
	if got := m.PeerVia("pub"); got != nil {
		t.Fatalf("PeerVia(pub) = %+v, want nil", got)
	}
}

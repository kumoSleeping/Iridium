package link

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hashicorp/yamux"
)

func TestDirectHandshakeRejectBranches(t *testing.T) {
	m, err := New("", fakeLocal{}, t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()

	// Disabled: HandleDirect returns ErrDirectOff and nothing listens.
	if err := m.HandleDirect("peer", DirectMsg{V: 1, Ask: true}); !errors.Is(err, ErrDirectOff) {
		t.Fatalf("disabled HandleDirect = %v, want ErrDirectOff", err)
	}
	if m.DirectPort() != 0 {
		t.Fatalf("disabled port = %d, want 0", m.DirectPort())
	}

	port, err := m.EnableDirect(0)
	if err != nil || port == 0 {
		t.Fatalf("EnableDirect = (%d, %v)", port, err)
	}
	d := m.directMgr()
	d.mu.Lock()
	target := d.boundAddrs[0]
	certFP := d.certFP
	d.mu.Unlock()
	rawCert, _ := base64.RawURLEncoding.DecodeString(certFP)

	dialTLS := func(wantFP []byte) (*tls.Conn, error) {
		conn, err := net.DialTimeout("tcp", target, 2*time.Second)
		if err != nil {
			return nil, err
		}
		tc := tls.Client(conn, &tls.Config{
			MinVersion:         tls.VersionTLS13,
			InsecureSkipVerify: true,
			VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
				sum := sha256.Sum256(rawCerts[0])
				if string(sum[:]) != string(wantFP) {
					return errors.New("bad fingerprint")
				}
				return nil
			},
		})
		if err := tc.Handshake(); err != nil {
			_ = tc.Close()
			return nil, err
		}
		return tc, nil
	}

	// 1. Fingerprint mismatch must abort TLS handshake cleanly.
	badFP := make([]byte, sha256.Size)
	if tc, err := dialTLS(badFP); err == nil {
		tc.Close()
		t.Fatal("expected TLS handshake failure on wrong fingerprint")
	}

	expectSilentClose := func(offer *directOffer, helloNode string, corruptMAC bool) {
		t.Helper()
		tc, err := dialTLS(rawCert)
		if err != nil {
			t.Fatalf("dialTLS: %v", err)
		}
		defer tc.Close()
		cs := tc.ConnectionState()
		exp, err := cs.ExportKeyingMaterial(directExporterLabel, []byte(offer.id), 32)
		if err != nil {
			t.Fatal(err)
		}
		mac := hmacSHA256(offer.key, exp)
		if corruptMAC {
			mac[0] ^= 0xff
		}
		line, _ := json.Marshal(DirectHello{
			V:    1,
			ID:   offer.id,
			Node: helloNode,
			MAC:  base64.RawURLEncoding.EncodeToString(mac),
		})
		if _, err := tc.Write(append(line, '\n')); err != nil {
			t.Fatal(err)
		}
		_ = tc.SetReadDeadline(time.Now().Add(2 * time.Second))
		buf := make([]byte, 64)
		n, rerr := tc.Read(buf)
		if n != 0 || !errors.Is(rerr, io.EOF) {
			t.Fatalf("expected silent EOF, got n=%d data=%q err=%v", n, buf[:n], rerr)
		}
	}

	makeOffer := func(expires time.Time) *directOffer {
		key := make([]byte, 32)
		_, _ = rand.Read(key)
		idBytes := make([]byte, 16)
		_, _ = rand.Read(idBytes)
		id := base64.RawURLEncoding.EncodeToString(idBytes)
		o := &directOffer{id: id, app: "peer", key: key, expires: expires}
		d.mu.Lock()
		d.offers[id] = o
		d.mu.Unlock()
		return o
	}

	// 2. Wrong MAC -> silent EOF, zero bytes returned.
	expectSilentClose(makeOffer(time.Now().Add(time.Minute)), "nodeC", true)
	// 3. Expired offer -> silent EOF, zero bytes returned.
	expectSilentClose(makeOffer(time.Now().Add(-time.Second)), "nodeC", false)

	// 4. Valid offer succeeds once; reusing the same offer ID is silently closed.
	valid := makeOffer(time.Now().Add(time.Minute))
	tc, err := dialTLS(rawCert)
	if err != nil {
		t.Fatal(err)
	}
	cs := tc.ConnectionState()
	exp, _ := cs.ExportKeyingMaterial(directExporterLabel, []byte(valid.id), 32)
	line, _ := json.Marshal(DirectHello{
		V:    1,
		ID:   valid.id,
		Node: "nodeC",
		MAC:  base64.RawURLEncoding.EncodeToString(hmacSHA256(valid.key, exp)),
	})
	_, _ = tc.Write(append(line, '\n'))
	ack, err := readLine(tc, directMaxLine)
	if err != nil || string(ack) != `{"ok":true}` {
		t.Fatalf("valid handshake ack = %q, err = %v", ack, err)
	}
	_, _ = io.WriteString(tc, `{"use":false}`+"\n")
	_ = tc.Close()

	// Replay of the consumed offer must get silent EOF.
	expectSilentClose(valid, "nodeC", false)
}

func TestDirectUpgradeThresholdAnd404(t *testing.T) {
	lMgr, err := New("", fakeLocal{}, t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	defer lMgr.Close()
	cMgr, err := New("", fakeLocal{}, t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	defer cMgr.Close()

	var statusOverride atomic.Int32
	var offerHits atomic.Int32
	hit404 := make(chan struct{}, 4)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != DirectPath {
			http.NotFound(w, r)
			return
		}
		offerHits.Add(1)
		if st := statusOverride.Load(); st != 0 {
			if st == http.StatusNotFound {
				select {
				case hit404 <- struct{}{}:
				default:
				}
			}
			w.WriteHeader(int(st))
			return
		}
		var msg DirectMsg
		if err := json.NewDecoder(r.Body).Decode(&msg); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if err := cMgr.HandleDirect("peerl", msg); errors.Is(err, ErrDirectOff) {
			w.WriteHeader(http.StatusConflict)
			return
		} else if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})}

	pL, pC := net.Pipe()
	lSrv, err := yamux.Server(pL, yamuxConfig(t.Logf))
	if err != nil {
		t.Fatal(err)
	}
	defer lSrv.Close()
	pL2, pC2 := net.Pipe()
	cSrv, err := yamux.Server(pC2, yamuxConfig(t.Logf))
	if err != nil {
		t.Fatal(err)
	}
	defer cSrv.Close()
	go func() { _ = srv.Serve(cSrv) }()

	lNext := lMgr.peerNext()
	cNext := cMgr.peerNext()
	go func() { _ = lMgr.attachPeer("peerc", "nodec", pL2, true, false) }()
	go func() { _ = cMgr.attachPeer("peerl", "nodel", pC, true, false) }()
	<-lNext
	<-cNext

	cDirect := cMgr.ensureDirect()
	var allowDirect atomic.Bool
	declined := make(chan struct{}, 1)
	cDirect.mu.Lock()
	cDirect.publicPing = func(*yamux.Session) (time.Duration, error) {
		if allowDirect.Load() {
			return 10 * time.Second, nil
		}
		select {
		case declined <- struct{}{}:
		default:
		}
		return time.Nanosecond, nil
	}
	cDirect.mu.Unlock()

	if _, err := lMgr.EnableDirect(0); err != nil {
		t.Fatal(err)
	}
	if _, err := cMgr.EnableDirect(0); err != nil {
		t.Fatal(err)
	}
	lDirect := lMgr.directMgr()

	// 1. >= 80% threshold rejects upgrade and stays public.
	lDirect.sendOffer("peerc", true)
	select {
	case <-declined:
	case <-time.After(5 * time.Second):
		t.Fatal("offer did not reach publicPing")
	}
	for deadline := time.Now().Add(2 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		cDirect.mu.Lock()
		active := cDirect.totalDials
		cDirect.mu.Unlock()
		if active == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("declined offer did not finish: active=%d", active)
		}
	}
	if up, path, _, _ := cMgr.PeerInfo("peerl"); !up || path != "public" {
		t.Fatalf("expected public when >=80%%, got up=%v path=%q", up, path)
	}

	// 2. < 80% threshold upgrades both sides to direct.
	allowDirect.Store(true)
	lNext = lMgr.peerNext()
	cNext = cMgr.peerNext()
	lDirect.sendOffer("peerc", true)
	for _, ch := range []<-chan struct{}{lNext, cNext} {
		select {
		case <-ch:
		case <-time.After(5 * time.Second):
			t.Fatal("direct upgrade did not complete")
		}
	}
	if up, path, _, _ := lMgr.PeerInfo("peerc"); !up || path != "direct" {
		t.Fatalf("listener got up=%v path=%q, want true/direct", up, path)
	}
	if up, path, _, _ := cMgr.PeerInfo("peerl"); !up || path != "direct" {
		t.Fatalf("dialer got up=%v path=%q, want true/direct", up, path)
	}

	// 3. 404 on a new public connection suppresses further offers for that connection.
	pL3, pC3 := net.Pipe()
	cSrv3, _ := yamux.Server(pC3, yamuxConfig(t.Logf))
	defer cSrv3.Close()
	go func() { _ = srv.Serve(cSrv3) }()
	m3, err := New("", fakeLocal{}, t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	defer m3.Close()
	n3 := m3.peerNext()
	go func() { _ = m3.attachPeer("peerc", "nodec", pL3, true, false) }()
	<-n3
	statusOverride.Store(http.StatusNotFound)
	before := offerHits.Load()
	if _, err := m3.EnableDirect(0); err != nil {
		t.Fatal(err)
	}
	// Wait for the offer triggered by EnableDirect to hit the 404 handler, then confirm synchronously
	// that 404 is recorded (and the offer credential was discarded) and suppresses further offers.
	select {
	case <-hit404:
	case <-time.After(5 * time.Second):
		t.Fatal("expected 404 offer to reach peer handler")
	}
	var leftOffers int
	for deadline := time.Now().Add(2 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		m3.directMgr().mu.Lock()
		leftOffers = len(m3.directMgr().offers)
		m3.directMgr().mu.Unlock()
		if m3.isDirect404("peerc") && leftOffers == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected 404 recorded and offer removed: is404=%v leftOffers=%d", m3.isDirect404("peerc"), leftOffers)
		}
	}
	m3.directMgr().sendOffer("peerc", true)
	afterFirst := offerHits.Load()
	m3.directMgr().sendOffer("peerc", true)
	if offerHits.Load() != afterFirst || afterFirst <= before {
		t.Fatalf("expected 404 to suppress further offers: before=%d first=%d second=%d", before, afterFirst, offerHits.Load())
	}
	if err := cMgr.HandleDirect("peerl", DirectMsg{V: DirectVersion, TTL: -1}); err == nil {
		t.Fatal("expected negative TTL offer to be rejected")
	}
	m3.DisableDirect()
	if got := m3.DirectPort(); got != 0 {
		t.Fatalf("DirectPort() after DisableDirect = %d, want 0", got)
	}
}

// When public Ping hangs past the measurement budget, the dialer still sends {"use":true} within
// the listener's deadline so both sides upgrade to direct while the old public connection drains
// an in-flight stream cleanly.
func TestDirectSlowPublicPingStillUpgrades(t *testing.T) {
	lMgr, err := New("", fakeLocal{}, t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	defer lMgr.Close()
	cMgr, err := New("", fakeLocal{}, t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	defer cMgr.Close()

	streamStarted := make(chan struct{})
	releaseStream := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-releaseStream:
		default:
			close(releaseStream)
		}
	})

	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow" {
			close(streamStarted)
			<-releaseStream
			_, _ = io.WriteString(w, "drained-ok")
			return
		}
		if r.URL.Path != DirectPath {
			http.NotFound(w, r)
			return
		}
		var msg DirectMsg
		if err := json.NewDecoder(r.Body).Decode(&msg); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if err := cMgr.HandleDirect("peerl", msg); err != nil {
			w.WriteHeader(http.StatusConflict)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})}

	pL, pC := net.Pipe()
	cSrv, err := yamux.Server(pC, yamuxConfig(t.Logf))
	if err != nil {
		t.Fatal(err)
	}
	defer cSrv.Close()
	go func() { _ = srv.Serve(cSrv) }()

	lNext := lMgr.peerNext()
	cNext := cMgr.peerNext()
	pL2, pC2 := net.Pipe()
	cPeerSrv, err := yamux.Server(pL2, yamuxConfig(t.Logf))
	if err != nil {
		t.Fatal(err)
	}
	defer cPeerSrv.Close()
	go func() { _ = lMgr.attachPeer("peerc", "nodec", pL, true, false) }()
	go func() { _ = cMgr.attachPeer("peerl", "nodel", pC2, true, false) }()
	<-lNext
	<-cNext

	pubGone := lMgr.PeerGone("peerc")
	if pubGone == nil {
		t.Fatal("expected public PeerGone channel")
	}

	// Open an in-flight request stream on the public connection before upgrading.
	slowDone := make(chan string, 1)
	slowErr := make(chan error, 1)
	go func() {
		resp, gerr := lMgr.hc.Get("http://peerc" + peerAppHost + "/slow")
		if gerr != nil {
			slowErr <- gerr
			return
		}
		defer resp.Body.Close()
		b, rerr := io.ReadAll(resp.Body)
		if rerr != nil {
			slowErr <- rerr
			return
		}
		slowDone <- string(b)
	}()
	select {
	case <-streamStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("in-flight stream did not reach server")
	}

	pingStarted := make(chan struct{}, 1)
	pingRelease := make(chan struct{})
	budgetReady := make(chan context.CancelFunc, 1)
	t.Cleanup(func() { close(pingRelease) })

	cDirect := cMgr.ensureDirect()
	cDirect.mu.Lock()
	cDirect.publicPing = func(*yamux.Session) (time.Duration, error) {
		select {
		case pingStarted <- struct{}{}:
		default:
		}
		<-pingRelease
		return 0, errors.New("cancelled")
	}
	cDirect.publicBudget = func(parent context.Context) (context.Context, context.CancelFunc) {
		ctx, cancel := context.WithCancel(parent)
		select {
		case budgetReady <- cancel:
		default:
		}
		return ctx, cancel
	}
	cDirect.mu.Unlock()

	if _, err := lMgr.EnableDirect(0); err != nil {
		t.Fatal(err)
	}
	if _, err := cMgr.EnableDirect(0); err != nil {
		t.Fatal(err)
	}

	lNext = lMgr.peerNext()
	cNext = cMgr.peerNext()
	lMgr.directMgr().sendOffer("peerc", true)

	select {
	case <-pingStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("public ping did not start in parallel")
	}
	var cancelBudget context.CancelFunc
	select {
	case cancelBudget = <-budgetReady:
	case <-time.After(5 * time.Second):
		t.Fatal("public budget hook was not called")
	}
	// Expire public RTT measurement budget while publicPing is still blocked.
	cancelBudget()

	for _, ch := range []<-chan struct{}{lNext, cNext} {
		select {
		case <-ch:
		case <-time.After(5 * time.Second):
			t.Fatal("direct upgrade did not complete after public ping timed out")
		}
	}
	if up, path, _, _ := lMgr.PeerInfo("peerc"); !up || path != "direct" {
		t.Fatalf("listener got up=%v path=%q, want true/direct", up, path)
	}
	if up, path, _, _ := cMgr.PeerInfo("peerl"); !up || path != "direct" {
		t.Fatalf("dialer got up=%v path=%q, want true/direct", up, path)
	}

	// Release in-flight stream: old public connection must finish draining and then close.
	close(releaseStream)
	select {
	case body := <-slowDone:
		if body != "drained-ok" {
			t.Fatalf("in-flight stream body = %q, want drained-ok", body)
		}
	case err := <-slowErr:
		t.Fatalf("in-flight stream failed during drain: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("in-flight stream did not complete")
	}
	select {
	case <-pubGone:
	case <-time.After(5 * time.Second):
		t.Fatal("old public connection did not close after drain")
	}
}

type closeSignalConn struct {
	net.Conn
	once   sync.Once
	closed chan struct{}
}

func (c *closeSignalConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(func() { close(c.closed) })
	return err
}

// Winning a candidate TLS dial must not cancel the parallel public RTT probe context: when
// publicPing completes strictly after dialCancel() with a faster RTT than direct, decideUse
// must receive that result and refuse the upgrade (staying on public).
func TestDirectFastPublicPingRejectsAfterDialCancel(t *testing.T) {
	lMgr, err := New("", fakeLocal{}, t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	defer lMgr.Close()
	cMgr, err := New("", fakeLocal{}, t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	defer cMgr.Close()

	pL, pC := net.Pipe()
	cSrv, err := yamux.Server(pC, yamuxConfig(t.Logf))
	if err != nil {
		t.Fatal(err)
	}
	defer cSrv.Close()
	pL2, pC2 := net.Pipe()
	lSrv, err := yamux.Server(pL2, yamuxConfig(t.Logf))
	if err != nil {
		t.Fatal(err)
	}
	defer lSrv.Close()

	lNext := lMgr.peerNext()
	cNext := cMgr.peerNext()
	go func() { _ = lMgr.attachPeer("peerc", "nodec", pL, true, false) }()
	go func() { _ = cMgr.attachPeer("peerl", "nodel", pC2, true, false) }()
	<-lNext
	<-cNext

	if _, err := lMgr.EnableDirect(0); err != nil {
		t.Fatal(err)
	}
	if _, err := cMgr.EnableDirect(0); err != nil {
		t.Fatal(err)
	}

	lDirect := lMgr.directMgr()
	lDirect.mu.Lock()
	realAddr := lDirect.boundAddrs[0]
	certFP := lDirect.certFP
	idBytes := make([]byte, 16)
	keyBytes := make([]byte, 32)
	id := base64.RawURLEncoding.EncodeToString(idBytes)
	lDirect.offers[id] = &directOffer{
		id:      id,
		app:     "peerc",
		key:     keyBytes,
		expires: time.Now().Add(time.Minute),
	}
	lDirect.mu.Unlock()

	dialCanceled := make(chan struct{})
	directClosed := make(chan struct{})
	var probeCtxCanceledAtPing atomic.Bool
	var probeCtxSaved atomic.Pointer[context.Context]
	var pingCalls atomic.Int32

	cDirect := cMgr.directMgr()
	cDirect.mu.Lock()
	cDirect.dialCandidate = func(ctx context.Context, addr string) (net.Conn, error) {
		if addr == "10.255.255.1:1" {
			<-ctx.Done()
			close(dialCanceled)
			return nil, ctx.Err()
		}
		conn, derr := (&net.Dialer{Timeout: directDialTimeout}).DialContext(ctx, "tcp", addr)
		if derr != nil {
			return nil, derr
		}
		return &closeSignalConn{Conn: conn, closed: directClosed}, nil
	}
	cDirect.publicBudget = func(parent context.Context) (context.Context, context.CancelFunc) {
		ctx, cancel := context.WithTimeout(parent, 2*time.Second)
		probeCtxSaved.Store(&ctx)
		return ctx, cancel
	}
	cDirect.publicPing = func(*yamux.Session) (time.Duration, error) {
		if pingCalls.Add(1) == 1 {
			<-dialCanceled
			if p := probeCtxSaved.Load(); p != nil && (*p).Err() != nil {
				probeCtxCanceledAtPing.Store(true)
			}
		}
		return time.Nanosecond, nil
	}
	cDirect.mu.Unlock()

	msg := DirectMsg{
		V:     DirectVersion,
		ID:    id,
		Addrs: []string{realAddr, "10.255.255.1:1"},
		Cert:  certFP,
		Key:   base64.RawURLEncoding.EncodeToString(keyBytes),
		TTL:   directDefaultTTL,
	}
	if err := cMgr.HandleDirect("peerl", msg); err != nil {
		t.Fatal(err)
	}

	select {
	case <-directClosed:
	case <-time.After(5 * time.Second):
		t.Fatal("direct connection was not closed after fast public ping refused upgrade")
	}
	if probeCtxCanceledAtPing.Load() {
		t.Fatal("dialCancel prematurely canceled probeCtx")
	}
	if up, path, _, _ := cMgr.PeerInfo("peerl"); !up || path != "public" {
		t.Fatalf("dialer expected to stay public, got up=%v path=%q", up, path)
	}
	if up, path, _, _ := lMgr.PeerInfo("peerc"); !up || path != "public" {
		t.Fatalf("listener expected to stay public, got up=%v path=%q", up, path)
	}
	cDirect.mu.Lock()
	retrySet := cDirect.backoff["peerl"] > 0
	cDirect.mu.Unlock()
	if !retrySet {
		t.Fatal("expected refused upgrade to schedule retry backoff")
	}
}

// Disabling direct links while a handshake is in flight cancels the dial, closes unhanded
// server connections promptly, and prevents attachPeer from bringing up a direct session.
func TestDirectDisableDuringHandshake(t *testing.T) {
	lMgr, err := New("", fakeLocal{}, t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	defer lMgr.Close()
	cMgr, err := New("", fakeLocal{}, t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	defer cMgr.Close()

	pL, pC := net.Pipe()
	cSrv, err := yamux.Server(pC, yamuxConfig(t.Logf))
	if err != nil {
		t.Fatal(err)
	}
	defer cSrv.Close()
	pL2, pC2 := net.Pipe()
	lSrv, err := yamux.Server(pL2, yamuxConfig(t.Logf))
	if err != nil {
		t.Fatal(err)
	}
	defer lSrv.Close()

	lNext := lMgr.peerNext()
	cNext := cMgr.peerNext()
	go func() { _ = lMgr.attachPeer("peerc", "nodec", pL, true, false) }()
	go func() { _ = cMgr.attachPeer("peerl", "nodel", pC2, true, false) }()
	<-lNext
	<-cNext

	if _, err := lMgr.EnableDirect(0); err != nil {
		t.Fatal(err)
	}
	if _, err := cMgr.EnableDirect(0); err != nil {
		t.Fatal(err)
	}

	// 1. Direct attach after DisableDirect must be rejected under peers.mu.
	lDirect := lMgr.directMgr()
	lDirect.mu.Lock()
	realAddr := lDirect.boundAddrs[0]
	certFP := lDirect.certFP
	id := base64.RawURLEncoding.EncodeToString(make([]byte, 16))
	key := make([]byte, 32)
	lDirect.offers[id] = &directOffer{
		id:      id,
		app:     "peerc",
		key:     key,
		expires: time.Now().Add(time.Minute),
	}
	lDirect.mu.Unlock()

	pingStarted := make(chan struct{}, 1)
	dialed := make(chan struct{}, 1)
	pingRelease := make(chan struct{})
	directClosed := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-pingRelease:
		default:
			close(pingRelease)
		}
	})

	cDirect := cMgr.directMgr()
	cDirect.mu.Lock()
	cDirect.dialCandidate = func(ctx context.Context, addr string) (net.Conn, error) {
		conn, derr := (&net.Dialer{Timeout: directDialTimeout}).DialContext(ctx, "tcp", addr)
		if derr != nil {
			return nil, derr
		}
		select {
		case dialed <- struct{}{}:
		default:
		}
		return &closeSignalConn{Conn: conn, closed: directClosed}, nil
	}
	cDirect.publicPing = func(*yamux.Session) (time.Duration, error) {
		select {
		case pingStarted <- struct{}{}:
		default:
		}
		<-pingRelease
		return 10 * time.Second, nil
	}
	cDirect.mu.Unlock()

	msg := DirectMsg{
		V:     DirectVersion,
		ID:    id,
		Addrs: []string{realAddr},
		Cert:  certFP,
		Key:   base64.RawURLEncoding.EncodeToString(key),
		TTL:   directDefaultTTL,
	}
	if err := cMgr.HandleDirect("peerl", msg); err != nil {
		t.Fatal(err)
	}
	for _, ch := range []<-chan struct{}{pingStarted, dialed} {
		select {
		case <-ch:
		case <-time.After(5 * time.Second):
			t.Fatal("in-flight dialOffer did not start both publicPing and candidate dial")
		}
	}

	// Disable both ends while dialOffer is parked in decideUse (and serveConn waits for "use").
	cMgr.DisableDirect()
	lMgr.DisableDirect()

	select {
	case <-directClosed:
	case <-time.After(2 * time.Second):
		t.Fatal("in-flight direct handshake did not abort promptly on DisableDirect")
	}
	close(pingRelease)

	// Calling attachPeer directly with direct=true while disabled must close and refuse it.
	dHere, dThere := net.Pipe()
	defer dThere.Close()
	if err := cMgr.attachPeer("peerl", "nodel", dHere, true, true); err != nil {
		t.Fatalf("attachPeer returned unexpected error: %v", err)
	}
	if up, path, _, _ := cMgr.PeerInfo("peerl"); !up || path != "public" {
		t.Fatalf("dialer expected to stay public after disable, got up=%v path=%q", up, path)
	}
	if up, path, _, _ := lMgr.PeerInfo("peerc"); !up || path != "public" {
		t.Fatalf("listener expected to stay public after disable, got up=%v path=%q", up, path)
	}

	// Also verify serveConn closes an unhanded accepted conn immediately on DisableDirect.
	if _, err := lMgr.EnableDirect(0); err != nil {
		t.Fatal(err)
	}
	lDirect.mu.Lock()
	addr2 := lDirect.boundAddrs[0]
	lDirect.mu.Unlock()
	rawConn, err := net.DialTimeout("tcp", addr2, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	tc := tls.Client(rawConn, &tls.Config{MinVersion: tls.VersionTLS13, InsecureSkipVerify: true})
	defer tc.Close()
	if err := tc.Handshake(); err != nil {
		t.Fatal(err)
	}
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		var buf [1]byte
		_, _ = tc.Read(buf[:])
	}()
	lMgr.DisableDirect()
	select {
	case <-readDone:
	case <-time.After(2 * time.Second):
		t.Fatal("serveConn unhanded connection was not closed promptly on DisableDirect")
	}
}

func TestDirectOfferValidationAndLimits(t *testing.T) {
	m, err := New("", fakeLocal{}, t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()

	pL, pC := net.Pipe()
	srv, err := yamux.Server(pC, yamuxConfig(t.Logf))
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	next := m.peerNext()
	go func() { _ = m.attachPeer("peerl", "nodel", pL, true, false) }()
	<-next

	d := m.ensureDirect()
	var calls atomic.Int32
	block := make(chan struct{})
	started := make(chan struct{}, 8)
	d.mu.Lock()
	d.dialCandidate = func(ctx context.Context, addr string) (net.Conn, error) {
		calls.Add(1)
		started <- struct{}{}
		select {
		case <-block:
		case <-ctx.Done():
		}
		return nil, errors.New("blocked")
	}
	d.mu.Unlock()

	if _, err := m.EnableDirect(0); err != nil {
		t.Fatal(err)
	}
	key := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	cert := base64.RawURLEncoding.EncodeToString(make([]byte, sha256.Size))

	// Non-IP, public IP, link-local, and port-0 candidates are rejected.
	for _, bad := range []string{"example.com:8080", "8.8.8.8:8080", "169.254.169.254:80", "127.0.0.1:0"} {
		if err := m.HandleDirect("peerl", DirectMsg{V: DirectVersion, ID: "bad-" + bad, Addrs: []string{bad}, Key: key, Cert: cert}); err == nil {
			t.Fatalf("expected invalid candidate %q to be rejected", bad)
		}
	}

	// Valid offers respect dedupe and per-peer concurrency cap (directMaxDialsPerPeer = 2).
	for _, id := range []string{"o1", "o1", "o2", "o3"} {
		if err := m.HandleDirect("peerl", DirectMsg{V: DirectVersion, ID: id, Addrs: []string{"127.0.0.1:1"}, Key: key, Cert: cert}); err != nil {
			t.Fatalf("HandleDirect(%s): %v", id, err)
		}
	}
	for range 2 {
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("expected 2 concurrent dials to start")
		}
	}
	time.Sleep(30 * time.Millisecond)
	if got := calls.Load(); got != 2 {
		t.Fatalf("expected dedupe and per-peer cap to allow 2 dials, got %d", got)
	}
	close(block)
	for deadline := time.Now().Add(2 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		d.mu.Lock()
		active := d.totalDials
		d.mu.Unlock()
		if active == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("active dials leaked: %d", active)
		}
	}
}

func TestPeerDrainSetsDrainingAndRetriesReplacedConn(t *testing.T) {
	noopLog := func(string, ...any) {}
	m, err := New("", fakeLocal{}, noopLog)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()

	// Verify draining is set before GoAway closes the session.
	p1, p2 := net.Pipe()
	s1, err := yamux.Client(p1, yamuxConfig(noopLog))
	if err != nil {
		t.Fatal(err)
	}
	s2, err := yamux.Server(p2, yamuxConfig(noopLog))
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	go func() { _, _ = s2.Accept() }()
	old := newPeerConn(s1, "n1", false, netip.Addr{})
	stop := make(chan struct{})
	old.drain(stop)
	old.mu.Lock()
	draining := old.draining
	old.mu.Unlock()
	if !draining || !s1.IsClosed() {
		t.Fatalf("expected draining=true and closed session, got draining=%v closed=%v", draining, s1.IsClosed())
	}

	// Verify PeerDial retries on replacement if old.s.Open() fails right after swap.
	p3, p4 := net.Pipe()
	s3, err := yamux.Client(p3, yamuxConfig(noopLog))
	if err != nil {
		t.Fatal(err)
	}
	defer s3.Close()
	s4, err := yamux.Server(p4, yamuxConfig(noopLog))
	if err != nil {
		t.Fatal(err)
	}
	defer s4.Close()
	go func() {
		if c, aerr := s4.Accept(); aerr == nil {
			defer c.Close()
			_, _ = io.WriteString(c, "ok")
		}
	}()
	next := newPeerConn(s3, "n1", true, netip.Addr{})
	m.peers.mu.Lock()
	if m.peers.conns == nil {
		m.peers.conns = map[string]*peerConn{}
	}
	m.peers.conns["app1"] = next
	m.peers.mu.Unlock()
	conn, err := m.PeerDial(t.Context(), "app1")
	if err != nil {
		t.Fatalf("PeerDial: %v", err)
	}
	defer conn.Close()
	if b, rerr := io.ReadAll(conn); rerr != nil || string(b) != "ok" {
		t.Fatalf("PeerDial stream: %q %v", b, rerr)
	}
}

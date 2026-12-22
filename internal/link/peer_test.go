package link

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hashicorp/yamux"
)

// Of two connections with an Iridium, the one dialed by the smaller node ID is kept, whichever
// came first; one dialed again by the same side takes the place of its last.
func TestPeerOneConnection(t *testing.T) {
	m, err := New("", fakeLocal{}, t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	attach := func(dialer string) *yamux.Session {
		here, there := net.Pipe()
		other, err := yamux.Client(there, yamuxConfig(t.Logf))
		if err != nil {
			t.Fatal(err)
		}
		go func() { _ = m.AttachPeer("peer", dialer, here, false) }()
		return other
	}
	kept := func() string {
		for end := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			m.peers.mu.Lock()
			pc := m.peers.conns["peer"]
			m.peers.mu.Unlock()
			if pc != nil && !pc.s.IsClosed() {
				return pc.dialer
			}
			if time.Now().After(end) {
				t.Fatal("no connection")
			}
		}
	}
	gone := func(s *yamux.Session) {
		t.Helper()
		select {
		case <-s.CloseChan():
		case <-time.After(5 * time.Second):
			t.Fatal("not closed")
		}
	}
	b := attach("bbbb")
	if kept() != "bbbb" {
		t.Fatal("the first")
	}
	c := attach("cccc") // dialed by a larger ID: goes
	gone(c)
	if kept() != "bbbb" || !m.PeerUp("peer") {
		t.Fatal("bbbb not kept over cccc")
	}
	a := attach("aaaa") // a smaller one: takes its place
	gone(b)
	if kept() != "aaaa" {
		t.Fatal("aaaa not kept")
	}
	again := attach("aaaa") // the same side again: the new one
	gone(a)
	again.Close()
	for end := time.Now().Add(5 * time.Second); m.PeerUp("peer"); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("still up, its connection gone")
		}
	}
}

// Even when the public address answers HTTP, a paired request uses the peer or fails offline.
func TestPeerTransport(t *testing.T) {
	m, err := New("", fakeLocal{}, t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	var direct atomic.Int32
	public := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		direct.Add(1)
		_, _ = io.WriteString(w, "public")
	}))
	defer public.Close()
	l, err := Check(NewLink{URL: public.URL, Token: "ir_x"})
	if err != nil {
		t.Fatal(err)
	}
	l.App = "peer"
	v, err := m.Add(l)
	if err != nil {
		t.Fatal(err)
	}
	get := func() (string, error) {
		t.Helper()
		resp, err := m.Fetch(t.Context(), v.ID, "/v1/hello", nil, nil)
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		return string(b), err
	}
	offline := func() {
		t.Helper()
		if m.Online(v.ID) || m.List()[0].Connected {
			t.Fatal("online without a peer connection")
		}
		if got, err := get(); !errors.Is(err, ErrOffline) {
			t.Fatalf("without peer: got %q, error %v", got, err)
		}
		if hits := direct.Load(); hits != 0 {
			t.Fatalf("made %d direct requests", hits)
		}
	}
	offline()

	here, there := net.Pipe()
	other, err := yamux.Server(there, yamuxConfig(t.Logf))
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	go func() {
		_ = http.Serve(other, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, "on it "+r.URL.Path)
		}))
	}()
	next, done := m.peerNext(), make(chan error, 1)
	go func() { done <- m.AttachPeer("peer", "aaaa", here, true) }()
	select {
	case <-next:
	case <-time.After(5 * time.Second):
		t.Fatal("peer did not connect")
	}
	if !m.Online(v.ID) || !m.List()[0].Connected {
		t.Fatal("offline with a peer connection")
	}
	if got, err := get(); err != nil || got != "on it /v1/hello" {
		t.Fatalf("on the connection: %q %v", got, err)
	}
	other.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("peer did not disconnect")
	}
	offline()
}

// An app rename must end even a connection the peer dialed: the other end cannot
// keep using a connection whose requests would arrive under the old identity.
func TestPeerRename(t *testing.T) {
	m, err := New("", fakeLocal{}, t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	here, there := net.Pipe()
	defer there.Close()
	next, done := m.peerNext(), make(chan error, 1)
	go func() { done <- m.AttachPeer("old", "node", here, false) }()
	select {
	case <-next:
	case <-time.After(5 * time.Second):
		t.Fatal("peer did not connect")
	}
	// This side has no outgoing link: there is no runner to cancel.
	if _, err := m.RenameApp("old", "new"); err != nil {
		t.Fatal(err)
	}
	if m.PeerUp("old") {
		t.Fatal("the renamed app's incoming connection is still up")
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("peer did not disconnect")
	}
}

// Direct connections replace public ones regardless of dialer ID while letting in-flight streams
// finish; new streams go straight onto direct. A public arrival probes an existing direct link
// first, keeping it if responsive and replacing it if the probe fails. Same-path direct ties
// keep the smaller dialer ID.
func TestPeerPathPriorityAndDrain(t *testing.T) {
	oldProbe, oldDrain := probeTimeout, peerDrainWait
	probeTimeout = 80 * time.Millisecond
	peerDrainWait = 5 * time.Second
	t.Cleanup(func() {
		probeTimeout = oldProbe
		peerDrainWait = oldDrain
	})

	m, err := New("", fakeLocal{}, t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	attach := func(dialer string, direct bool) (*yamux.Session, <-chan struct{}) {
		here, there := net.Pipe()
		other, err := yamux.Client(there, yamuxConfig(t.Logf))
		if err != nil {
			t.Fatal(err)
		}
		next := m.peerNext()
		go func() { _ = m.attachPeer("peer", dialer, here, false, direct) }()
		return other, next
	}
	waitCh := func(ch <-chan struct{}, msg string) {
		t.Helper()
		select {
		case <-ch:
		case <-time.After(5 * time.Second):
			t.Fatal(msg)
		}
	}

	// Start with public connection from smaller dialer "aaaa".
	pub, next := attach("aaaa", false)
	defer pub.Close()
	waitCh(next, "public not attached")
	if up, path, _, _ := m.PeerInfo("peer"); !up || path != "public" {
		t.Fatalf("got up=%v path=%q, want true/public", up, path)
	}

	// Open an in-flight stream on public before upgrading.
	streamOpened := make(chan struct{})
	releaseStream := make(chan struct{})
	go func() {
		c, err := pub.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		close(streamOpened)
		<-releaseStream
		_, _ = io.WriteString(c, "finished")
	}()
	inFlight, err := m.PeerDial(t.Context(), "peer")
	if err != nil {
		t.Fatal(err)
	}
	waitCh(streamOpened, "public stream not accepted")

	// Direct from a LARGER dialer "zzzz" replaces public immediately without killing inFlight.
	dir1, next := attach("zzzz", true)
	defer dir1.Close()
	waitCh(next, "direct did not replace public")
	if up, path, _, _ := m.PeerInfo("peer"); !up || path != "direct" {
		t.Fatalf("got up=%v path=%q, want true/direct", up, path)
	}

	// New stream goes on direct while public is draining.
	dirStream := make(chan struct{})
	go func() {
		c, err := dir1.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		close(dirStream)
		_, _ = io.WriteString(c, "direct")
	}()
	dconn, err := m.PeerDial(t.Context(), "peer")
	if err != nil {
		t.Fatal(err)
	}
	waitCh(dirStream, "new stream did not go onto direct")
	db, _ := io.ReadAll(dconn)
	dconn.Close()
	if string(db) != "direct" {
		t.Fatalf("direct read = %q", db)
	}

	// Public must still be open until the in-flight stream closes.
	select {
	case <-pub.CloseChan():
		t.Fatal("public closed before in-flight stream finished")
	default:
	}
	close(releaseStream)
	pb, err := io.ReadAll(inFlight)
	inFlight.Close()
	if err != nil || string(pb) != "finished" {
		t.Fatalf("in-flight read = %q, err = %v", pb, err)
	}
	waitCh(pub.CloseChan(), "public did not close after drain")

	// Same-path tie: smaller dialer "yyyy" replaces "zzzz", larger "zzzz" is dropped.
	dirY, next := attach("yyyy", true)
	defer dirY.Close()
	waitCh(next, "smaller direct did not win")
	waitCh(dir1.CloseChan(), "old direct did not close")
	dirBigger, _ := attach("zzzz", true)
	waitCh(dirBigger.CloseChan(), "larger direct was not rejected")

	// Responsive direct rejects incoming public.
	pubRejected, _ := attach("0000", false)
	waitCh(pubRejected.CloseChan(), "public was not rejected while direct is alive")
	if up, path, _, _ := m.PeerInfo("peer"); !up || path != "direct" {
		t.Fatalf("got up=%v path=%q, want true/direct", up, path)
	}

	// Unresponsive direct (raw pipe that stops reading) is replaced by public after probe timeout.
	rawHere, rawThere := net.Pipe()
	defer rawThere.Close()
	next = m.peerNext()
	go func() { _ = m.attachPeer("peer", "aaaa", rawHere, false, true) }()
	waitCh(next, "raw direct did not attach")
	pubTakeover, next := attach("cccc", false)
	defer pubTakeover.Close()
	waitCh(next, "public did not take over dead direct")
	if up, path, _, _ := m.PeerInfo("peer"); !up || path != "public" {
		t.Fatalf("got up=%v path=%q, want true/public", up, path)
	}
}

// Closing the replacement session while the old session is still draining an in-flight stream
// stops the drain immediately instead of waiting out peerDrainWait (keeping drivePeer from stalling).
func TestPeerDrainStopsWhenReplacementCloses(t *testing.T) {
	oldDrain := peerDrainWait
	peerDrainWait = 10 * time.Second
	t.Cleanup(func() { peerDrainWait = oldDrain })

	m, err := New("", fakeLocal{}, t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	attach := func(dialer string, direct bool) (*yamux.Session, <-chan struct{}, <-chan struct{}) {
		here, there := net.Pipe()
		other, err := yamux.Client(there, yamuxConfig(t.Logf))
		if err != nil {
			t.Fatal(err)
		}
		next := m.peerNext()
		done := make(chan struct{})
		go func() {
			_ = m.attachPeer("peer", dialer, here, false, direct)
			close(done)
		}()
		return other, next, done
	}

	pub, nextPub, pubDone := attach("aaaa", false)
	defer pub.Close()
	select {
	case <-nextPub:
	case <-time.After(5 * time.Second):
		t.Fatal("public not attached")
	}

	streamOpened := make(chan struct{})
	releaseStream := make(chan struct{})
	defer close(releaseStream)
	go func() {
		c, err := pub.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		close(streamOpened)
		<-releaseStream
	}()
	st, err := m.PeerDial(context.Background(), "peer")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	select {
	case <-streamOpened:
	case <-time.After(5 * time.Second):
		t.Fatal("in-flight stream did not open")
	}

	dir, nextDir, _ := attach("bbbb", true)
	select {
	case <-nextDir:
	case <-time.After(5 * time.Second):
		t.Fatal("direct not attached")
	}
	_ = dir.Close()
	select {
	case <-pubDone:
	case <-time.After(2 * time.Second):
		t.Fatal("draining public session did not close promptly after replacement closed")
	}
}

func TestPeerDialReconnectGrace(t *testing.T) {
	m, err := New(filepath.Join(t.TempDir(), FileName), fakeLocal{}, t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	tr, ok := m.hc.Transport.(*http.Transport)
	if !ok || !tr.DisableKeepAlives {
		t.Fatalf("link http.Transport must set DisableKeepAlives=true, got %+v", m.hc.Transport)
	}
	if cfg := yamuxConfig(t.Logf); cfg.MaxStreamWindowSize != 2<<20 {
		t.Fatalf("yamux MaxStreamWindowSize = %d, want %d", cfg.MaxStreamWindowSize, 2<<20)
	}

	if _, err := m.Add(Link{ID: "peer-id", Name: "peer", App: "peer", Token: "tok", URL: "http://127.0.0.1:1"}); err != nil {
		t.Fatal(err)
	}
	m.Start()
	defer m.Close()

	// Attach the peer session 80ms after PeerDial starts; PeerDial should wait and succeed instead of returning ErrOffline.
	here, there := net.Pipe()
	other, err := yamux.Client(there, yamuxConfig(t.Logf))
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	go func() {
		for {
			c, err := other.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				var hdr [4]byte
				if _, err := io.ReadFull(c, hdr[:]); err == nil && string(hdr[:]) == "PING" {
					_, _ = io.WriteString(c, "reconnected")
				}
			}(c)
		}
	}()
	go func() {
		time.Sleep(80 * time.Millisecond)
		_ = m.AttachPeer("peer", "aaaa", here, true)
	}()

	conn, err := m.PeerDial(t.Context(), "peer")
	if err != nil {
		t.Fatalf("PeerDial during reconnect grace failed: %v", err)
	}
	if _, err := io.WriteString(conn, "PING"); err != nil {
		_ = conn.Close()
		t.Fatalf("write after reconnect failed: %v", err)
	}
	got, err := io.ReadAll(conn)
	_ = conn.Close()
	if err != nil || string(got) != "reconnected" {
		t.Fatalf("read after reconnect = %q, err = %v", got, err)
	}

	// Offline peer with an expiring context respects ctx.Done() promptly and returns ErrOffline.
	_ = other.Close()
	shortCtx, cancel := context.WithTimeout(t.Context(), 40*time.Millisecond)
	defer cancel()
	if _, err := m.PeerDial(shortCtx, "peer"); !errors.Is(err, ErrOffline) {
		t.Fatalf("PeerDial on expired grace ctx = %v, want ErrOffline", err)
	}
}

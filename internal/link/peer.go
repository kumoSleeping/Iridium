package link

// One connection with each Iridium linked (kumo #988, 2026-12-11; docs/link.md "连接"): a WebSocket
// or an authenticated LAN/loopback TLS connection, either side's to dial, carrying yamux streams,
// each a plain HTTP connection either way. What a link does of the other one goes on a stream of
// it where it is up; the other side's requests come in on streams too, served as that Iridium's
// app's (PeerServer). Its being up is the one way to tell whether that Iridium is reached.
//
// Between paths, direct always beats public. When a public connection arrives while a direct one
// is up, the direct connection is probed first and replaced only if it fails to answer. Between
// two connections on the same path, the one dialed by the smaller node ID is kept; one dialed
// again by the same side takes the place of its last.

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/hashicorp/yamux"

	"github.com/kumoSleeping/iridium/internal/handoff"
	"github.com/kumoSleeping/iridium/internal/netproxy"
)

// PeerPath is where an Iridium dials another for their connection.
const PeerPath = "/v1/internal/link/peer"

// PeerDialerHeader gives both ends the same node ID for choosing between simultaneous dials.
// The receiver still authenticates the connection as the TOKEN's app.
const PeerDialerHeader = "X-Iridium-Peer-Dialer"

// PeerServer is this Iridium serving the requests another one (app here) sends on their
// connection: l gives each stream as a connection, till it ends.
type PeerServer interface {
	ServePeer(app string, l net.Listener)
}

var (
	// peerKeepAlive: how often yamux pings a public connection (a proxy closes one silent too long).
	peerKeepAlive = 15 * time.Second
	// directKeepAlive: shorter keep-alive for direct LAN/loopback links.
	directKeepAlive = 5 * time.Second
	// probeTimeout: how long to wait for a direct connection's ping when a public dial arrives.
	probeTimeout = 2 * time.Second
	// peerDrainWait: how long an upgraded public connection waits for in-flight streams to finish.
	peerDrainWait = 5 * time.Second
	// peerReconnectWait: how long PeerDial waits for a running Link to reconnect before ErrOffline.
	peerReconnectWait = 2500 * time.Millisecond
)

type peerConn struct {
	s         *yamux.Session
	dialer    string // the node ID of the side that dialed it
	direct    bool
	localIP   netip.Addr
	attached  time.Time
	latencyMs atomic.Int64

	mu        sync.Mutex
	streams   int
	draining  bool
	drained   chan struct{}
	direct404 atomic.Bool
}

func newPeerConn(s *yamux.Session, dialer string, direct bool, localIP netip.Addr) *peerConn {
	return &peerConn{
		s:        s,
		dialer:   dialer,
		direct:   direct,
		localIP:  localIP,
		attached: time.Now(),
		drained:  make(chan struct{}),
	}
}

func (pc *peerConn) decStream() {
	pc.mu.Lock()
	pc.streams--
	done := pc.draining && pc.streams == 0
	pc.mu.Unlock()
	if done {
		close(pc.drained)
	}
}

func (pc *peerConn) drain(stop <-chan struct{}) {
	pc.mu.Lock()
	if pc.draining {
		pc.mu.Unlock()
		return
	}
	pc.draining = true
	empty := pc.streams == 0
	pc.mu.Unlock()
	_ = pc.s.GoAway()
	if !empty {
		timer := time.NewTimer(peerDrainWait)
		select {
		case <-pc.drained:
			timer.Stop()
		case <-pc.s.CloseChan():
			timer.Stop()
		case <-stop:
			timer.Stop()
		case <-timer.C:
		}
	}
	_ = pc.s.Close()
}

type trackedListener struct {
	*yamux.Session
	pc *peerConn
}

func (l trackedListener) Accept() (net.Conn, error) {
	c, err := l.Session.Accept()
	if err != nil {
		return nil, err
	}
	l.pc.mu.Lock()
	l.pc.streams++
	l.pc.mu.Unlock()
	return &trackedStream{Conn: c, pc: l.pc}, nil
}

type trackedStream struct {
	net.Conn
	pc   *peerConn
	once sync.Once
}

func (s *trackedStream) Close() error {
	s.once.Do(s.pc.decStream)
	return s.Conn.Close()
}

// peers is the connections, by the other Iridium's app here.
type peers struct {
	mu    sync.Mutex
	conns map[string]*peerConn
	// next is closed as a connection comes up (and made anew): what waits to dial that Iridium
	// again dials at once (dial, driveSessions).
	next chan struct{}
	// wake is closed when an outbound dial finds no live session so drivePeer breaks out of backoff.
	wake     chan struct{}
	direct   *directManager
	updating map[string]*updatingEntry
}

// peerNext is closed as the next connection comes up.
func (m *Manager) peerNext() <-chan struct{} {
	m.peers.mu.Lock()
	defer m.peers.mu.Unlock()
	if m.peers.next == nil {
		m.peers.next = make(chan struct{})
	}
	return m.peers.next
}

// peerWake is closed when an outbound dial requests an immediate reconnect attempt.
func (m *Manager) peerWake() <-chan struct{} {
	m.peers.mu.Lock()
	defer m.peers.mu.Unlock()
	if m.peers.wake == nil {
		m.peers.wake = make(chan struct{})
	}
	return m.peers.wake
}

func (m *Manager) wakePeer() {
	m.peers.mu.Lock()
	w := m.peers.wake
	if w != nil {
		m.peers.wake = make(chan struct{})
	}
	m.peers.mu.Unlock()
	if w != nil {
		close(w)
	}
}

func (m *Manager) hasApp(app string) bool {
	if m == nil || app == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stop == nil || m.ctx == nil || m.ctx.Err() != nil {
		return false
	}
	for _, l := range m.links {
		if l.App == app && m.run[l.ID] != nil {
			return true
		}
	}
	return false
}

const peerAppHost = ".app.invalid"

// peerDial opens an HTTP stream to the Link named by the transport address (Link.addr or app).
func (m *Manager) peerDial(ctx context.Context, _, addr string) (net.Conn, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, ErrOffline
	}
	if app, ok := strings.CutSuffix(host, peerAppHost); ok {
		return m.PeerDial(ctx, app)
	}
	id, ok := strings.CutSuffix(host, peerHost)
	if !ok {
		return nil, ErrOffline
	}
	l, ok := m.get(id)
	if !ok || l.App == "" {
		return nil, ErrOffline
	}
	return m.PeerDial(ctx, l.App)
}

// transport serves requests to paired Iridiums exclusively over their peer connections.
func (m *Manager) transport() *http.Transport {
	t := netproxy.CloneDefault()
	t.Proxy = nil
	t.DialContext = m.peerDial
	t.ForceAttemptHTTP2 = false
	t.DisableKeepAlives = true
	return t
}

func yamuxConfig(logf func(string, ...any)) *yamux.Config {
	return yamuxConfigFor(logf, peerKeepAlive)
}

func yamuxConfigFor(logf func(string, ...any), keepAlive time.Duration) *yamux.Config {
	cfg := yamux.DefaultConfig()
	cfg.KeepAliveInterval = keepAlive
	cfg.MaxStreamWindowSize = 2 << 20
	cfg.LogOutput = nil
	cfg.Logger = yamuxLog{logf}
	return cfg
}

type yamuxLog struct{ logf func(string, ...any) }

func (l yamuxLog) Print(v ...any)                 { l.logf("link: connection: %v", v...) }
func (l yamuxLog) Printf(format string, v ...any) { l.logf("link: connection: "+format, v...) }
func (l yamuxLog) Println(v ...any)               { l.logf("link: connection: %v", v...) }

func localAddrIP(addr net.Addr) netip.Addr {
	if addr == nil {
		return netip.Addr{}
	}
	if ta, ok := addr.(*net.TCPAddr); ok {
		if ip, ok := netip.AddrFromSlice(ta.IP); ok {
			return ip.Unmap()
		}
	}
	if host, _, err := net.SplitHostPort(addr.String()); err == nil {
		if ip, err := netip.ParseAddr(host); err == nil {
			return ip.Unmap()
		}
	}
	return netip.Addr{}
}

func probeSession(s *yamux.Session, timeout time.Duration) bool {
	done := make(chan error, 1)
	go func() {
		_, err := s.Ping()
		done <- err
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case err := <-done:
		return err == nil
	case <-s.CloseChan():
		return false
	case <-timer.C:
		return false
	}
}

// AttachPeer serves c, a public connection with Iridium app here dialed by the node dialer, till
// it ends or another takes its place: client, this side dialed it. Its streams in are served.
func (m *Manager) AttachPeer(app, dialer string, c net.Conn, client bool) error {
	return m.attachPeer(app, dialer, c, client, false)
}

func (m *Manager) attachPeer(app, dialer string, c net.Conn, client, direct bool) error {
	keepAlive := peerKeepAlive
	if direct {
		keepAlive = directKeepAlive
	}
	cfg := yamuxConfigFor(m.logf, keepAlive)
	var s *yamux.Session
	var err error
	if client {
		s, err = yamux.Client(c, cfg)
	} else {
		s, err = yamux.Server(c, cfg)
	}
	if err != nil {
		c.Close()
		return err
	}
	pc := newPeerConn(s, dialer, direct, localAddrIP(c.LocalAddr()))
	var (
		was   *peerConn
		drain bool
		next  chan struct{}
	)
	for {
		m.peers.mu.Lock()
		if m.peers.conns == nil {
			m.peers.conns = map[string]*peerConn{}
		}
		was = m.peers.conns[app]
		probeFailed := false
		if was != nil && !was.s.IsClosed() {
			if !direct && was.direct {
				// Probe the existing direct connection outside the lock: a peer that left the LAN
				// dials public immediately while this end's direct session still looks open.
				m.peers.mu.Unlock()
				if probeSession(was.s, probeTimeout) {
					s.Close()
					return nil
				}
				m.peers.mu.Lock()
				if m.peers.conns[app] != was {
					m.peers.mu.Unlock()
					continue
				}
				probeFailed = true
			} else if direct == was.direct && was.dialer != dialer && was.dialer < dialer {
				// Same path: the smaller dialer ID wins.
				m.peers.mu.Unlock()
				s.Close()
				return nil
			}
		}
		if direct {
			// Check direct state while holding peers.mu (lock order: peers.mu -> d.mu) so a
			// handshake finishing after DisableDirect cannot slip past its sweep of active conns.
			if d := m.peers.direct; d != nil && !d.enabled() {
				m.peers.mu.Unlock()
				s.Close()
				return nil
			}
		}
		drain = was != nil && !was.s.IsClosed() && !probeFailed && ((direct && !was.direct) || (direct == was.direct && was.dialer != dialer))
		m.peers.conns[app] = pc
		m.clearUpdatingLocked(app)
		next = m.peers.next
		m.peers.next = make(chan struct{})
		m.peers.mu.Unlock()
		break
	}
	if was != nil {
		if drain {
			go was.drain(pc.s.CloseChan())
		} else {
			was.s.Close()
		}
	}
	if next != nil {
		close(next)
	}
	// Idle streams on the last connection go: the next request takes this one.
	m.tr.CloseIdleConnections()
	m.changed()
	if d := m.directMgr(); d != nil {
		if direct {
			d.onDirectUp(app)
		} else {
			d.onPublicUp(app)
		}
	}
	go m.measureLatency(pc, keepAlive)
	if srv, ok := m.local.(PeerServer); ok {
		go srv.ServePeer(app, trackedListener{Session: s, pc: pc})
	}
	<-s.CloseChan()
	m.peers.mu.Lock()
	current := m.peers.conns[app] == pc
	if current {
		delete(m.peers.conns, app)
	}
	m.peers.mu.Unlock()
	m.tr.CloseIdleConnections()
	m.changed()
	if current && direct {
		if d := m.directMgr(); d != nil {
			d.onDirectDown(app, time.Since(pc.attached))
		}
	}
	return nil
}

func (m *Manager) measureLatency(pc *peerConn, every time.Duration) {
	ping := func() bool {
		rtt, err := pc.s.Ping()
		if err != nil {
			return false
		}
		pc.latencyMs.Store(max(int64(1), rtt.Milliseconds()))
		return true
	}
	if !ping() {
		return
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-pc.s.CloseChan():
			return
		case <-t.C:
			if !ping() {
				return
			}
		}
	}
}

// PeerInfo reports whether app is connected, its path ("direct" or "public"), its latest
// measured latency in milliseconds (0 if not yet measured), and the local IP of the socket.
func (m *Manager) PeerInfo(app string) (up bool, path string, latency int64, localIP netip.Addr) {
	if m == nil {
		return false, "", 0, netip.Addr{}
	}
	m.peers.mu.Lock()
	pc := m.peers.conns[app]
	m.peers.mu.Unlock()
	if pc == nil || pc.s.IsClosed() {
		return false, "", 0, netip.Addr{}
	}
	path = "public"
	if pc.direct {
		path = "direct"
	}
	return true, path, pc.latencyMs.Load(), pc.localIP
}

// PeerUp: a connection with Iridium app here is up.
func (m *Manager) PeerUp(app string) bool {
	return m.PeerGone(app) != nil
}

// Peers tells f each connection up: the other Iridium (its app here), and the node that dialed it.
func (m *Manager) Peers(f func(app, dialer string)) {
	m.peers.mu.Lock()
	defer m.peers.mu.Unlock()
	for app, pc := range m.peers.conns {
		if !pc.s.IsClosed() {
			f(app, pc.dialer)
		}
	}
}

// PeerDial opens a stream to Iridium app here, on their connection (ErrOffline: none up).
func (m *Manager) PeerDial(ctx context.Context, app string) (net.Conn, error) {
	var deadline time.Time
	for {
		next := m.peerNext()
		m.peers.mu.Lock()
		pc := m.peers.conns[app]
		m.peers.mu.Unlock()
		if pc == nil || pc.s.IsClosed() {
			if !m.hasApp(app) || peerReconnectWait <= 0 {
				return nil, ErrOffline
			}
			now := time.Now()
			if deadline.IsZero() {
				deadline = now.Add(peerReconnectWait)
				m.wakePeer()
			} else if !now.Before(deadline) {
				return nil, ErrOffline
			}
			timer := time.NewTimer(time.Until(deadline))
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, fmt.Errorf("%w: %w", ErrOffline, ctx.Err())
			case <-timer.C:
				return nil, ErrOffline
			case <-next:
				timer.Stop()
				continue
			}
		}
		pc.mu.Lock()
		if pc.draining {
			pc.mu.Unlock()
			m.peers.mu.Lock()
			same := m.peers.conns[app] == pc
			m.peers.mu.Unlock()
			if !same {
				continue
			}
			return nil, ErrOffline
		}
		pc.streams++
		pc.mu.Unlock()
		c, err := pc.s.Open()
		if err != nil {
			pc.decStream()
			m.peers.mu.Lock()
			cur := m.peers.conns[app]
			if cur == pc && pc.s.IsClosed() {
				delete(m.peers.conns, app)
			}
			replaced := cur != pc
			m.peers.mu.Unlock()
			if replaced || (pc.s.IsClosed() && m.hasApp(app) && peerReconnectWait > 0) {
				continue
			}
			return nil, fmt.Errorf("%w: %w", ErrOffline, err)
		}
		return &trackedStream{Conn: c, pc: pc}, nil
	}
}

// drivePeer keeps a connection with link id's Iridium up till ctx ends: while one is up (either
// side's) it waits for its end; else it dials, again less and less often as that fails. An
// Iridium with no such route (older) is asked again once a minute.
func (m *Manager) drivePeer(ctx context.Context, id string) {
	said := ""
	fastWait := 50 * time.Millisecond
	for wait := time.Second; ctx.Err() == nil; {
		l, ok := m.get(id)
		if !ok || l.URL == "" {
			return // none to dial: it dials in
		}
		if gone := m.PeerGone(l.App); gone != nil {
			select {
			case <-ctx.Done():
			case <-gone:
			}
			wait = time.Second
			fastWait = 50 * time.Millisecond
			continue
		}
		wake := m.peerWake()
		ws, resp, err := websocket.Dial(ctx, wsURL(l.URL)+PeerPath, &websocket.DialOptions{
			HTTPHeader: http.Header{"Authorization": {"Bearer " + l.Token}, PeerDialerHeader: {m.local.Node()}}})
		switch {
		case err == nil:
			ws.SetReadLimit(-1)
			if l.App == "" {
				// A manually supplied TOKEN has no pairing response naming the peer.
				var app string
				app, err = m.local.Peer("", l.Name)
				m.peerTaken(id, err)
				if err != nil {
					ws.CloseNow()
					wait = min(wait*2, BackoffMax)
					break
				}
				if !m.change(id, true, func(l *Link) { l.App = app }) {
					ws.CloseNow()
					return
				}
				l.App = app
			}
			said, wait = "", time.Second
			next := m.peerNext()
			attached := time.Now()
			_ = m.AttachPeer(l.App, m.local.Node(), websocket.NetConn(ctx, ws, websocket.MessageBinary), true)
			if time.Since(attached) >= time.Second || m.PeerGone(l.App) != nil {
				fastWait = 50 * time.Millisecond
				continue
			}
			select {
			case <-ctx.Done():
			case <-next:
				fastWait = 50 * time.Millisecond
			case <-m.peerWake():
				fastWait = 50 * time.Millisecond
			case <-time.After(fastWait):
				fastWait = min(fastWait*2, time.Second)
			}
			continue
		case handoff.Starting(resp):
			if l.App != "" {
				m.MarkUpdating(l.App)
			}
			wait = time.Second
		case resp != nil && resp.StatusCode == http.StatusNotFound:
			wait = time.Minute // an older Iridium: offline until it upgrades
		default:
			if l.App != "" && m.PeerUpdating(l.App) {
				wait = time.Second
			} else {
				wait = min(wait*2, BackoffMax)
			}
		}
		if ctx.Err() == nil && err.Error() != said {
			said = err.Error()
			m.logf("link %s: connection: %v", id, err)
		}
		select {
		case <-ctx.Done():
		case <-wake:
			wait = time.Second
		case <-time.After(wait):
		}
	}
}

// PeerGone is closed as the connection with Iridium app up now ends; nil: none up.
func (m *Manager) PeerGone(app string) <-chan struct{} {
	if m == nil {
		return nil
	}
	m.peers.mu.Lock()
	defer m.peers.mu.Unlock()
	if pc := m.peers.conns[app]; pc != nil && !pc.s.IsClosed() {
		return pc.s.CloseChan()
	}
	return nil
}

// closePeer ends a connection by its local app ID, regardless of which side dialed it.
func (m *Manager) closePeer(app string) {
	m.peers.mu.Lock()
	pc := m.peers.conns[app]
	m.peers.mu.Unlock()
	if pc != nil {
		pc.s.Close()
	}
}

func (m *Manager) markDirect404(app string) {
	m.peers.mu.Lock()
	pc := m.peers.conns[app]
	m.peers.mu.Unlock()
	if pc != nil && !pc.direct {
		pc.direct404.Store(true)
	}
}

func (m *Manager) isDirect404(app string) bool {
	m.peers.mu.Lock()
	pc := m.peers.conns[app]
	m.peers.mu.Unlock()
	return pc != nil && pc.direct404.Load()
}

// closePeers ends every connection and stops the direct listener (Close).
func (m *Manager) closePeers() {
	m.peers.mu.Lock()
	d := m.peers.direct
	cs := make([]*peerConn, 0, len(m.peers.conns))
	for _, pc := range m.peers.conns {
		cs = append(cs, pc)
	}
	for app, e := range m.peers.updating {
		if e != nil && e.timer != nil {
			e.timer.Stop()
		}
		delete(m.peers.updating, app)
	}
	m.peers.mu.Unlock()
	if d != nil {
		d.stop()
	}
	for _, pc := range cs {
		_ = pc.s.GoAway()
		pc.s.Close()
	}
}

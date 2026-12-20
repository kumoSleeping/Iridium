// Package netproxy routes outbound HTTP and WebSocket connections through
// github.com/egoist/mygo/netproxy on Windows, macOS, and Linux, adding two
// behaviors mygo/netproxy does not provide:
//
//  1. Falling back to a direct connection when dialing the proxy itself fails
//     (net.OpError Op == "proxyconnect") before any request body bytes are read.
//  2. On Windows, watching HKCU Internet Settings for proxy changes, closing
//     tracked external connections so long-lived streams reconnect at once, and
//     waiting out any still-valid 5-second mygo/netproxy cache entry before
//     resolving the new proxy.
package netproxy

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"weak"

	mynetproxy "github.com/egoist/mygo/netproxy"
)

// Replaced by tests.
var (
	proxyOf  = mynetproxy.Proxy
	cacheTTL = 5 * time.Second // must match unexported ttl in mygo/netproxy/netproxy.go; recheck when upgrading mygo
)

type proxyKey struct{}
type genKey struct{}

var errProxyChanged = errors.New("netproxy: system proxy configuration changed")

var baseDefault = http.DefaultTransport.(*http.Transport).Clone()

var (
	watchOnce  sync.Once
	globalSubs subscribers
	cacheState = proxyCache{
		lastLookup: map[string]time.Time{},
		staleUntil: map[string]time.Time{},
	}
)

type proxyCache struct {
	mu         sync.Mutex
	lastLookup map[string]time.Time
	staleUntil map[string]time.Time
}

func (c *proxyCache) markStale() {
	now := time.Now()
	c.mu.Lock()
	for k, ts := range c.lastLookup {
		if exp := ts.Add(cacheTTL + 20*time.Millisecond); exp.After(now) {
			c.staleUntil[k] = exp
		}
	}
	clear(c.lastLookup)
	c.mu.Unlock()
}

func (c *proxyCache) resolve(req *http.Request) (*url.URL, error) {
	local := isLocalHost(req.URL.Hostname())
	key := req.URL.Scheme + "://" + req.URL.Host

	if !local {
		c.mu.Lock()
		exp, stale := c.staleUntil[key]
		c.mu.Unlock()
		if stale {
			if wait := time.Until(exp); wait > 0 {
				timer := time.NewTimer(wait)
				select {
				case <-req.Context().Done():
					timer.Stop()
					return nil, req.Context().Err()
				case <-timer.C:
				}
			}
			c.mu.Lock()
			if cur, ok := c.staleUntil[key]; ok && cur.Equal(exp) {
				delete(c.staleUntil, key)
			}
			c.mu.Unlock()
		}
	}

	pu, err := proxyOf(req)
	if !local && err == nil {
		now := time.Now()
		c.mu.Lock()
		if len(c.lastLookup) >= 256 {
			clear(c.lastLookup)
		}
		c.lastLookup[key] = now
		c.mu.Unlock()
	}
	return pu, err
}

func onSystemProxyChanged() {
	cacheState.markStale()
	globalSubs.notify()
}

// CloneDefault returns a clean clone of the process's original
// http.DefaultTransport before Install replaces it with a wrapper.
func CloneDefault() *http.Transport {
	return baseDefault.Clone()
}

// Install replaces http.DefaultTransport with a system-proxy-aware wrapper on
// Windows, macOS, and Linux. After Install, http.DefaultTransport is no longer
// *http.Transport; mygo/netproxy.Transport() (used by mygo's updater,
// plugins/fetch, and plugins/websocket) asserts that type and would panic if
// any of them is enabled.
func Install() {
	http.DefaultTransport = Wrap(CloneDefault())
}

// Wrap wraps base with mygo/netproxy resolution, dead-proxy direct fallback,
// and (on Windows) external connection resets when system proxy settings change.
func Wrap(base *http.Transport) http.RoundTripper {
	watchOnce.Do(func() {
		watchChanges(onSystemProxyChanged)
	})
	baseDial := base.DialContext
	if baseDial == nil {
		baseDial = (&net.Dialer{}).DialContext
	}
	t := &transport{
		direct:  base.Clone(),
		proxy:   base.Clone(),
		dialing: map[*dialSlot]context.CancelFunc{},
		conns:   map[*trackedConn]struct{}{},
	}
	t.direct.Proxy = nil
	t.direct.DialContext = t.trackDial(baseDial, false)
	t.proxy.Proxy = func(r *http.Request) (*url.URL, error) {
		if u, ok := r.Context().Value(proxyKey{}).(*url.URL); ok {
			return u, nil
		}
		return nil, nil
	}
	t.proxy.DialContext = t.trackDial(baseDial, true)
	globalSubs.add(t)
	return t
}

type transport struct {
	direct *http.Transport
	proxy  *http.Transport

	gen     atomic.Uint64
	mu      sync.Mutex
	dialing map[*dialSlot]context.CancelFunc
	conns   map[*trackedConn]struct{}
}

type dialSlot struct{}

type trackedConn struct {
	net.Conn
	t    *transport
	once sync.Once
}

func (c *trackedConn) Close() error {
	c.once.Do(func() {
		c.t.mu.Lock()
		delete(c.t.conns, c)
		c.t.mu.Unlock()
	})
	return c.Conn.Close()
}

func (t *transport) trackDial(baseDial func(context.Context, string, string) (net.Conn, error), viaProxy bool) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		if !viaProxy {
			if host, _, err := net.SplitHostPort(addr); err == nil && isLocalHost(host) {
				return baseDial(ctx, network, addr)
			}
		}

		reqGen, hasGen := ctx.Value(genKey{}).(uint64)
		slot := &dialSlot{}
		dctx, cancel := context.WithCancel(ctx)
		t.mu.Lock()
		if hasGen && t.gen.Load() != reqGen {
			t.mu.Unlock()
			cancel()
			return nil, errProxyChanged
		}
		t.dialing[slot] = cancel
		t.mu.Unlock()

		c, err := baseDial(dctx, network, addr)

		t.mu.Lock()
		delete(t.dialing, slot)
		if err != nil {
			t.mu.Unlock()
			cancel()
			return nil, err
		}
		if hasGen && t.gen.Load() != reqGen {
			t.mu.Unlock()
			cancel()
			_ = c.Close()
			return nil, errProxyChanged
		}
		tc := &trackedConn{Conn: c, t: t}
		t.conns[tc] = struct{}{}
		t.mu.Unlock()
		cancel()
		return tc, nil
	}
}

func (t *transport) reset() {
	t.gen.Add(1)
	t.mu.Lock()
	cancels := make([]context.CancelFunc, 0, len(t.dialing))
	for _, cancel := range t.dialing {
		cancels = append(cancels, cancel)
	}
	clear(t.dialing)
	conns := make([]*trackedConn, 0, len(t.conns))
	for c := range t.conns {
		conns = append(conns, c)
	}
	clear(t.conns)
	t.mu.Unlock()

	for _, cancel := range cancels {
		cancel()
	}
	t.proxy.CloseIdleConnections()
	t.direct.CloseIdleConnections()
	for _, c := range conns {
		_ = c.Conn.Close()
	}
}

func (t *transport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL == nil {
		return t.direct.RoundTrip(req)
	}

	origCtx := req.Context()
	origBody := req.Body
	var guard *guardBody
	if origBody != nil && origBody != http.NoBody {
		guard = &guardBody{rc: origBody, hold: true}
	}

	retried := false
	for {
		gen := t.gen.Load()
		pu, err := cacheState.resolve(req)
		if err != nil {
			if guard != nil {
				guard.release()
			}
			return nil, err
		}
		if pu == nil {
			dreq := req.Clone(context.WithValue(origCtx, genKey{}, gen))
			if guard != nil {
				dreq.Body = guard
			}
			resp, derr := t.direct.RoundTrip(dreq)
			canReplay := (guard == nil || !guard.wasTouched()) && origCtx.Err() == nil
			if derr != nil && canReplay && !retried && (t.gen.Load() != gen || errors.Is(derr, errProxyChanged)) {
				if guard != nil {
					guard.resetClosed()
				}
				retried = true
				continue
			}
			if guard != nil {
				guard.release()
			}
			return resp, derr
		}

		pctx := context.WithValue(context.WithValue(origCtx, proxyKey{}, pu), genKey{}, gen)
		preq := req.Clone(pctx)
		if guard != nil {
			preq.Body = guard
		}
		resp, perr := t.proxy.RoundTrip(preq)
		if perr == nil {
			if guard != nil {
				guard.release()
			}
			return resp, nil
		}

		canReplay := (guard == nil || !guard.wasTouched()) && origCtx.Err() == nil
		if canReplay && !retried && (t.gen.Load() != gen || errors.Is(perr, errProxyChanged)) {
			if guard != nil {
				guard.resetClosed()
			}
			retried = true
			continue
		}
		if canReplay && isProxyConnectErr(perr) {
			dreq := req.Clone(context.WithValue(origCtx, genKey{}, t.gen.Load()))
			if guard != nil {
				guard.handoff()
				dreq.Body = origBody
			}
			return t.direct.RoundTrip(dreq)
		}
		if guard != nil {
			guard.release()
		}
		return nil, perr
	}
}

// guardBody prevents http.Transport from closing an unread request body when
// the proxy dial fails before any request bytes are written, so the outer
// transport can hand the untouched body to a direct retry.
type guardBody struct {
	rc      io.ReadCloser
	mu      sync.Mutex
	touched bool
	hold    bool
	closed  bool
	handed  bool
}

func (g *guardBody) Read(p []byte) (int, error) {
	g.mu.Lock()
	g.touched = true
	g.mu.Unlock()
	return g.rc.Read(p)
}

func (g *guardBody) Close() error {
	g.mu.Lock()
	if g.handed || g.closed {
		g.mu.Unlock()
		return nil
	}
	if g.hold && !g.touched {
		g.closed = true
		g.mu.Unlock()
		return nil
	}
	g.closed = true
	g.mu.Unlock()
	return g.rc.Close()
}

func (g *guardBody) wasTouched() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.touched
}

func (g *guardBody) resetClosed() {
	g.mu.Lock()
	g.closed = false
	g.mu.Unlock()
}

func (g *guardBody) handoff() {
	g.mu.Lock()
	g.hold = false
	g.handed = true
	g.mu.Unlock()
}

func (g *guardBody) release() {
	g.mu.Lock()
	g.hold = false
	needClose := g.closed && !g.handed
	if needClose {
		g.handed = true
	}
	g.mu.Unlock()
	if needClose {
		_ = g.rc.Close()
	}
}

func isProxyConnectErr(err error) bool {
	var oe *net.OpError
	return errors.As(err, &oe) && oe.Op == "proxyconnect"
}

func isLocalHost(host string) bool {
	if i := strings.IndexByte(host, '%'); i >= 0 {
		host = host[:i]
	}
	lower := strings.ToLower(host)
	if lower == "localhost" || strings.HasSuffix(lower, ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

type subscribers struct {
	mu   sync.Mutex
	list []weak.Pointer[transport]
}

func (s *subscribers) add(t *transport) {
	s.mu.Lock()
	s.list = append(s.list, weak.Make(t))
	s.mu.Unlock()
}

func (s *subscribers) notify() {
	s.mu.Lock()
	alive := s.list[:0]
	var targets []*transport
	for _, wp := range s.list {
		if t := wp.Value(); t != nil {
			alive = append(alive, wp)
			targets = append(targets, t)
		}
	}
	s.list = alive
	s.mu.Unlock()

	for _, t := range targets {
		t.reset()
	}
}

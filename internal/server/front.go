package server

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/kumoSleeping/iridium/internal/config"
	"github.com/kumoSleeping/iridium/internal/handoff"
	"github.com/kumoSleeping/iridium/internal/webapp"
)

// Front serves the daemon's two sockets from the moment they are open, before the store is opened
// and the upgrade steps run (docs/public.md "更新不断连"). Till the server is in place (Use) the TCP
// address answers as starting: a page navigation gets a page that waits and loads again, the rest
// 503 {"code":"starting"}; the unix socket (the local ir) holds each request till the server is
// there, but for GET /_ir/health, which Front itself answers there at any time: how the runtime tells
// a daemon that starts from one that hangs (docs/app.md "保活"). One http.Server per socket for the whole run: the handler is swapped, nothing listens
// twice.
type runScope struct {
	ctx    context.Context
	cancel context.CancelFunc
}

type Front struct {
	mu         sync.Mutex
	tcp, unix  net.Listener
	tcpGen     atomic.Uint64
	h          [2]atomic.Pointer[http.Handler] // tcp, unix; nil: starting
	run        atomic.Pointer[runScope]
	parkOnExit atomic.Bool
	base       context.Context
	ready      chan struct{} // closed by Use
	gone       chan struct{} // closed by Close
	servers    [2]*http.Server
	cancel     context.CancelFunc
	errs       chan error
	useOnce    sync.Once
	closeOnce  sync.Once
	closeErr   error
}

// NewFront serves tcp and unix, starting till Use.
func NewFront(tcp, unix net.Listener) *Front { return newFront(tcp, unix, nil, nil) }

// newFront is NewFront, Use(tcpH, unixH) from the first request when they are given.
func newFront(tcp, unix net.Listener, tcpH, unixH http.Handler) *Front {
	base, cancel := context.WithCancel(context.Background())
	f := &Front{tcp: tcp, unix: unix, base: base, ready: make(chan struct{}), gone: make(chan struct{}), cancel: cancel, errs: make(chan error, 2)}
	if tcpH != nil {
		f.Use(tcpH, unixH)
	}
	for i := range 2 {
		var connCtx func(context.Context, net.Conn) context.Context
		if i == 0 {
			connCtx = withTCPConn
		} else {
			connCtx = withSocketPeer
		}
		// Requests' contexts end with the run (Close), so event streams close at once rather than
		// hold the shutdown.
		f.servers[i] = &http.Server{Handler: f.handler(i), ReadHeaderTimeout: 10 * time.Second, BaseContext: func(net.Listener) context.Context { return base }, ConnContext: connCtx}
	}
	if tcp != nil {
		f.serveTCP(tcp, 0)
	}
	go func() { f.errs <- f.servers[1].Serve(unix) }()
	return f
}

func (f *Front) serveTCP(l net.Listener, gen uint64) {
	go func() {
		err := f.servers[0].Serve(l)
		// Ignore listener close caused by RebindTCP replacing this listener.
		if f.tcpGen.Load() != gen {
			return
		}
		f.errs <- err
	}()
}

// Addr is the current TCP address (nil in link-only mode with no TCP listener).
func (f *Front) Addr() net.Addr {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.tcp == nil {
		return nil
	}
	return f.tcp.Addr()
}

// TCP is the current TCP listener (for graceful restart handoff / cleanup).
func (f *Front) TCP() net.Listener {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.tcp
}

type releasable interface{ Release() error }

// RebindTCP switches the live TCP listener to addr (e.g. 127.0.0.1:7810 <-> 0.0.0.0:7810) without
// interrupting in-flight HTTP responses. If binding addr fails, it restores the previous listener.
func (f *Front) RebindTCP(addr string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	old := f.tcp
	if old == nil {
		if addr == "" {
			return nil
		}
		l, err := net.Listen("tcp", addr)
		if err != nil {
			return err
		}
		nextGen := f.tcpGen.Add(1)
		f.tcp = l
		f.serveTCP(l, nextGen)
		return nil
	}
	oldAddr := old.Addr().String()
	if oldAddr == addr {
		return nil
	}
	_, wasKept := old.(*handoff.Kept)
	nextGen := f.tcpGen.Add(1)
	_ = old.Close()
	if rel, ok := old.(releasable); ok {
		_ = rel.Release()
	}
	l, err := listenAgain(addr)
	if err != nil {
		// Restore the previous listener so the daemon never loses TCP access.
		if back, berr := listenAgain(oldAddr); berr == nil {
			if wasKept {
				back = handoff.Keep(back)
			}
			f.tcp = back
			f.serveTCP(back, nextGen)
		}
		return err
	}
	if wasKept {
		l = handoff.Keep(l)
	}
	f.tcp = l
	f.serveTCP(l, nextGen)
	return nil
}

// listenAgain listens on addr, its port just let go. A child process that is being started holds a
// copy of the old listener till its exec, some milliseconds: a port in use is tried for a second.
func listenAgain(addr string) (net.Listener, error) {
	for end := time.Now().Add(time.Second); ; time.Sleep(2 * time.Millisecond) {
		l, err := net.Listen("tcp", addr)
		if err == nil || !errors.Is(err, syscall.EADDRINUSE) || time.Now().After(end) {
			return l, err
		}
	}
}

// Use puts the server's handlers in place of starting's, at once for every request after.
func (f *Front) Use(tcp, unix http.Handler) {
	base := f.base
	if base == nil {
		base = context.Background()
	}
	ctx, cancel := context.WithCancel(base)
	if old := f.run.Swap(&runScope{ctx: ctx, cancel: cancel}); old != nil {
		old.cancel()
	}
	f.h[0].Store(&tcp)
	f.h[1].Store(&unix)
	f.useOnce.Do(func() { close(f.ready) })
}

// Ready is closed once the server is in place (Use): what may wait till then does.
func (f *Front) Ready() <-chan struct{} { return f.ready }

// SetParkOnExit controls whether ServeOn parks Front back into starting mode on exit instead of
// closing its HTTP servers (used across graceful restart teardown so listeners keep accepting).
func (f *Front) SetParkOnExit(park bool) { f.parkOnExit.Store(park) }

// ParkOnExit reports whether ServeOn should park rather than close Front on exit.
func (f *Front) ParkOnExit() bool { return f.parkOnExit.Load() }

// Park detaches the live server handlers and cancels in-flight handler contexts (such as SSE and
// WebSocket event streams) while keeping the HTTP servers and listeners alive so incoming requests
// during daemon teardown receive starting responses instead of connection resets.
func (f *Front) Park() {
	f.h[0].Store(nil)
	f.h[1].Store(nil)
	if old := f.run.Swap(nil); old != nil {
		old.cancel()
	}
}

// ResetToStarting is an alias for Park.
func (f *Front) ResetToStarting() { f.Park() }

// closeWait is how long Close waits for both to stop accepting. Tests change it.
var closeWait = 3 * time.Second

// Close ends the requests and stops accepting on both; the sockets themselves are closed as their
// listeners' Close does (a handoff.Kept leaves them open to hand over). An error: one still accepts.
func (f *Front) Close() error {
	f.closeOnce.Do(func() {
		f.Park()
		close(f.gone)
		f.cancel()
		shut, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		// Shutdown's context bounds its wait for the requests, not the one for Accept to return: one
		// that did not held the daemon here for good, its lock with it, no other able to start
		// (Windows 10, 2027-01-02).
		done := make(chan struct{})
		go func() {
			for _, srv := range f.servers {
				_ = srv.Shutdown(shut)
			}
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(closeWait):
			f.closeErr = errors.New("still accepting on a socket told to stop")
		}
	})
	return f.closeErr
}

func (f *Front) serveWithRun(h http.Handler, w http.ResponseWriter, r *http.Request) {
	if rs := f.run.Load(); rs != nil {
		ctx, cancel := context.WithCancel(r.Context())
		stop := context.AfterFunc(rs.ctx, cancel)
		defer func() {
			stop()
			cancel()
		}()
		r = r.WithContext(ctx)
	}
	h.ServeHTTP(w, r)
}

func (f *Front) handler(i int) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := f.h[i].Load()
		if i == 1 && r.Method == http.MethodGet && r.URL.Path == "/_ir/health" {
			if h == nil {
				serveStarting(w, r)
				return
			}
			reply(w, http.StatusOK, map[string]bool{"ok": true})
			return
		}
		if h != nil {
			f.serveWithRun(*h, w, r)
			return
		}
		if i == 0 {
			serveStarting(w, r)
			return
		}
		// The local ir waits, as it did in the kernel's queue before; once parked for restart
		// teardown (ready already closed, handler nil), answer starting at once.
		select {
		case <-f.ready:
			if h := f.h[i].Load(); h != nil {
				f.serveWithRun(*h, w, r)
				return
			}
			startingJSON(w)
		case <-f.gone:
			startingJSON(w)
		case <-r.Context().Done():
		}
	})
}

func isStartingNonDocPath(p string) bool {
	return p == "/v1" || strings.HasPrefix(p, "/v1/") ||
		p == "/_ir" || strings.HasPrefix(p, "/_ir/") ||
		p == "/assets" || strings.HasPrefix(p, "/assets/")
}

// serveStarting answers on the TCP address while the daemon starts or tears down for restart. It
// holds nothing of this Iridium: the same page and answers for anyone, whatever the Host. Document
// navigations receive 200 OK with X-Iridium-Starting: 1 so reverse proxies (Cloudflare) and
// WebViews never substitute a gateway 503 error page.
func serveStarting(w http.ResponseWriter, r *http.Request) {
	get := r.Method == http.MethodGet || r.Method == http.MethodHead
	switch {
	case get && webapp.Planet(w, r):
	case r.URL.Path == "/_ir/health" && get:
		w.Header().Set("Retry-After", "1")
		reply(w, http.StatusServiceUnavailable, map[string]bool{"ok": false, "starting": true})
	case get && !isStartingNonDocPath(r.URL.Path) && r.Header.Get("Upgrade") == "" && r.Header.Get("Authorization") == "" && strings.Contains(r.Header.Get("Accept"), "text/html"):
		h := w.Header()
		h.Set("Content-Type", "text/html; charset=utf-8")
		h.Set("Cache-Control", "no-store")
		h.Set("X-Iridium-Starting", "1")
		h.Set("Content-Security-Policy", startingCSP)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodGet {
			_, _ = w.Write(startingPage)
		}
	default:
		startingJSON(w)
	}
}

func startingJSON(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "1")
	reply(w, http.StatusServiceUnavailable, map[string]string{"code": "starting"})
}

// startingPage is the page a browser loading any path gets while the daemon starts: the mark and
// Iridium at its top left (no name of this one: it is anyone's), the planet in the middle, a light
// running round its electrons, one word under it (kumo, 2026-12-22), and a wait on /_ir/health; its CSP
// allows its inline style and script and the planet's scripts (webapp.Planet).
//
//go:embed starting.html
var startingHTML []byte

var startingPage = webapp.Stamp(startingHTML)

var startingCSP = func() string {
	hash := func(open, close string) string {
		s := string(startingPage)
		a := strings.Index(s, open)
		b := strings.Index(s, close)
		if a < 0 || b < a {
			panic("starting.html: no " + open)
		}
		sum := sha256.Sum256([]byte(s[a+len(open) : b]))
		return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
	}
	return fmt.Sprintf("default-src 'none'; style-src %s; script-src %s 'self'; worker-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'",
		hash("<style>", "</style>"), hash("<script>", "</script>"))
}()

// Listen opens cfg's TCP address and unix socket, or takes those the previous daemon handed over
// across a restart (internal/handoff). A socket file left by a daemon that is gone is replaced;
// one a running daemon answers on is an error.
func Listen(cfg config.Config) (tcp, unix net.Listener, err error) {
	return ListenMode(cfg, false)
}

// ListenMode opens cfg's unix socket and, unless linkOnly is true, cfg's TCP address.
func ListenMode(cfg config.Config, linkOnly bool) (tcp, unix net.Listener, err error) {
	if !linkOnly {
		if tcp = handoff.Take("tcp"); tcp == nil {
			if tcp, err = net.Listen("tcp", cfg.Listen); err != nil {
				return nil, nil, err
			}
		}
	}
	closeTCP := func() {
		if tcp != nil {
			tcp.Close()
		}
	}
	path := cfg.SocketPath()
	if unix = handoff.Take("unix"); unix == nil {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			closeTCP()
			return nil, nil, err
		}
		if c, err := net.Dial("unix", path); err == nil {
			c.Close()
			closeTCP()
			return nil, nil, fmt.Errorf("another daemon serves %s", path)
		}
		_ = os.Remove(path)
		unix, err = net.Listen("unix", path)
		if err == nil {
			err = os.Chmod(path, 0o600)
		}
		if err != nil {
			closeTCP()
			return nil, nil, err
		}
	}
	handoff.Drop()
	return tcp, unix, nil
}

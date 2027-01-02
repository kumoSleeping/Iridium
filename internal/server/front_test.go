package server

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/kumoSleeping/iridium/internal/testagent"
)

func frontFor(t *testing.T) (f *Front, base string, unix *http.Client) {
	t.Helper()
	tl, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	sock := testagent.Socket(t)
	ul, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	f = NewFront(tl, ul)
	t.Cleanup(func() { f.Close() })
	unix = &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", sock)
	}}}
	return f, "http://" + tl.Addr().String(), unix
}

// frontAsk is one request; a failed one is a 0 status (the test goroutines' too).
func frontAsk(t *testing.T, c *http.Client, method, url string, hdr map[string]string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest(method, url, nil)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	res, err := c.Do(req)
	if err != nil {
		t.Errorf("%s %s: %v", method, url, err)
		return &http.Response{Header: http.Header{}}, ""
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res, string(b)
}

// The runtime asks the unix socket whether the daemon lives: answered at once in each phase, never
// held as other requests are while it starts (one that starts would be taken to hang).
func TestFrontHealthOnSocket(t *testing.T) {
	f, _, unix := frontFor(t)
	health := func(when string, want int) {
		t.Helper()
		if res, body := frontAsk(t, unix, "GET", "http://ir/_ir/health", nil); res.StatusCode != want {
			t.Errorf("%s: %d %s", when, res.StatusCode, body)
		}
	}
	health("starting", 503)
	none := http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("asked of the server") })
	f.Use(none, none)
	health("serving", 200)
	f.Park()
	health("parked for a restart", 503)
}

// deaf is a listener whose Accept does not return when it is closed.
type deaf struct {
	net.Listener
	accepts, ended chan struct{}
}

func (d deaf) Accept() (net.Conn, error) { close(d.accepts); <-d.ended; return nil, net.ErrClosed }
func (d deaf) Close() error              { return nil }

// A socket that goes on accepting does not hold the daemon's end, its lock with it.
func TestFrontCloseIsBounded(t *testing.T) {
	was := closeWait
	closeWait = 10 * time.Millisecond
	t.Cleanup(func() { closeWait = was })
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	d := deaf{l, make(chan struct{}), make(chan struct{})}
	t.Cleanup(func() { close(d.ended); l.Close() })
	f := NewFront(nil, d)
	<-d.accepts
	if err := f.Close(); err == nil {
		t.Error("closed, one still accepting")
	}
}

// TestFrontStarting: while the daemon starts, its TCP address gives a page navigation the
// starting page (its CSP allowing only its own inline style and script), /_ir/health and the rest
// 503 with Retry-After; the unix socket holds a request till the server is in place, then the
// server's handlers answer both at once.
func TestFrontStarting(t *testing.T) {
	f, base, unix := frontFor(t)
	c := http.DefaultClient

	res, body := frontAsk(t, c, "GET", base+"/_ir/health", nil)
	var h map[string]bool
	_ = json.Unmarshal([]byte(body), &h)
	if res.StatusCode != 503 || res.Header.Get("Retry-After") != "1" || h["ok"] || !h["starting"] {
		t.Errorf("health: %d %q %s", res.StatusCode, res.Header.Get("Retry-After"), body)
	}

	page := map[string]string{"Accept": "text/html,application/xhtml+xml,*/*;q=0.8"}
	res, body = frontAsk(t, c, "GET", base+"/c/some-session?x=1", page)
	csp := res.Header.Get("Content-Security-Policy")
	if res.StatusCode != 200 || res.Header.Get("X-Iridium-Starting") != "1" || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/html") || res.Header.Get("Cache-Control") != "no-store" || !strings.Contains(body, `name="ir-starting"`) || !strings.Contains(body, "/_ir/health") {
		t.Fatalf("page: %d %v", res.StatusCode, res.Header)
	}
	if strings.Contains(csp, "unsafe") || !strings.Contains(csp, "default-src 'none'") || !strings.Contains(csp, "connect-src 'self'") {
		t.Errorf("csp: %s", csp)
	}
	inline := regexp.MustCompile(`(?s)<(style|script)[^>]*>(.*?)</`).FindAllStringSubmatch(body, -1)
	if len(inline) == 0 {
		t.Error("the page has no style or script of its own")
	}
	for _, x := range inline {
		sum := sha256.Sum256([]byte(x[2]))
		if !strings.Contains(csp, x[1]+"-src 'sha256-"+base64.StdEncoding.EncodeToString(sum[:])+"'") {
			t.Errorf("csp does not allow the page's %s: %s", x[1], csp)
		}
	}

	// Anything else: 503 {"code":"starting"}, including API/gate/asset paths even with Accept: text/html.
	for _, r := range []struct {
		method, path string
		hdr          map[string]string
	}{
		{"GET", "/v1/internal/sessions", nil},
		{"GET", "/v1/internal/sessions", page},
		{"GET", "/_ir/login", page},
		{"GET", "/assets/index-abc.js", page},
		{"POST", "/v1/meta", page},
		{"GET", "/v1/events", map[string]string{"Accept": "text/html", "Connection": "Upgrade", "Upgrade": "websocket"}},
		{"GET", "/", map[string]string{"Accept": "text/html", "Authorization": "Bearer x"}},
	} {
		res, body := frontAsk(t, c, r.method, base+r.path, r.hdr)
		var e map[string]string
		_ = json.Unmarshal([]byte(body), &e)
		if res.StatusCode != 503 || res.Header.Get("Retry-After") != "1" || e["code"] != "starting" {
			t.Errorf("%s %s: %d %s", r.method, r.path, res.StatusCode, body)
		}
	}

	// The unix socket waits: what is asked while starting, the server answers.
	sent, got := make(chan struct{}, 1), make(chan string, 1)
	go func() {
		wrote := &httptrace.ClientTrace{WroteRequest: func(httptrace.WroteRequestInfo) { sent <- struct{}{} }}
		req, _ := http.NewRequestWithContext(httptrace.WithClientTrace(t.Context(), wrote), "GET", "http://ir/v1/internal/sessions", nil)
		res, err := unix.Do(req)
		if err != nil {
			got <- err.Error()
			return
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		got <- string(b)
	}()
	select {
	case <-sent:
	case b := <-got:
		t.Fatalf("asked on the unix socket: %s", b)
	}
	frontAsk(t, c, "GET", base+"/_ir/health", nil)
	f.Use(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "tcp") }),
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "unix") }))
	select {
	case b := <-got:
		if b != "unix" {
			t.Errorf("held request: %q", b)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the held request was not answered")
	}
	if res, body := frontAsk(t, c, "GET", base+"/_ir/health", page); res.StatusCode != 200 || body != "tcp" {
		t.Errorf("after Use: %d %q", res.StatusCode, body)
	}
}

// The address the daemon is served at changes on the same port, both ways, though a child process
// being started holds a copy of the old listener a little longer (till its exec).
func TestFrontRebindTCP(t *testing.T) {
	f, base, _ := frontFor(t)
	f.Use(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok") }),
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "unix") }))
	_, port, err := net.SplitHostPort(f.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	for _, host := range []string{"0.0.0.0", "127.0.0.1"} {
		old := f.TCP().(*net.TCPListener)
		child, err := old.File()
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- f.RebindTCP(net.JoinHostPort(host, port)) }()
		// The old one closed here, the child's copy alone holds the port.
		for deadline := time.Now().Add(10 * time.Second); old.SetDeadline(time.Time{}) == nil; time.Sleep(time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("rebind to %s: the old listener is open still", host)
			}
		}
		child.Close()
		if err := <-done; err != nil {
			t.Fatalf("rebind to %s: %v", host, err)
		}
		if res, body := frontAsk(t, http.DefaultClient, "GET", base+"/_ir/health", nil); res.StatusCode != 200 || body != "ok" {
			t.Fatalf("after rebind to %s: %d %q", host, res.StatusCode, body)
		}
	}
}

func TestFrontParkKeepsAcceptingDuringTeardown(t *testing.T) {
	f, base, unix := frontFor(t)
	streamStarted := make(chan struct{})
	streamCanceled := make(chan struct{})
	f.Use(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v1/events" {
				close(streamStarted)
				<-r.Context().Done()
				close(streamCanceled)
				return
			}
			io.WriteString(w, "live")
		}),
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			io.WriteString(w, "unix-live")
		}),
	)

	// Reuse a dedicated HTTP client to verify keep-alive connections survive Park().
	hc := &http.Client{Transport: &http.Transport{}}
	defer hc.CloseIdleConnections()
	if res, body := frontAsk(t, hc, "GET", base+"/", map[string]string{"Accept": "text/html"}); res.StatusCode != 200 || body != "live" || res.Header.Get("X-Iridium-Starting") != "" {
		t.Fatalf("before park: %d %q", res.StatusCode, body)
	}

	go func() {
		req, _ := http.NewRequest("GET", base+"/v1/events", nil)
		res, err := hc.Do(req)
		if err == nil {
			res.Body.Close()
		}
	}()
	select {
	case <-streamStarted:
	case <-time.After(10 * time.Second):
		t.Fatal("stream did not start")
	}

	f.SetParkOnExit(true)
	f.Park()

	select {
	case <-streamCanceled:
	case <-time.After(10 * time.Second):
		t.Fatal("Park did not cancel in-flight stream context")
	}

	// While parked (simulating multi-second srv/session/store teardown), TCP keeps accepting and
	// serves 200 OK starting.html on HTML navigations and 503 starting on /_ir/health and unix.
	res, body := frontAsk(t, hc, "GET", base+"/c/chan1", map[string]string{"Accept": "text/html"})
	if res.StatusCode != 200 || res.Header.Get("X-Iridium-Starting") != "1" || !strings.Contains(body, `name="ir-starting"`) {
		t.Fatalf("parked HTML: %d hdr=%v", res.StatusCode, res.Header)
	}
	res, body = frontAsk(t, hc, "GET", base+"/_ir/health", nil)
	if res.StatusCode != 503 || !strings.Contains(body, `"starting":true`) {
		t.Fatalf("parked health: %d %s", res.StatusCode, body)
	}
	res, body = frontAsk(t, unix, "GET", "http://ir/v1/internal/sessions", nil)
	if res.StatusCode != 503 || !strings.Contains(body, `"starting"`) {
		t.Fatalf("parked unix: %d %s", res.StatusCode, body)
	}
}

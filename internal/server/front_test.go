package server

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func frontFor(t *testing.T) (f *Front, base string, unix *http.Client) {
	t.Helper()
	tl, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(t.TempDir(), "ir.sock")
	ul, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	f = NewFront(tl, ul)
	t.Cleanup(f.Close)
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
	if res.StatusCode != 200 || res.Header.Get("X-Iridium-Starting") != "1" || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/html") || res.Header.Get("Cache-Control") != "no-store" || !strings.Contains(body, `name="ir-starting"`) || !strings.Contains(body, "<svg") || !strings.Contains(body, "/_ir/health") {
		t.Fatalf("page: %d %v", res.StatusCode, res.Header)
	}
	if strings.Contains(csp, "unsafe") || !strings.Contains(csp, "default-src 'none'") || !strings.Contains(csp, "connect-src 'self'") {
		t.Errorf("csp: %s", csp)
	}
	for _, tag := range []string{"style", "script"} {
		a := strings.Index(body, "<"+tag+">") + len(tag) + 2
		b := strings.Index(body, "</"+tag+">")
		sum := sha256.Sum256([]byte(body[a:b]))
		if !strings.Contains(csp, tag+"-src 'sha256-"+base64.StdEncoding.EncodeToString(sum[:])+"'") {
			t.Errorf("csp does not allow the page's %s: %s", tag, csp)
		}
	}
	if strings.Count(body, "<script") != 1 || strings.Count(body, "<style") != 1 || strings.Contains(body, "src=") || strings.Contains(body, "href=") {
		t.Error("the page loads or holds more than its one style and script")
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

	// The unix socket waits.
	got := make(chan string, 1)
	go func() {
		_, body := frontAsk(t, unix, "GET", "http://ir/v1/internal/sessions", nil)
		got <- body
	}()
	select {
	case b := <-got:
		t.Fatalf("the unix socket answered while starting: %s", b)
	case <-time.After(200 * time.Millisecond):
	}
	f.Use(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "tcp") }),
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "unix") }))
	select {
	case b := <-got:
		if b != "unix" {
			t.Errorf("held request: %q", b)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the held request was not answered")
	}
	if res, body := frontAsk(t, c, "GET", base+"/_ir/health", page); res.StatusCode != 200 || body != "tcp" {
		t.Errorf("after Use: %d %q", res.StatusCode, body)
	}
}

func TestFrontRebindTCP(t *testing.T) {
	f, base, _ := frontFor(t)
	f.Use(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok") }),
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "unix") }))
	_, port, err := net.SplitHostPort(f.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	if err := f.RebindTCP(net.JoinHostPort("0.0.0.0", port)); err != nil {
		t.Fatalf("rebind to 0.0.0.0: %v", err)
	}
	if res, body := frontAsk(t, http.DefaultClient, "GET", base+"/_ir/health", nil); res.StatusCode != 200 || body != "ok" {
		t.Fatalf("after rebind 0.0.0.0: %d %q", res.StatusCode, body)
	}
	if err := f.RebindTCP(net.JoinHostPort("127.0.0.1", port)); err != nil {
		t.Fatalf("rebind back to 127.0.0.1: %v", err)
	}
	if res, body := frontAsk(t, http.DefaultClient, "GET", base+"/_ir/health", nil); res.StatusCode != 200 || body != "ok" {
		t.Fatalf("after rebind 127.0.0.1: %d %q", res.StatusCode, body)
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
	case <-time.After(3 * time.Second):
		t.Fatal("stream did not start")
	}

	f.SetParkOnExit(true)
	f.Park()

	select {
	case <-streamCanceled:
	case <-time.After(2 * time.Second):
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

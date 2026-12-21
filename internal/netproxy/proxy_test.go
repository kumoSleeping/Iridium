package netproxy

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/coder/websocket"
)

func setFakeProxy(t *testing.T, fn func(*http.Request) (*url.URL, error)) {
	t.Helper()
	oldFn := proxyOf
	oldTTL := cacheTTL
	proxyOf = fn
	cacheTTL = 0
	t.Cleanup(func() {
		proxyOf = oldFn
		cacheTTL = oldTTL
		cacheState.mu.Lock()
		clear(cacheState.lastLookup)
		clear(cacheState.staleUntil)
		cacheState.mu.Unlock()
	})
}

func closedPortAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

type trackBody struct {
	*strings.Reader
	closes atomic.Int32
}

func (b *trackBody) Close() error {
	b.closes.Add(1)
	return nil
}

func TestFallbackDirectOnDeadProxy(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			c, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			defer c.CloseNow()
			_, data, err := c.Read(r.Context())
			if err == nil {
				_ = c.Write(r.Context(), websocket.MessageText, data)
			}
			return
		}
		b, _ := io.ReadAll(r.Body)
		_, _ = w.Write(b)
	}))
	defer target.Close()

	deadURL, _ := url.Parse("http://" + closedPortAddr(t))
	var current atomic.Pointer[url.URL]
	current.Store(deadURL)
	setFakeProxy(t, func(*http.Request) (*url.URL, error) {
		return current.Load(), nil
	})

	deadBase := CloneDefault()
	deadBase.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr == "remote.example:80" {
			return (&net.Dialer{}).DialContext(ctx, network, target.Listener.Addr().String())
		}
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}
	client := &http.Client{Transport: Wrap(deadBase)}

	// POST with streaming body (GetBody == nil) must survive proxyconnect failure intact.
	tb := &trackBody{Reader: strings.NewReader("payload")}
	req, _ := http.NewRequest(http.MethodPost, "http://remote.example/echo", tb)
	req.GetBody = nil
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("POST fallback failed: %v", err)
	}
	got, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(got) != "payload" {
		t.Fatalf("POST body = %q, want payload", got)
	}
	if tb.closes.Load() != 1 {
		t.Fatalf("request body closed %d times, want 1", tb.closes.Load())
	}

	// WebSocket dial must also fall back direct cleanly.
	ws, _, err := websocket.Dial(context.Background(), "ws://remote.example/ws", &websocket.DialOptions{HTTPClient: client})
	if err != nil {
		t.Fatalf("websocket fallback failed: %v", err)
	}
	if err := ws.Write(context.Background(), websocket.MessageText, []byte("ping")); err != nil {
		t.Fatalf("ws write: %v", err)
	}
	_, msg, err := ws.Read(context.Background())
	ws.CloseNow()
	if err != nil || string(msg) != "ping" {
		t.Fatalf("ws read = %q, err = %v", msg, err)
	}

	// Live proxy returning an error response must NOT fall back direct.
	var targetHits atomic.Int32
	target2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer target2.Close()

	liveProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer liveProxy.Close()

	liveURL, _ := url.Parse(liveProxy.URL)
	current.Store(liveURL)
	liveBase := CloneDefault()
	liveBase.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr == "remote.example:80" {
			return (&net.Dialer{}).DialContext(ctx, network, target2.Listener.Addr().String())
		}
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}
	liveClient := &http.Client{Transport: Wrap(liveBase)}
	lresp, err := liveClient.Get("http://remote.example/no-fallback")
	if err != nil {
		t.Fatalf("live proxy GET error: %v", err)
	}
	lresp.Body.Close()
	if lresp.StatusCode != http.StatusBadGateway || targetHits.Load() != 0 {
		t.Fatalf("status=%d targetHits=%d, want 502/0", lresp.StatusCode, targetHits.Load())
	}
}

func TestSwitchClosesExternalConnsOnly(t *testing.T) {
	extClosed := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		for {
			if _, _, err := c.Read(r.Context()); err != nil {
				if r.URL.Path == "/ext" {
					close(extClosed)
				}
				return
			}
		}
	}))
	defer srv.Close()

	var current atomic.Pointer[url.URL]
	setFakeProxy(t, func(*http.Request) (*url.URL, error) {
		return current.Load(), nil
	})

	base := CloneDefault()
	base.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr == "remote.example:80" {
			return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
		}
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}
	client := &http.Client{Transport: Wrap(base)}

	extWS, _, err := websocket.Dial(context.Background(), "ws://remote.example/ext", &websocket.DialOptions{HTTPClient: client})
	if err != nil {
		t.Fatalf("external ws dial: %v", err)
	}
	defer extWS.CloseNow()

	localURL := "ws://" + srv.Listener.Addr().String() + "/ws"
	localWS, _, err := websocket.Dial(context.Background(), localURL, &websocket.DialOptions{HTTPClient: client})
	if err != nil {
		t.Fatalf("local ws dial: %v", err)
	}
	defer localWS.CloseNow()
	localCtx := localWS.CloseRead(context.Background())

	nextURL, _ := url.Parse("http://127.0.0.1:9")
	current.Store(nextURL)
	onSystemProxyChanged()

	<-extClosed
	if err := localWS.Ping(localCtx); err != nil {
		t.Fatalf("loopback websocket should stay open after proxy switch: %v", err)
	}
}

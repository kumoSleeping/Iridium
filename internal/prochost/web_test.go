package prochost

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// A port is a page only by what it answers: a game server's port is not one.
func TestServesPage(t *testing.T) {
	serve := func(h http.HandlerFunc) int {
		s := httptest.NewServer(h)
		t.Cleanup(s.Close)
		return s.Listener.Addr().(*net.TCPAddr).Port
	}
	raw, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	go func() {
		for {
			c, err := raw.Accept()
			if err != nil {
				return
			}
			_, _ = c.Read(make([]byte, 16))
			_ = c.Close()
		}
	}()

	for _, c := range []struct {
		name          string
		port          int
		web, answered bool
	}{
		{"html", serve(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
		}), true, true},
		{"redirect", serve(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", "/login")
			w.WriteHeader(http.StatusFound)
		}), true, true},
		{"json", serve(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
		}), false, true},
		{"slow", serve(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-time.After(3 * time.Second):
			}
		}), false, false},
		{"not http", raw.Addr().(*net.TCPAddr).Port, false, true},
	} {
		web, answered := servesPage(context.Background(), c.port)
		if web != c.web || answered != c.answered {
			t.Errorf("%s: web %v answered %v, want %v %v", c.name, web, answered, c.web, c.answered)
		}
	}
}

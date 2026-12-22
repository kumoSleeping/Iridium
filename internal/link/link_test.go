package link

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kumoSleeping/iridium/internal/api"
)

// fakeLocal is a Local that does nothing.
type fakeLocal struct{}

func (fakeLocal) Peer(app, name string) (string, error) { return "app", nil }
func (fakeLocal) Origin() string                        { return "" }
func (fakeLocal) Node() string                          { return "linklinklinklink" }
func (fakeLocal) Back(string, string, []api.PairLogin) (string, string, error) {
	return "app", "tok", nil
}
func (fakeLocal) Face() []byte                  { return nil }
func (fakeLocal) PeerFace(string, []byte) error { return nil }

// The links kept: 0600, TOKEN and all, read back as written; given out with no TOKEN.
func TestStore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", FileName)
	m, err := New(path, fakeLocal{}, t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	l, err := Check(NewLink{URL: "http://127.0.0.1:1", Token: "ir_TOPSECRETTOKEN"})
	if err != nil {
		t.Fatal(err)
	}
	told := 0
	m.OnTokens = func() { told++ }
	m.InstalledOffers = func() []Offer { return []Offer{{Login: "claude", Agent: api.AgentClaude}} }
	v, err := m.Add(l)
	if err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("the file: %v %v", fi, err)
	}
	for _, x := range []any{v, m.List()} {
		b, _ := json.Marshal(x)
		if strings.Contains(string(b), "TOPSECRET") || strings.Contains(strings.ToLower(string(b)), "token") {
			t.Errorf("given out: %s", b)
		}
	}
	if m.Tokens()[l.ID] != "ir_TOPSECRETTOKEN" || told != 1 {
		t.Errorf("tokens: %v, told %d", m.Tokens(), told)
	}
	again, err := New(path, fakeLocal{}, t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	again.InstalledOffers = func() []Offer { return []Offer{{Login: "claude", Agent: api.AgentClaude}} }
	if got := again.List(); len(got) != 1 || got[0].ID != l.ID || len(got[0].Offered) != 1 || got[0].Offered[0].Login != "claude" {
		t.Errorf("read back: %+v", got)
	}
	if k, ok := again.get(l.ID); !ok || k.Token != "ir_TOPSECRETTOKEN" {
		t.Errorf("kept: %+v", k)
	}
	if err := m.Remove("nosuch"); !errors.Is(err, ErrNoLink) {
		t.Errorf("remove none: %v", err)
	}
	if err := m.Remove(l.ID); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); strings.Contains(string(b), "TOPSECRET") || told != 2 {
		t.Errorf("after removing: %s, told %d", b, told)
	}
}

// Legacy ceilings kept in links.json are read by DropCeilings for migration and stripped from disk.
func TestDropCeilings(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	raw := `{"links": [{"id": "l1", "url": "http://127.0.0.1:1", "all": false, "groups": [4, 7], "offered": [{"login": "Fable", "agent": "claude"}, {"login": "pi", "agent": "pi"}]}, {"id": "l2", "url": "http://127.0.0.1:2", "all": true, "offered": []}]}`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	m, err := New(path, fakeLocal{}, t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]LegacyCeiling{}
	n, err := m.DropCeilings(func(id string, c LegacyCeiling) error {
		seen[id] = c
		return nil
	})
	if err != nil || n != 2 {
		t.Fatalf("first DropCeilings: n=%d err=%v", n, err)
	}
	if c := seen["l1"]; c.All || len(c.Groups) != 2 || len(c.Offered) != 2 {
		t.Fatalf("l1 ceiling: %+v", c)
	}
	if c := seen["l2"]; !c.All || len(c.Offered) != 0 {
		t.Fatalf("l2 ceiling: %+v", c)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{`"all"`, `"groups"`, `"offered"`} {
		if strings.Contains(string(b), field) {
			t.Fatalf("links.json still contains %s: %s", field, b)
		}
	}
	n, err = m.DropCeilings(func(id string, c LegacyCeiling) error {
		t.Errorf("unexpected second callback for %s", id)
		return nil
	})
	if err != nil || n != 0 {
		t.Fatalf("second DropCeilings: n=%d err=%v", n, err)
	}
}

type backLocal struct {
	fakeLocal
	issued int
	active string
}

func (l *backLocal) Back(app, _ string, _ []api.PairLogin) (string, string, error) {
	l.issued++
	l.active = fmt.Sprintf("test-reverse-%d", l.issued)
	return app, l.active, nil
}

type backTransport func(*http.Request) (*http.Response, error)

func (f backTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// A peer can save the reverse credential before the response is lost. Retrying the
// handoff, even after reopening the manager, must leave that credential valid.
func TestBackOwedRetry(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	local := &backLocal{}
	var accepted string
	attempts := 0
	transport := backTransport(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		if r.Method != http.MethodPost || r.URL.Path != "/v1/internal/pair/back" {
			t.Fatal("expected a reverse pairing request")
		}
		var req struct{ Token string }
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Token == "" {
			t.Fatal("missing reverse credential")
		}
		attempts++
		if attempts == 1 {
			accepted = req.Token
			return nil, io.EOF
		}
		if req.Token != accepted {
			t.Error("retry sent a different credential than the one the peer saved")
		}
		refusal := "{\"code\":\"no_link_back\"}"
		return &http.Response{StatusCode: http.StatusUnprocessableEntity, Body: io.NopCloser(strings.NewReader(refusal))}, nil
	})
	open := func() *Manager {
		t.Helper()
		m, err := New(path, local, t.Logf)
		if err != nil {
			t.Fatal(err)
		}
		m.hc.Transport = transport
		return m
	}
	m := open()
	l := Link{ID: "link", App: "peer", URL: "http://peer.invalid", Token: "test-outbound", BackOwed: true}
	if _, err := m.Add(l); err != nil {
		t.Fatal(err)
	}
	if m.backOwed(t.Context(), l.ID) {
		t.Fatal("lost response ended the handoff")
	}
	m = open()
	if !m.backOwed(t.Context(), l.ID) {
		t.Fatal("definitive response did not end the handoff")
	}
	if attempts != 2 || local.issued != 1 || local.active != accepted {
		t.Fatalf("after %d attempts, issued %d credentials, peer credential still valid: %t",
			attempts, local.issued, local.active == accepted)
	}
	got, ok := open().Get(l.ID)
	if !ok || got.BackOwed || got.BackToken != "" {
		t.Fatal("finished handoff was not cleared from disk")
	}
}

func TestForwardReadRetry(t *testing.T) {
	for _, tc := range []struct {
		method      string
		path        string
		body        string
		current     bool
		code, calls int
	}{
		{"GET", "/v1/internal/github", "", true, 503, 2},
		{"GET", "/v1/internal/github", "", false, 503, 1},
		{"GET", "/v1/internal/github", "", true, 403, 1},
		{"POST", "/v1/internal/github", `{"x":1}`, true, 503, 1},
		{"POST", "/v1/message.create", `{"channel_id":"c1"}`, true, 502, 1},
		{"POST", "/v1/meta", `{}`, true, 502, 2},
		{"POST", "/v1/channel.list", `{"guild_id":"115"}`, true, 502, 2},
		{"POST", "/v1/message.get", `{"channel_id":"c1","message_id":"m1"}`, true, 503, 2},
		{"POST", "/v1/internal/block.list", `{"channel_id":"c1"}`, true, 502, 2},
	} {
		m, err := New(filepath.Join(t.TempDir(), FileName), fakeLocal{}, t.Logf)
		if err != nil {
			t.Fatal(err)
		}
		l, err := m.Add(Link{ID: "peer", Name: "peer", App: "there", Token: "fixture", URL: "http://127.0.0.1:1"})
		if err != nil {
			t.Fatal(err)
		}
		calls := 0
		client := *m.hc
		client.Transport = backTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			if r.Header.Get(HeaderSession) != "session" {
				t.Fatal("session changed")
			}
			var gotBody []byte
			if r.Body != nil {
				gotBody, _ = io.ReadAll(r.Body)
			}
			if string(gotBody) != tc.body {
				t.Fatalf("%s %s attempt %d body = %q, want %q", tc.method, tc.path, calls, gotBody, tc.body)
			}
			status := tc.code
			if calls > 1 {
				status = 200
			}
			return &http.Response{StatusCode: status, Body: http.NoBody, Header: http.Header{}}, nil
		})
		m.hc = &client
		w := httptest.NewRecorder()
		var body io.Reader
		if tc.body != "" {
			body = strings.NewReader(tc.body)
		}
		r := httptest.NewRequest(tc.method, tc.path, body)
		if !m.Forward(w, r, l.ID, "session", func() bool { return tc.current }) || calls != tc.calls || tc.calls > 1 && w.Code != 200 {
			t.Fatalf("%+v: %d requests, HTTP %d", tc, calls, w.Code)
		}
	}
}

// Internal hot-path lookups (get, Online) must not invoke InstalledOffers (which scans PATH).
func TestGetHotPathSkipsInstalledOffers(t *testing.T) {
	m, err := New(filepath.Join(t.TempDir(), FileName), fakeLocal{}, t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	m.InstalledOffers = func() []Offer {
		calls++
		return []Offer{{Login: "claude", Agent: api.AgentClaude}}
	}
	l, err := m.Add(Link{ID: "peer", Name: "peer", App: "there", Token: "fixture", URL: "http://127.0.0.1:1"})
	if err != nil {
		t.Fatal(err)
	}
	calls = 0
	if _, ok := m.get(l.ID); !ok {
		t.Fatal("missing link")
	}
	_ = m.Online(l.ID)
	if calls != 0 {
		t.Fatalf("hot-path get/Online called InstalledOffers %d times, want 0", calls)
	}
	got, ok := m.Get(l.ID)
	if !ok || len(got.Offered) != 1 || calls != 1 {
		t.Fatalf("Get: ok=%t offered=%+v calls=%d", ok, got.Offered, calls)
	}
}

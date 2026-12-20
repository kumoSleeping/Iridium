package agy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kumoSleeping/iridium/internal/agent"
)

type goTransport func(*http.Request) (*http.Response, error)

func (f goTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestOpenCodeGoQuota(t *testing.T) {
	key := goKey([]byte(`[
 {"integrationID":"other","active":true,"value":{"type":"key","key":"other"}},
 {"integrationID":"opencode-go","active":false,"value":{"type":"key","key":"inactive"}},
 {"integrationID":"opencode-go","active":true,"value":{"type":"key","key":"fixture"}}]`))
	if key != "fixture" {
		t.Fatal("wrong active credential")
	}
	const payload = `{"usage":{
 "rolling":{"percent":0,"resetsAt":"2026-12-20T07:45:43.000Z"},
 "weekly":{"percent":100,"resetsAt":"2026-12-21T00:00:00Z"},
 "monthly":{"percent":30,"resetsAt":"2027-01-04T20:25:03Z"}}}`
	code, body := 200, payload
	tr := goTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != "https://opencode.ai/inference/go/v1/usage" || r.Header.Get("Authorization") != "Bearer fixture" {
			t.Fatal("wrong usage request")
		}
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	u, err := fetchGoQuota(t.Context(), key, tr)
	if err != nil || u.QuotaProvider != "opencode-go" || len(u.Windows) != 3 {
		t.Fatalf("quota %v: %v", u, err)
	}
	for i, g := range []string{"session", "weekly", "monthly"} {
		if w := u.Windows[i]; w.Group != g || w.Percent != []float64{0, 100, 30}[i] {
			t.Fatalf("window %+v", w)
		}
	}
	if u.Plan != "Go" || agent.SettleQuota(u.Windows, u.Plan != "", time.Date(2027, 2, 1, 0, 0, 0, 0, time.UTC))[1].Percent != 0 {
		t.Fatal("expired Go window did not reset")
	}
	if u.Windows[1].ResetsAt != time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC).UnixMilli() {
		t.Fatal("reset time")
	}
	for _, bad := range []string{"{}", strings.Replace(payload, "100", "101", 1), strings.Replace(payload, "100", "null", 1)} {
		body = bad
		if _, err := fetchGoQuota(t.Context(), key, tr); err == nil {
			t.Fatal("accepted invalid response")
		}
	}
	body = `{"usage":{"rolling":{"percent":12.5},"monthly":{"percent":45,"resetsAt":"0001-01-01T00:00:00Z"}}}`
	if u, err := fetchGoQuota(t.Context(), key, tr); err != nil || !u.Partial || len(u.Windows) != 2 || u.Windows[0].Percent != 12.5 || u.Windows[1].ResetsAt != 0 {
		t.Fatalf("partial %+v: %v", u, err)
	}
	redirected := false
	tr2 := goTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "opencode.ai" {
			redirected = true
			return nil, errors.New("redirect followed")
		}
		return &http.Response{StatusCode: 302, Header: http.Header{"Location": []string{"https://example.invalid/"}}, Body: http.NoBody}, nil
	})
	if _, err := fetchGoQuota(t.Context(), key, tr2); err == nil || redirected {
		t.Fatal("redirect was not rejected")
	}
	code, body = 403, "private"
	if _, err := fetchGoQuota(t.Context(), key, tr); err == nil || strings.Contains(err.Error(), body) {
		t.Fatal("expected sanitized HTTP error")
	}
}

func TestOpenCodeQuotaCommand(t *testing.T) {
	if os.Getenv("IR_TEST_AUTH_EXPORT") == "1" {
		fmt.Fprintln(os.Stderr, "private export error")
		os.Exit(2)
	}
	d := New(Options{OpenCode: true, Emit: func(agent.Event) {}})
	if err := d.RestoreQuotaCommand(agent.SpawnOptions{Program: filepath.Join(t.TempDir(), "missing")}); err == nil {
		t.Fatal("lost lookup error")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	argv := []string{exe, "-test.run=^TestOpenCodeQuotaCommand$", "--"}
	env := agent.SetEnv(os.Environ(), "IR_TEST_AUTH_EXPORT", "1")
	if _, err := readGoQuota(t.Context(), argv, env); err == nil || strings.Contains(err.Error(), "private") {
		t.Fatal("expected sanitized error")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := readGoQuota(ctx, argv, env); !errors.Is(err, context.Canceled) {
		t.Fatal("lost cancellation")
	}
	if goKey([]byte(`[{"active":true,"integrationID":"opencode","value":{"type":"key","key":"fixture"}}]`)) != "" {
		t.Fatal("other login taken for Go")
	}
}

package agy

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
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
	if u.Windows[1].ResetsAt != time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC).UnixMilli() {
		t.Fatal("reset time")
	}
	for _, bad := range []string{"{}", strings.Replace(payload, "100", "101", 1), strings.Replace(payload, "100", "null", 1)} {
		body = bad
		if _, err := fetchGoQuota(t.Context(), key, tr); err == nil {
			t.Fatal("accepted invalid response")
		}
	}
	code, body = 403, "private"
	if _, err := fetchGoQuota(t.Context(), key, tr); err == nil || strings.Contains(err.Error(), body) {
		t.Fatal("expected sanitized HTTP error")
	}
}

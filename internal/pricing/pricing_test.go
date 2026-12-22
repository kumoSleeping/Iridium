package pricing

import (
	"context"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func stringsReader(s string) *strings.Reader { return strings.NewReader(s) }

func serve(t *testing.T) *httptest.Server {
	b, err := os.ReadFile("testdata/api.json")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(b) }))
	t.Cleanup(srv.Close)
	return srv
}

func TestRatesByMaker(t *testing.T) {
	dir := t.TempDir()
	c := Open(dir)
	if _, ok := c.Rates("claude-opus-5-5"); ok {
		t.Fatal("priced before any catalogue")
	}
	c.url = serve(t).URL
	if err := c.Fetch(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		model string
		in    float64
		ok    bool
	}{
		{"claude-opus-5-5", 4, true},
		// Another provider's route: the maker's own price (DeepSeek's, by its model's name), not Venice's.
		{"mistral/deepseek-v4-1-flash-1017", 0.15, true},
		{"deepseek-official/deepseek-flash", 0.15, true},
		{"opencode-go/claude-haiku-5-5", 0.1, true},
		{"gpt-6-luna", 0.1, true},
		{"gpt-6.1-sol", 2, true},
		{"claude-opus-5-5-20261001", 4, true},
		{"some-unknown-model", 0, false},
		{"deepseek-v9-ultra", 0, false},
	} {
		r, ok := c.Rates(tc.model)
		if ok != tc.ok || r.Input != tc.in {
			t.Errorf("%s: %+v %v, want input %v %v", tc.model, r, ok, tc.in, tc.ok)
		}
	}
	// DeepSeek gives no cache-write price: those tokens are input.
	if r, _ := c.Rates("deepseek-flash"); r.CacheWrite != r.Input || r.CacheRead != 0.003 {
		t.Errorf("deepseek rates %+v", r)
	}
	got, _ := c.Cost("claude-opus-5-5", 1_000_000, 1_000_000, 10_000_000, 0)
	if math.Abs(got-(4+20+2)) > 1e-9 {
		t.Errorf("cost %v", got)
	}
	// Kept on disk: the next start prices at once.
	if _, ok := Open(dir).Rates("gpt-6-luna"); !ok {
		t.Error("catalogue not kept")
	}
}

func TestPricingProviderFirstAliasesAndMissingCacheRead(t *testing.T) {
	raw := `{
		"venice": {
			"models": {
				"deepseek-v4-1-flash-1017": {"cost": {"input": 0.3, "output": 1.2, "cache_read": 0.0075}}
			}
		},
		"togetherai": {
			"models": {
				"meta-llama-4-maverick": {"cost": {"input": 0.27, "output": 0.85}}
			}
		},
		"deepseek": {
			"models": {
				"deepseek-flash": {"name": "DeepSeek V4.1 Flash 1017", "cost": {"input": 0.15, "output": 0.6, "cache_read": 0.003}}
			}
		},
		"google": {
			"models": {
				"gemini-helium": {"cost": {"input": 0.1, "output": 0.4}},
				"gemini-4-neon": {"cost": {"input": 1.25, "output": 10}},
				"gemini-4-carbon": {"cost": {"input": 2.0, "output": 12}}
			}
		},
		"openai": {
			"models": {
				"gpt-5-3-codex": {"cost": {"input": 1.5, "output": 6.0}}
			}
		}
	}`
	c, err := Read(stringsReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	// Explicit models.dev provider hits before stripping provider/ to maker.
	if r, ok := c.Rates("venice/deepseek-v4-1-flash-1017"); !ok || r.Input != 0.3 {
		t.Fatalf("venice explicit provider: %+v %v", r, ok)
	}
	// Unknown route prefix still falls back to maker.
	if r, ok := c.Rates("mistral/deepseek-v4-1-flash-1017"); !ok || r.Input != 0.15 {
		t.Fatalf("mistral fallback to maker: %+v %v", r, ok)
	}
	// Non-whitelist models.dev provider ("togetherai") is priced, and missing cache_read defaults to 0.1x input.
	if r, ok := c.Rates("togetherai/meta-llama-4-maverick"); !ok || r.Input != 0.27 || math.Abs(r.CacheRead-0.027) > 1e-9 || r.CacheWrite != 0.27 {
		t.Fatalf("togetherai rates & 0.1x cacheRead fallback: %+v %v", r, ok)
	}
	// Aliases and -spark base fallback.
	for model, wantIn := range map[string]float64{
		"gemini-4-helium":                0.1,
		"gemini-pro-orchestrator-neon":   1.25,
		"Orchestrator (Neon)":            1.25,
		"gemini-pro-orchestrator":        2.0,
		"gemini-pro-orchestrator-carbon": 2.0,
		"Orchestrator (Carbon)":          2.0,
		"gpt-5.3-codex-spark":            1.5,
	} {
		if r, ok := c.Rates(model); !ok || math.Abs(r.Input-wantIn) > 1e-9 || math.Abs(r.CacheRead-0.1*wantIn) > 1e-9 {
			t.Errorf("%s: got %+v %v, want input %v", model, r, ok, wantIn)
		}
	}
}

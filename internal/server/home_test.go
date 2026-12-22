package server

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/gate"
	"github.com/kumoSleeping/iridium/internal/session"
	"github.com/kumoSleeping/iridium/internal/store"
)

// The home page's numbers are every caller's, a guest's too: everyone's tokens by day, though
// the usage it may read is its own; sums only, and the logins online by id, name and face alone
// (no path, no session; one not online not named).
func TestHomeSums(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	if err := w.l.s.st.AddUsage(store.Usage{Terminal: w.kumo, Session: "s1", Agent: "claude", Model: "m", Input: 5, Output: 3, CacheRead: 11, CacheWrite: 2}); err != nil {
		t.Fatal(err)
	}
	var all api.Usage
	w.l.want(200, "socket", "GET", "/v1/internal/usage?days=7", nil, &all)
	var want int64
	for _, r := range all.Rows {
		if r.Day == all.Days[6] {
			want += r.Input + r.Output + r.CacheRead + r.CacheWrite
		}
	}
	if want < 21 {
		t.Fatalf("usage: %+v", all)
	}
	var own api.Usage
	if code := w.get('B', "/v1/internal/usage?days=7", &own); code != 200 || len(own.Rows) != 0 {
		t.Fatalf("the guest's own usage: %d %+v", code, own)
	}
	code, raw := w.do('B', "GET", "/v1/internal/home", nil, "")
	if code != 200 {
		t.Fatalf("home: %d %s", code, raw)
	}
	var h api.Home
	w.get('B', "/v1/internal/home", &h)
	if len(h.Days) != 7 || h.Days[6].Day != all.Days[6] || h.Days[6].Tokens != want {
		t.Fatalf("days: %+v, want today %d", h.Days, want)
	}
	if h.Computers < 1 || h.ComputersOnline < 1 || h.Version == "" || h.Quota == nil {
		t.Fatalf("home: %+v", h)
	}
	if strings.Contains(raw, w.kumo) || strings.Contains(raw, w.guest) || strings.Contains(raw, w.l.work) {
		t.Fatalf("names a login not online, or a path: %s", raw)
	}
	if h.Online == nil || len(h.Online) != h.LoginsOnline {
		t.Fatalf("online: %+v", h)
	}

	// kumo opens a page: named to the guest, by its id, name and face alone.
	r := httptest.NewRequest("GET", "/", nil).WithContext(gate.NewContext(context.Background(), w.l.s.webWho(w.kumo, "kumo")))
	untrack := w.l.s.gate().Track(r, func() {})
	defer untrack()
	code, raw = w.do('B', "GET", "/v1/internal/home", nil, "")
	if code != 200 {
		t.Fatalf("home: %d %s", code, raw)
	}
	h = api.Home{}
	if err := json.Unmarshal([]byte(raw), &h); err != nil {
		t.Fatal(err)
	}
	if len(h.Online) != h.LoginsOnline || len(h.Online) < 1 || h.Online[0].ID != w.l.s.self+"/"+w.kumo || h.Online[0].Name != "kumo" {
		t.Fatalf("online: %+v", h.Online)
	}
	var fields struct {
		Online []map[string]any `json:"online"`
	}
	json.Unmarshal([]byte(raw), &fields)
	for _, o := range fields.Online {
		for k := range o {
			if k != "id" && k != "name" && k != "avatar" {
				t.Fatalf("online has %q: %s", k, raw)
			}
		}
	}
	if strings.Contains(raw, w.guest) || strings.Contains(raw, w.l.work) || strings.Contains(raw, w.a) {
		t.Fatalf("names the guest, a path or a session: %s", raw)
	}
}

// Home's 7-day tokens match scope=used: B's own people's turns on a linked Iridium A are included,
// while A's people's turns run on B are excluded.
func TestHomeIncludesFarUsage(t *testing.T) {
	t.Parallel()
	b, a := start(t), start(t)
	_ = pairLink(t, a, b)
	me := b.s.personID(b.s.meID())
	now := time.Now().UnixMilli()
	for _, x := range []struct {
		st *store.Store
		u  store.Usage
	}{
		{b.s.st, store.Usage{At: now, Terminal: me, Session: "b-local", Agent: "claude", Model: "m1", Input: 10, Output: 5}},
		{a.s.st, store.Usage{At: now, Terminal: me, Via: b.s.self, Session: "a-for-b", Agent: "agy", Model: "m2", Input: 100, Output: 50, CacheRead: 200}},
		{b.s.st, store.Usage{At: now, Terminal: a.s.self + "/someone", Via: a.s.self, Session: "b-for-a", Agent: "claude", Model: "m3", Input: 999}},
	} {
		if err := x.st.AddUsage(x.u); err != nil {
			t.Fatal(err)
		}
	}
	var h api.Home
	b.want(200, "web", "GET", "/v1/internal/home", nil, &h)
	const want int64 = 10 + 5 + 100 + 50 + 200
	if len(h.Days) != 7 || h.Days[6].Tokens != want {
		t.Fatalf("home today tokens = %+v, want %d", h.Days, want)
	}

	// PeerUsage stays allowed even when A removes B's wildcard Bash grant (per-person grant only)
	// or disables the Link switch (one-way / turned off): B can always read its own usage on A
	// without A showing up as missing.
	id, ok := a.s.links.Of(b.s.self)
	if !ok {
		t.Fatal("no Link from A to B")
	}
	if err := a.s.st.DropAccess("link:" + id); err != nil {
		t.Fatal(err)
	}
	a.want(200, "socket", "PUT", grantPath("link:"+id, me), api.MachineGrant{Admin: true, Bash: true}, nil)
	for _, on := range []bool{true, false} {
		a.want(200, "socket", "PATCH", "/v1/internal/serverlinks/"+id, api.ServerLinkPatch{On: &on}, nil)
		var u api.Usage
		b.want(200, "socket", "GET", "/v1/internal/usage?scope=used&days=7", nil, &u)
		if len(u.Missing) != 0 {
			t.Fatalf("on=%v: scope=used missing %v", on, u.Missing)
		}
		var h2 api.Home
		b.want(200, "socket", "GET", "/v1/internal/home", nil, &h2)
		if len(h2.Days) != 7 || h2.Days[6].Tokens != want {
			t.Fatalf("on=%v: home today tokens = %+v, want %d", on, h2.Days, want)
		}
	}

	// Optional timezone offset buckets home days by the caller's clock, matching /v1/internal/usage.
	b.want(400, "web", "GET", "/v1/internal/home?offset=99999", nil, nil)
	var hWest, hEast api.Home
	b.want(200, "web", "GET", "/v1/internal/home?offset=-39600", nil, &hWest)
	b.want(200, "web", "GET", "/v1/internal/home?offset=50400", nil, &hEast)
	if wantW := time.Now().In(time.FixedZone("", -39600)).Format(time.DateOnly); len(hWest.Days) != 7 || hWest.Days[6].Day != wantW {
		t.Fatalf("offset -11h: %+v, want today %s", hWest.Days, wantW)
	}
	if wantE := time.Now().In(time.FixedZone("", 50400)).Format(time.DateOnly); len(hEast.Days) != 7 || hEast.Days[6].Day != wantE {
		t.Fatalf("offset +14h: %+v, want today %s", hEast.Days, wantE)
	}
}

func TestHomeMergesPeerQuotaAndUpgradeNormalizesMultiHop(t *testing.T) {
	t.Parallel()
	startQuota := func(qs ...api.AgentQuota) *live {
		s, cfg, work := setupWith(t, func(o *session.Options) {
			b, err := json.Marshal(qs)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(o.Config.StatePath(), "quota.json"), b, 0o600); err != nil {
				t.Fatal(err)
			}
		})
		return serveLive(t, s, cfg, work, nil)
	}
	now := time.Now().UnixMilli()
	future := now + 2*3600_000
	peerB := startQuota(api.AgentQuota{
		Agent:    api.AgentCodex,
		PlanType: "pro",
		Windows:  []api.QuotaWindow{{Group: "weekly", Percent: 100, ResetsAt: future}},
		At:       now,
	})
	hubNode := startQuota(api.AgentQuota{
		Agent:    api.AgentCodex,
		PlanType: "pro",
		Windows:  []api.QuotaWindow{{Group: "weekly", Percent: 0, ResetsAt: future}},
		At:       now - 60_000,
	})
	_, _ = pairBoth(t, peerB, hubNode)

	var h api.Home
	hubNode.want(200, "web", "GET", "/v1/internal/home", nil, &h)
	// Dead local 0% codex must not mask peerB's 100% codex window on Home.
	var sawPeer100, sawDeadLocal0 bool
	for _, w := range h.Quota {
		if w.Agent == api.AgentCodex {
			if w.Node == peerB.s.self && w.Percent == 100 {
				sawPeer100 = true
			}
			if w.Node == "" && w.Percent == 0 {
				sawDeadLocal0 = true
			}
		}
	}
	if !sawPeer100 || sawDeadLocal0 {
		t.Fatalf("home quota = %+v, want peer 100%% without dead local 0%%", h.Quota)
	}

	// Local AddUsage invalidates homeCache immediately so the next GET /v1/internal/home sees new tokens.
	before := h.Days[6].Tokens
	if err := hubNode.s.st.AddUsage(store.Usage{At: now, Terminal: hubNode.s.personID(hubNode.s.meID()), Agent: "codex", Model: "gpt-5.3-codex", Input: 777}); err != nil {
		t.Fatal(err)
	}
	var hAfter api.Home
	hubNode.want(200, "web", "GET", "/v1/internal/home", nil, &hAfter)
	if hAfter.Days[6].Tokens != before+777 {
		t.Fatalf("home cache stale after AddUsage: got %d, want %d", hAfter.Days[6].Tokens, before+777)
	}

	// Multi-hop upgrade collapses <peerA>/<peerB>/alice -> terminal=<peerB>/alice, via=<peerA>,
	// while preserving local Bot logins <self>/<botApp>/<botLogin>.
	bot := hubNode.newApp("bot")
	localBotLogin := hubNode.s.self + "/" + bot.App.ID + "/u1"
	const peerC = "cccccccccccccccc"
	multiHop := peerB.s.self + "/" + peerC + "/alice"
	for _, row := range []store.Usage{
		{At: now, Terminal: multiHop, Agent: "codex", Model: "m-hop", Input: 11},
		{At: now, Terminal: localBotLogin, Via: bot.App.ID, Agent: "codex", Model: "m-bot", Input: 22},
	} {
		if err := hubNode.s.st.AddUsage(row); err != nil {
			t.Fatal(err)
		}
	}
	if err := hubNode.s.upgradeNormalizeMultiHopUsage(); err != nil {
		t.Fatal(err)
	}
	rows, err := hubNode.s.st.UsageSince(0)
	if err != nil {
		t.Fatal(err)
	}
	var sawNormalized, sawBotPreserved bool
	for _, r := range rows {
		if r.Model == "m-hop" && r.Terminal == peerC+"/alice" && r.Via == peerB.s.self {
			sawNormalized = true
		}
		if r.Model == "m-bot" && r.Terminal == localBotLogin {
			sawBotPreserved = true
		}
	}
	if !sawNormalized || !sawBotPreserved {
		t.Fatalf("after multi-hop upgrade: normalized=%v botPreserved=%v rows=%+v", sawNormalized, sawBotPreserved, rows)
	}
}

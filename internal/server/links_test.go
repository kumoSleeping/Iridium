package server

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
	serverlink "github.com/kumoSleeping/iridium/internal/link"
)

func init() { serverlink.PairEvery = 30 * time.Millisecond }

// A link made with no TOKEN pairs at B (docs/link.md "建立"): this Iridium asks B's pairing route
// by its name, both show the code, and a person at B allowing it once gives the TOKEN and
// approves the offered logins with it. Denied, it stays so till asked again.
func TestServerLinkPairs(t *testing.T) {
	t.Parallel()
	b, a := start(t), start(t)
	views := func() []serverlink.View {
		t.Helper()
		var vs []serverlink.View
		a.want(200, "socket", "GET", "/v1/internal/serverlinks", nil, &vs)
		return vs
	}
	// The link's view once ok says so of it, and B's pairing need by then.
	until := func(id, what string, ok func(v serverlink.View) bool) serverlink.View {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			for _, v := range views() {
				if v.ID == id && ok(v) {
					return v
				}
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s: %+v", what, views())
			}
		}
	}
	pairNeed := func(name string) api.Need {
		t.Helper()
		var ns api.Needs
		b.want(200, "socket", "GET", "/v1/internal/needs", nil, &ns)
		for _, n := range ns.Pending {
			if n.Kind == api.NeedAppJoin && n.Name == name {
				return n
			}
		}
		t.Fatalf("no pairing need for %s at B: %+v", name, ns)
		return api.Need{}
	}
	var made serverlink.View
	a.want(200, "socket", "POST", "/v1/internal/serverlinks", serverlink.NewLink{Name: "Bee", URL: b.base, As: "east"}, &made)
	v := until(made.ID, "no code", func(v serverlink.View) bool { return v.Pairing == "pending" && v.Code != "" })
	nd := pairNeed("east")
	if nd.Code != v.Code || nd.Pair == nil || nd.Pair.Type != "iridium" || !slices.ContainsFunc(nd.Pair.Logins, func(l api.PairLogin) bool { return l.ID == "claude" }) || !slices.ContainsFunc(nd.Pair.Logins, func(l api.PairLogin) bool { return l.ID == "codex" }) {
		t.Fatalf("B's need %+v (pair %+v), A shows %s", nd, nd.Pair, v.Code)
	}
	b.want(200, "socket", "POST", "/v1/internal/needs/"+nd.ID, api.NeedAnswer{Allow: true}, nil)
	v = until(made.ID, "not linked", func(v serverlink.View) bool {
		return v.Connected && v.Pairing == "" && len(v.Offered) > 0 && !slices.ContainsFunc(v.Offered, func(o serverlink.OfferState) bool { return o.State != "ok" })
	})
	if v.Code != "" {
		t.Fatalf("a paired link still shows a code: %+v", v)
	}
	// No login waits at B: they came approved with the pairing.
	var ns api.Needs
	b.want(200, "socket", "GET", "/v1/internal/needs", nil, &ns)
	if len(ns.Pending) != 0 {
		t.Fatalf("needs left at B: %+v", ns.Pending)
	}
	var apps api.Apps
	b.want(200, "socket", "GET", "/v1/internal/apps", nil, &apps)
	if !slices.ContainsFunc(apps.Apps, func(x api.App) bool { return x.Name == "east" && x.Type == "iridium" }) {
		t.Fatalf("B's apps: %+v", apps.Apps)
	}
	// The TOKEN is kept, never listed.
	raw, _ := json.Marshal(views())
	if tok := a.s.links.Tokens()[made.ID]; tok == "" || strings.Contains(string(raw), tok) {
		t.Fatalf("TOKEN kept %v, listed: %s", tok != "", raw)
	}

	// Another, denied at B: it stays denied; asked again, a new code waits.
	var two serverlink.View
	a.want(200, "socket", "POST", "/v1/internal/serverlinks", serverlink.NewLink{URL: b.base, As: "west"}, &two)
	v = until(two.ID, "no code", func(v serverlink.View) bool { return v.Pairing == "pending" && v.Code != "" })
	first := v.Code
	a.want(400, "socket", "POST", "/v1/internal/serverlinks/"+two.ID+"/pair", nil, nil)
	b.want(200, "socket", "POST", "/v1/internal/needs/"+pairNeed("west").ID, api.NeedAnswer{Allow: false}, nil)
	until(two.ID, "not denied", func(v serverlink.View) bool { return v.Pairing == "denied" && v.Code == "" && !v.Connected })
	a.want(200, "socket", "POST", "/v1/internal/serverlinks/"+two.ID+"/pair", nil, nil)
	v = until(two.ID, "no new code", func(v serverlink.View) bool { return v.Pairing == "pending" && v.Code != "" })
	if nd := pairNeed("west"); nd.Code != v.Code {
		t.Fatalf("asked again: B's code %s, A's %s (first %s)", nd.Code, v.Code, first)
	}
	a.want(200, "socket", "DELETE", "/v1/internal/serverlinks/"+two.ID, nil, nil)
}

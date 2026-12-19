package server

import (
	"slices"
	"testing"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/store"
)

func TestLinkAccessAskAndReverseOffer(t *testing.T) {
	t.Parallel()
	// Spoke (behind NAT, no public URL) pairs one-way outbound to Hub (public URL).
	hub := start(t)
	spoke := start(t)
	hub.want(200, "socket", "PUT", "/v1/internal/public", api.SetPublic{Origin: hub.base}, nil)

	hubAdmin := hub.addPanel("hubadmin")
	spokeAdmin := spoke.addPanel("spokeadmin")
	spokeMember := spoke.addGuest("spokemember")
	_ = spoke.s.setHostAccess(spokeMember, store.Access{Bash: true, All: true, Harness: []string{"claude"}})

	// Pair Spoke -> Hub one-way (Hub ends up with inbound-only unshared transport link to Spoke).
	pairLink(t, spoke, hub)
	waitLinkOnline(t, spoke, hub)

	hubLink, ok := hub.s.links.ByApp(spoke.s.self)
	if !ok || hubLink.URL != "" || len(hubLink.Offered) > 0 || hubLink.All {
		t.Fatalf("expected unshared inbound link on hub, got ok=%t %+v", ok, hubLink)
	}

	// 1. Hub admin offers outbound share back to Spoke over existing connection (#987).
	var offer api.LinkOfferAsk
	if code := hub.asLogin(hub.s.webToken, hubAdmin, "POST", "/v1/internal/nodes/"+spoke.s.self+"/offer-link", api.NewLinkOfferAsk{
		Harness: []string{"claude", "codex"},
		All:     true,
	}, &offer); code != 200 {
		t.Fatalf("offer-link: %d", code)
	}

	// Spoke admin sees NeedLinkOffer in /v1/internal/needs and approves it.
	var offerNeedID string
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		var ns api.Needs
		if code := spoke.asLogin(spoke.s.webToken, spokeAdmin, "GET", "/v1/internal/needs", nil, &ns); code == 200 {
			if i := slices.IndexFunc(ns.Pending, func(n api.Need) bool { return n.Kind == api.NeedLinkOffer }); i >= 0 {
				offerNeedID = ns.Pending[i].ID
				break
			}
		}
		if time.Now().After(end) {
			t.Fatal("spoke never received NeedLinkOffer")
		}
	}
	if code := spoke.asLogin(spoke.s.webToken, spokeAdmin, "POST", "/v1/internal/needs/"+offerNeedID, api.NeedAnswer{Allow: true}, nil); code != 200 {
		t.Fatalf("approve NeedLinkOffer: %d", code)
	}

	// Hub's inbound transport link flips to active outbound Link sharing claude+codex, granting spokeAdmin Admin.
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		l, exists := hub.s.links.ByApp(spoke.s.self)
		if exists && !l.ReceiveOnly && l.On && l.All && len(l.Offered) == 2 {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("hub link did not activate after approval: %+v", l)
		}
	}

	// 2. Verify Plan 1 per-person union auto-sync (#1022):
	// Remove any wildcard row, clear spokeAdmin's initial grant, and grant spokeMember [pi] + group g1
	// and spokeAdmin [dsh] + group g2 directly without touching serverlinks PATCH; Hub's Link scope
	// automatically becomes the union ([pi, dsh], groups [g1, g2]), while unconfigured strangers get zero!
	g1, err := hub.s.st.AddWorkspace("proj-a", hub.work+"/a")
	if err != nil {
		t.Fatal(err)
	}
	g2, err := hub.s.st.AddWorkspace("proj-b", hub.work+"/b")
	if err != nil {
		t.Fatal(err)
	}
	hubLink, _ = hub.s.links.ByApp(spoke.s.self)
	_ = hub.asLogin(hub.s.webToken, hubAdmin, "DELETE", grantPath("link:"+hubLink.ID, spoke.s.self+"/*"), nil, nil)
	if code := hub.asLogin(hub.s.webToken, hubAdmin, "PUT", grantPath("link:"+hubLink.ID, spoke.s.personID(spokeAdmin)), map[string]any{
		"admin":     false,
		"all":       false,
		"guilds":    []int64{g2},
		"harness":   []string{"dsh"},
		"shareLink": false,
	}, nil); code != 200 {
		t.Fatalf("set spokeAdmin per-person grant: %d", code)
	}
	if code := hub.asLogin(hub.s.webToken, hubAdmin, "PUT", grantPath("link:"+hubLink.ID, spoke.s.personID(spokeMember)), map[string]any{
		"admin":     false,
		"all":       false,
		"guilds":    []int64{g1},
		"harness":   []string{"pi"},
		"shareLink": false,
	}, nil); code != 200 {
		t.Fatalf("set spokeMember per-person grant: %d", code)
	}
	hubLink, _ = hub.s.links.ByApp(spoke.s.self)
	if gotKinds := offerKinds(hubLink.Offered); !slices.Equal(gotKinds, []api.Agent{api.AgentClaude, api.AgentCodex}) || !hubLink.All || len(hubLink.Groups) != 0 {
		t.Fatalf("member edits must not rewrite Link ceiling, got kinds=%v all=%t groups=%v", gotKinds, hubLink.All, hubLink.Groups)
	}
	if stranger := hub.s.linkRow(hubLink, spoke.s.personID("stranger"), true); stranger.Admin || stranger.All || len(stranger.Guilds) != 0 || len(stranger.Harness) != 0 {
		t.Fatalf("unconfigured stranger should have zero permissions, got %+v", stranger)
	}

	// 3. spokeMember sends POST ask-access to Hub requesting claude + admin (#954, #990).
	var ask api.LinkAccessAsk
	if code := spoke.asLogin(spoke.s.webToken, spokeMember, "POST", "/v1/internal/nodes/"+hub.s.self+"/ask-access", api.NewLinkAccessAsk{
		Harness: []string{"claude"},
		Admin:   true,
		Note:    "need claude",
	}, &ask); code != 200 {
		t.Fatalf("ask-access: %d", code)
	}

	var askNeedID string
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		var ns api.Needs
		if code := hub.asLogin(hub.s.webToken, hubAdmin, "GET", "/v1/internal/needs", nil, &ns); code == 200 {
			if i := slices.IndexFunc(ns.Pending, func(n api.Need) bool { return n.Kind == api.NeedLinkAccess }); i >= 0 {
				askNeedID = ns.Pending[i].ID
				break
			}
		}
		if time.Now().After(end) {
			t.Fatal("hub never received NeedLinkAccess")
		}
	}
	if code := hub.asLogin(hub.s.webToken, hubAdmin, "POST", "/v1/internal/needs/"+askNeedID, api.NeedAnswer{Allow: true}, nil); code != 200 {
		t.Fatalf("approve NeedLinkAccess: %d", code)
	}

	hubLink, _ = hub.s.links.ByApp(spoke.s.self)
	granted := hub.s.linkRow(hubLink, spoke.s.personID(spokeMember), true)
	if !granted.Admin || !granted.Bash || !slices.Contains(granted.Harness, "claude") || !slices.Contains(granted.Harness, "pi") {
		t.Fatalf("spokeMember grant after approval: %+v", granted)
	}
	if !slices.Contains(offerKinds(hubLink.Offered), api.AgentClaude) {
		t.Fatalf("approving claude ask should auto-union claude into Link offers, got %v", offerKinds(hubLink.Offered))
	}
	if def := hub.s.linkRow(hubLink, spoke.s.personID("stranger"), true); def.Admin || len(def.Harness) != 0 || len(def.Guilds) != 0 {
		t.Fatalf("stranger should still have zero permissions, got %+v", def)
	}

	// 4. Deleting a member row revokes that member without rewriting the Link's ceiling.
	if code := hub.asLogin(hub.s.webToken, hubAdmin, "DELETE", grantPath("link:"+hubLink.ID, spoke.s.personID(spokeAdmin)), nil, nil); code != 200 {
		t.Fatalf("delete spokeAdmin grant: %d", code)
	}
	hubLink, _ = hub.s.links.ByApp(spoke.s.self)
	if gotKinds := offerKinds(hubLink.Offered); !slices.Equal(gotKinds, []api.Agent{api.AgentClaude, api.AgentCodex}) || !hubLink.All || len(hubLink.Groups) != 0 {
		t.Fatalf("deleting member must leave Link ceiling intact, got kinds=%v all=%t groups=%v", gotKinds, hubLink.All, hubLink.Groups)
	}
	if gone := hub.s.linkRow(hubLink, spoke.s.personID(spokeAdmin), true); gone.Admin || len(gone.Harness) != 0 || len(gone.Guilds) != 0 {
		t.Fatalf("deleted spokeAdmin should have zero permissions, got %+v", gone)
	}
}

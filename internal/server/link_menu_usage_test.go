package server

import (
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
	serverlink "github.com/kumoSleeping/iridium/internal/link"
	"github.com/kumoSleeping/iridium/internal/satori"
	"github.com/kumoSleeping/iridium/internal/store"
)

// Channels shared via a Link's folder group list every sharing Link in ChannelMembers.Apps
// (so right-click 唤醒 and 审批 menus list all Links sharing the channel, not only one explicitly
// written into the channel's people table), while unrelated Links stay excluded.
func TestPeopleOfIncludesGroupSharedLinks(t *testing.T) {
	a := startWith(t, withDiscover(t))
	b := startWith(t, withDiscover(t))
	c := startWith(t, withDiscover(t))
	d := startWith(t, withDiscover(t))

	// Pair b, c, d to a with distinct names (each gets a back-link at a).
	pairTo := func(peer *live, as string) string {
		t.Helper()
		peer.s.linkOrigin = peer.base
		var made serverlink.View
		peer.want(200, "socket", "POST", "/v1/internal/serverlinks", serverlink.NewLink{Name: "HostA", URL: a.base, As: as}, &made)
		deadline := time.Now().Add(15 * time.Second)
		for {
			var ns api.Needs
			a.want(200, "socket", "GET", "/v1/internal/needs", nil, &ns)
			i := slices.IndexFunc(ns.Pending, func(n api.Need) bool { return n.Kind == api.NeedAppJoin && n.Name == as })
			if i >= 0 {
				a.want(200, "socket", "POST", "/v1/internal/needs/"+ns.Pending[i].ID, api.NeedAnswer{Allow: true}, nil)
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("no pairing need at a for %s", as)
			}
			time.Sleep(20 * time.Millisecond)
		}
		for {
			if id, ok := a.s.linkc.Of(peer.s.self); ok && a.s.linkc.Online(id) {
				if pid, pok := peer.s.linkc.Of(a.s.self); pok && peer.s.linkc.Online(pid) {
					return peer.s.self
				}
			}
			if time.Now().After(deadline) {
				t.Fatalf("link between %s and a never came online", as)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	bApp := pairTo(b, "peer-b")
	cApp := pairTo(c, "peer-c")
	dApp := pairTo(d, "peer-d")

	g, err := a.s.st.AddWorkspace("shared", a.work)
	if err != nil {
		t.Fatal(err)
	}
	var made satori.Channel
	a.wantSat(200, "web", "channel.create", map[string]any{"data": map[string]any{"name": "room"}, "_data": map[string]any{"cwd": atHost(a.work)}}, &made)
	a.s.st.Assign(made.ID, g, true)

	// Share group g with b and c ONLY (not d), and do NOT add b/* or c/* to channel people.
	for _, peer := range []struct {
		app string
		who string
	}{
		{bApp, b.s.personID(b.s.meID())},
		{cApp, c.s.personID(c.s.meID())},
	} {
		lk, ok := a.s.links.ByApp(peer.app)
		if !ok {
			t.Fatalf("no link on a for %s", peer.app)
		}
		a.want(200, "socket", "PUT", grantPath("link:"+lk.ID, peer.who), api.MachineGrant{Guilds: []int64{g}}, nil)
	}

	var joined api.ChannelMembers
	a.want(200, "web", "POST", "/v1/internal/channels/"+made.ID+"/members", api.NewMember{Agent: api.AgentClaude, Nick: "Mio"}, &joined)
	var mio string
	for _, m := range joined.Members {
		if m.Nick == "Mio" {
			mio = m.Member
		}
	}
	if mio == "" {
		t.Fatal("Mio not found in channel members")
	}

	checkApps := func(where string, ms api.ChannelMembers) {
		t.Helper()
		byID := map[string]api.ChannelApp{}
		for _, app := range ms.Apps {
			byID[app.ID] = app
		}
		for _, wantID := range []string{bApp, cApp} {
			got, ok := byID[wantID]
			if !ok {
				t.Fatalf("%s: missing shared Link %s in Apps: %+v", where, wantID, ms.Apps)
			}
			if got.Type != linkAppType || !got.Whole || got.Member != wantID+"/*" {
				t.Fatalf("%s: unexpected Link app %+v", where, got)
			}
		}
		if _, leaked := byID[dApp]; leaked {
			t.Fatalf("%s: unshared Link %s leaked into Apps: %+v", where, dApp, ms.Apps)
		}
	}

	var localMs api.ChannelMembers
	a.want(200, "web", "GET", "/v1/internal/channels/"+made.ID+"/members", nil, &localMs)
	checkApps("local", localMs)

	farCh := url.PathEscape(a.s.self + "/" + made.ID)
	var farMs api.ChannelMembers
	b.want(200, "web", "GET", "/v1/internal/channels/"+farCh+"/members", nil, &farMs)
	checkApps("far(b)", farMs)

	// Right-click menu actions from b on a's channel: changing approvers requires admin[bash].
	if lid, ok := a.s.links.Of(b.s.self); ok {
		a.want(200, "socket", "PUT", grantPath("link:"+lid, b.s.personID(b.s.meID())), api.MachineGrant{Admin: true, Bash: true}, nil)
	}
	on := []api.Trigger{{Message: &api.MessageTrigger{From: []string{cApp + "/*"}}}}
	approvers := []string{cApp + "/*"}
	var patched api.ChannelMembers
	b.want(200, "web", "PATCH", "/v1/internal/channels/"+farCh+"/members/"+url.PathEscape(mio), api.MemberPatch{On: &on, Approvers: &approvers}, &patched)
	var gotMio *api.ChannelMember
	for i := range patched.Members {
		if patched.Members[i].Member == mio {
			gotMio = &patched.Members[i]
		}
	}
	if gotMio == nil || len(gotMio.On) != 1 || !slices.Equal(gotMio.On[0].Message.From, []string{cApp + "/*"}) || !slices.Equal(gotMio.Approvers, approvers) {
		t.Fatalf("patched Mio mismatch: %+v", gotMio)
	}
}

// GET /v1/internal/usage?session=<node>/<id> returns this node's usage at that linked Iridium
// (for managers who may read what that Link shares), never leaking the peer's private users.
func TestUsageRemoteSession(t *testing.T) {
	a := startWith(t, withDiscover(t))
	b := startWith(t, withDiscover(t))
	pairBoth(t, a, b)

	now := time.Now().UnixMilli()
	// Row at b counted to a's person vs row counted to b's own private person.
	aPerson := a.s.personID(a.s.meID())
	bPerson := b.s.personID(b.s.meID())
	if err := b.s.st.AddUsage(store.Usage{At: now, Terminal: aPerson, Via: a.s.self, Session: "s-at-b", Agent: "claude", Model: "claude-opus-5-5", Input: 123, Output: 45}); err != nil {
		t.Fatal(err)
	}
	if err := b.s.st.AddUsage(store.Usage{At: now, Terminal: bPerson, Session: "s-private-b", Agent: "claude", Model: "claude-haiku-5-5", Input: 999, Output: 11}); err != nil {
		t.Fatal(err)
	}

	var u api.Usage
	a.want(200, "web", "GET", "/v1/internal/usage?days=7&session="+url.QueryEscape(b.s.self+"/s-at-b"), nil, &u)
	var models []string
	for _, r := range u.Rows {
		models = append(models, r.Model)
	}
	if !slices.Contains(models, "claude-opus-5-5") {
		t.Fatalf("expected peer usage row claude-opus-5-5, got %+v", u.Rows)
	}
	if slices.Contains(models, "claude-haiku-5-5") {
		t.Fatalf("peer private usage leaked: %+v", u.Rows)
	}

	// A non-manager app on a is forbidden from reading remote node usage.
	bot := a.newApp("usage-bot")
	a.want(403, bot.Token, "GET", "/v1/internal/usage?days=7&session="+url.QueryEscape(b.s.self+"/s-at-b"), nil, nil)
}

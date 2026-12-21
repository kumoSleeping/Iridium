package server

import (
	"net/url"
	"strings"
	"testing"

	"github.com/kumoSleeping/iridium/internal/access"
	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/satori"
	"github.com/kumoSleeping/iridium/internal/store"
)

// The words of a refusal at this Iridium: the right it needs, and who can grant it, where.
func TestDeniedWords(t *testing.T) {
	here := rightsOf{node: "otae", person: "natsu", tier: "Restricted"}
	link := rightsOf{node: "otae", linked: true, peer: "Kumo-2", person: "kumo", tier: "Restricted"}
	back := rightsOf{node: "otae", linked: true, back: true, peer: "Kumo-2", person: "kumo"}
	app := rightsOf{node: "otae", person: "app bot"}
	pair := rightsOf{node: "otae", linked: true, peer: "Kumo-2", person: "kumo", bound: "natsu", tier: "Restricted"}
	agent := caller{agent: true, session: "s1"}
	for _, tc := range []struct {
		need         access.Need
		at           rightsOf
		c            caller
		lacks, gives string
	}{
		{access.NeedAdmin, here, caller{}, "Member on otae", "a Member of otae can give natsu Member in Settings › 成员"},
		{access.NeedBash, here, caller{}, "Member on otae", "a Member of otae can give natsu Member in Settings › 成员"},
		{access.NeedBash, link, caller{}, "Member on otae's Link for Kumo-2", "a Member of otae can give kumo Member in Settings › Link › Kumo-2"},
		{access.NeedAdmin, pair, caller{}, "Member on otae's Link for Kumo-2", "a Member of otae can give kumo Member in Settings › Link › Kumo-2, or give natsu (the same person here) Member in Settings › 成员"},
		{access.NeedShared, link, caller{}, "the channel's folder group shared on otae's Link for Kumo-2", "the Master or a Member of otae can share that folder group with Kumo-2 in Settings › Link › Kumo-2"},
		{access.NeedBash, back, caller{}, "Member on otae's Link for Kumo-2", "otae takes no other Iridium's call for its own people: kumo acts on otae directly"},
		{access.NeedPerson, here, agent, "a person, in person, not an agent's ir", "ask natsu to do it in person"},
		{access.NeedAdmin, app, caller{}, "Member on otae", ""},
		{access.NeedRule, here, caller{}, "", ""},
	} {
		if got := lacking(tc.need, tc.at); got != tc.lacks {
			t.Errorf("lacking %d: %q, want %q", tc.need, got, tc.lacks)
		}
		if got := granting(tc.c, tc.need, tc.at); got != tc.gives {
			t.Errorf("granting %d: %q, want %q", tc.need, got, tc.gives)
		}
	}
	if !has("Member", access.NeedAdmin) || !has("Member", access.NeedBash) || has("Restricted", access.NeedAdmin) || has("Restricted (selected groups)", access.NeedUser) || has("Master", access.NeedGroups) || has("", access.NeedUser) {
		t.Fatal("has")
	}
}

// An agent of another Iridium, in a turn of a person with User on this one's Link, puts its own
// session in a channel the Link shares: refused, and the refusal says as whom, why and who can
// grant it (kumo, 2026-12-15).
func TestLinkAgentJoinRefusalSaysWhy(t *testing.T) {
	t.Parallel()
	a, b := start(t), start(t)
	pairBoth(t, a, b)
	g, err := b.s.st.AddWorkspace("g", b.work+"/g")
	if err != nil {
		t.Fatal(err)
	}
	var room satori.Channel
	b.wantSat(200, "web", "channel.create", map[string]any{"data": map[string]any{"name": "room"}, "_data": map[string]any{"cwd": atHost(b.work)}}, &room)
	b.s.st.Assign(room.ID, g, true)
	lid, ok := b.s.links.Of(a.s.self)
	if !ok {
		t.Fatal("no link of A at B")
	}
	// A's person: User on B's Link, not Admin[Bash].
	if err := b.s.st.ChangeAccess("link:"+lid, a.s.personID(a.s.meID()), "", &store.Access{All: true}); err != nil {
		t.Fatal(err)
	}
	b.s.publishLinkAccess(lid)

	home := a.create(200, "web", api.NewSession{Agent: api.AgentClaude, Cwd: atHost(a.work), Text: "first"})
	a.waitReply("web", home, "ok: first")
	sid := a.agentOf(home)
	var raw string
	code := a.do("agent-in:"+sid, "POST", "/v1/internal/channels/"+url.PathEscape(b.s.self+"/"+room.ID)+"/members", api.NewMember{Session: sid}, &raw)
	if code != 403 || b.s.ch.In(room.ID, sid) {
		t.Fatalf("joined: %d %s", code, raw)
	}
	for _, want := range []string{
		`"code":"no_permission"`,
		"Adding an existing session to a channel is refused: it needs Member on " + b.s.ownName() + "'s Link for " + b.s.nodeName(a.s.self),
		"through its Link, with Restricted",
		"can give ", "Member in Settings › Link › " + b.s.nodeName(a.s.self),
	} {
		if !strings.Contains(raw, want) {
			t.Errorf("the refusal says no %q: %s", want, raw)
		}
	}
}

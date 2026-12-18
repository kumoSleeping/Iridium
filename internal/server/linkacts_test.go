package server

import (
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/gate"
	"github.com/kumoSleeping/iridium/internal/ident"
	"github.com/kumoSleeping/iridium/internal/place"
	"github.com/kumoSleeping/iridium/internal/satori"
	"github.com/kumoSleeping/iridium/internal/store"
)

// What a person here does to an agent of a channel another Iridium shares (docs/link.md "谁";
// kumo, 2026-12-08: 远端和本地一样): its model, effort, stop, its command (/compact), its
// wake-up, its model menu's list, out of the channel, done there as that person's login there,
// which that Iridium takes for a guest of the channels the link shares: what it lets such a guest
// do goes, what it does not comes back as its refusal. 存为角色 keeps a role here, of what that
// one says of the agent. A guest here does none of it.
func TestLinkRemoteActs(t *testing.T) {
	t.Parallel()
	b, a := start(t), start(t)
	node, room, _ := remoteRoom(t, a, b)
	a.want(200, "web", "POST", "/v1/internal/channels/"+room+"/members", api.NewMember{Agent: api.AgentClaude, Nick: "Mio"}, nil)
	a.want(200, "web", "POST", "/v1/internal/channels/"+room+"/members", api.NewMember{Agent: api.AgentClaude, Nick: "Kai"}, nil)
	worker, kai := "", ""
	var ms api.ChannelMembers
	a.want(200, "web", "GET", "/v1/internal/channels/"+room+"/members", nil, &ms)
	for _, m := range ms.Members {
		switch {
		case m.Session != "" && m.Nick == "Kai":
			kai = m.Session
		case m.Session != "":
			worker = m.Session
		}
	}
	if worker == "" || kai == "" {
		t.Fatalf("no agent in room: %+v", ms)
	}
	ch := url.PathEscape(node + "/" + room)
	rec := url.PathEscape(node + "/" + worker)
	member := url.PathEscape(node + "/agent:" + worker)

	// Its model and effort, set from B.
	b.want(200, "web", "PUT", "/v1/internal/sessions/"+rec+"/model", api.SetModel{Model: "haiku"}, nil)
	b.want(200, "web", "PUT", "/v1/internal/sessions/"+rec+"/effort", api.SetEffort{Effort: "high"}, nil)
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		var st api.SessionState
		a.want(200, "web", "GET", "/v1/internal/sessions/"+worker, nil, &st)
		if st.Pick == "haiku" && st.Effort == "high" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("its model and effort at A: %q %q", st.Pick, st.Effort)
		}
	}
	// Its turn stopped, as a guest of the channel stops it.
	b.want(200, "web", "POST", "/v1/internal/sessions/"+rec+"/interrupt", nil, nil)
	// What it may run with, as A says.
	var choices api.AgentChoices
	b.want(200, "web", "GET", "/v1/internal/agents/claude/choices?channel="+ch, nil, &choices)

	// Its wake-up: senders named as here (B's own login, an agent of A's), as there at A.
	me := b.s.personID(b.s.meID())
	on := []api.Trigger{{Message: &api.MessageTrigger{From: []string{"*", me, node + "/agent:" + kai}}}}
	var got api.ChannelMembers
	b.want(200, "web", "PATCH", "/v1/internal/channels/"+ch+"/members/"+member, api.MemberPatch{On: &on}, &got)
	a.want(200, "web", "GET", "/v1/internal/channels/"+room+"/members", nil, &ms)
	at := slices.IndexFunc(ms.Members, func(m api.ChannelMember) bool { return m.Session == worker })
	if at < 0 || len(ms.Members[at].On) == 0 || ms.Members[at].On[0].Message == nil ||
		!slices.Equal(ms.Members[at].On[0].Message.From, []string{"*", me, ident.AgentOf(a.s.self, kai)}) {
		t.Fatalf("its wake-up at A: %+v", ms.Members)
	}
	// The members as B has them: its ids, the wake-up's senders as here.
	b.want(200, "web", "GET", "/v1/internal/channels/"+ch+"/members", nil, &got)
	at = slices.IndexFunc(got.Members, func(m api.ChannelMember) bool { return m.Member == node+"/agent:"+worker })
	if got.Channel != node+"/"+room || at < 0 || got.Members[at].Node != node || got.Members[at].Cwd != "" ||
		!slices.Equal(got.Members[at].On[0].Message.From, []string{"*", me, node + "/agent:" + kai}) {
		t.Fatalf("its members at B: %+v", got)
	}

	// A command to it: its alone, not said in the channel.
	var sent []satori.Message
	b.wantSat(200, "web", "message.create", map[string]any{"channel_id": node + "/" + room, "content": `<at id="` + node + `/agent:` + worker + `"/> /compact again`}, &sent)
	a.waitSaid("web", worker, " user /compact again")
	var page satori.BidiList[satori.Message]
	a.wantSat(200, "web", "message.list", map[string]any{"channel_id": room}, &page)
	for _, m := range page.Data {
		if strings.Contains(m.Content, "/compact") {
			t.Fatalf("a command said in the channel: %+v", m)
		}
	}

	// 存为角色: a role here, of what A says of it; no label, as it has no persona (a label only
	// with one).
	var role api.Role
	b.want(200, "web", "POST", "/v1/internal/roles", api.NewRole{Session: node + "/" + worker}, &role)
	if role.Agent != api.AgentClaude || role.Name != "" || role.Model != "haiku" || role.Effort != "high" {
		t.Fatalf("its role at B: %+v", role)
	}

	// As one of A's people not a guest: a mode that asks nobody too. Not an
	// agent of a channel not shared.
	b.want(200, "web", "PUT", "/v1/internal/sessions/"+rec+"/mode", api.SetMode{Mode: "bypassPermissions"}, nil)
	var made satori.Channel
	a.wantSat(200, "web", "channel.create", map[string]any{"data": map[string]any{"name": "hall"}, "_data": map[string]any{"cwd": atHost(a.work)}}, &made)
	a.want(200, "web", "POST", "/v1/internal/channels/"+made.ID+"/members", api.NewMember{Agent: api.AgentClaude, Nick: "Rio"}, nil)
	hidden := ""
	a.want(200, "web", "GET", "/v1/internal/channels/"+made.ID+"/members", nil, &ms)
	for _, m := range ms.Members {
		if m.Session != "" {
			hidden = m.Session
		}
	}
	if code := b.do("web", "PUT", "/v1/internal/sessions/"+url.PathEscape(node+"/"+hidden)+"/model", api.SetModel{Model: "haiku"}, nil); code < 400 {
		t.Fatalf("an agent of a channel not shared, from B: %d", code)
	}
	if code := b.do("web", "DELETE", "/v1/internal/channels/"+url.PathEscape(node+"/"+made.ID)+"/members/"+url.PathEscape(node+"/agent:"+hidden), nil, nil); code < 400 {
		t.Fatalf("a channel not shared, from B: %d", code)
	}

	// A guest of B's does none of it.
	guest := b.addGuest("visitor")
	as := http.Header{"Satori-Platform": {"ir_web"}, "Satori-User-ID": {guest}}
	for _, x := range []struct{ method, path string }{
		{"PUT", "/v1/internal/sessions/" + rec + "/model"},
		{"POST", "/v1/internal/sessions/" + rec + "/interrupt"},
		{"PATCH", "/v1/internal/channels/" + ch + "/members/" + member},
		{"DELETE", "/v1/internal/channels/" + ch + "/members/" + member},
	} {
		if code := b.doWith(b.s.webToken, x.method, x.path, map[string]any{}, nil, as); code != 403 {
			t.Fatalf("%s %s by a guest of B: %d", x.method, x.path, code)
		}
	}

	// Out of the channel.
	b.want(200, "web", "DELETE", "/v1/internal/channels/"+ch+"/members/"+member, nil, &got)
	a.want(200, "web", "GET", "/v1/internal/channels/"+room+"/members", nil, &ms)
	if slices.ContainsFunc(ms.Members, func(m api.ChannelMember) bool { return m.Session == worker }) {
		t.Fatalf("still in the channel at A: %+v", ms.Members)
	}
}

// A channel made in a group a link shares, by a person of the other Iridium, as a guest of it
// makes one (docs/link.md "对方 agent 的操作"): in the group's folder, its id here "<node>/<id>";
// moved in the list, pinned, coloured there as such a guest does; not in another folder, not in
// a group not shared, not moved out of its group.
func TestLinkRemoteChannelCreate(t *testing.T) {
	t.Parallel()
	// Folder groups listed (Satori's guilds): folder discovery at A.
	b, a := start(t), startWith(t, withStartedDiscover(t))
	if err := os.MkdirAll(a.work+"/g", 0755); err != nil {
		t.Fatal(err)
	}
	node, _, _ := remoteRoom(t, a, b)
	ws, err := a.s.st.Workspaces()
	if err != nil {
		t.Fatal(err)
	}
	g := slices.IndexFunc(ws, func(w store.Workspace) bool { return w.Name == "g" })
	if g < 0 {
		t.Fatalf("no group g: %+v", ws)
	}
	guild := fmt.Sprint(node, "/", ws[g].ID)
	var made satori.Channel
	b.wantSat(200, "web", "channel.create", map[string]any{"guild_id": guild, "data": map[string]any{"name": "new"}}, &made)
	id, ok := strings.CutPrefix(made.ID, node+"/")
	if !ok {
		t.Fatalf("its id at B: %q", made.ID)
	}
	c, is := a.s.ch.Channel(id)
	if !is || c.Name != "new" {
		t.Fatalf("not made at A: %+v", c)
	}
	var st api.SessionState
	a.want(200, "web", "GET", "/v1/internal/sessions/"+id, nil, &st)
	if st.Cwd != ws[g].Path || st.Workspace != ws[g].ID {
		t.Fatalf("its folder and group at A: %q %d", st.Cwd, st.Workspace)
	}
	// Moved in its group's list (dragged there), pinned, coloured: as a guest of it moves it.
	b.wantSat(200, "web", "channel.update", map[string]any{"channel_id": made.ID, "_data": map[string]any{"order": 12345, "pinned": true, "color": "blue"}}, nil)
	var rows []api.Session
	a.want(200, "web", "GET", "/v1/internal/sessions", nil, &rows)
	at := slices.IndexFunc(rows, func(r api.Session) bool { return r.ID == id })
	if at < 0 || rows[at].Order != 12345 || !rows[at].Pinned || rows[at].Color != "blue" {
		t.Fatalf("its place, pin and colour at A: %+v", rows)
	}
	// Another folder; a group not shared.
	if code := b.sat("web", "channel.create", map[string]any{"guild_id": guild, "_data": map[string]any{"cwd": atHost(a.work)}}, nil); code < 400 {
		t.Fatalf("a channel in another folder from B: %d", code)
	}
	h, err := a.s.st.AddWorkspace("h", a.work+"/h")
	if err != nil {
		t.Fatal(err)
	}
	if code := b.sat("web", "channel.create", map[string]any{"guild_id": fmt.Sprint(node, "/", h)}, nil); code < 400 {
		t.Fatalf("a channel in a group not shared from B: %d", code)
	}
	// Into another group, as one of A's people not a guest moves it.
	b.wantSat(200, "web", "channel.update", map[string]any{"channel_id": made.ID, "_data": map[string]any{"workspace": 0}}, nil)

	// The provider's grant governs creation even for logins without local Bash.
	link, ok := a.s.links.Of(b.s.self)
	if !ok {
		t.Fatal("missing offer on A")
	}
	for _, tc := range []struct {
		login string
		grant api.MachineGrant
	}{
		{"guildonly", api.MachineGrant{Guilds: []int64{ws[g].ID}}},
		{"user", api.MachineGrant{All: true}},
		{"admin", api.MachineGrant{Admin: true}},
	} {
		login := b.addGuest(tc.login)
		a.want(200, "socket", "PUT", grantPath("link:"+link, b.s.personID(login)), tc.grant, nil)
		// Wait for the same per-login view the sidebar receives.
		for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(15 * time.Millisecond) {
			var apps api.Apps
			if code := b.asLogin(b.s.webToken, login, "GET", "/v1/internal/apps", nil, &apps); code != 200 {
				t.Fatalf("apps: %d", code)
			}
			if slices.ContainsFunc(apps.Apps, func(app api.App) bool {
				grant := app.LinkGrant
				return app.ID == node && grant != nil && grant.Bash == tc.grant.Admin && grant.Admin == tc.grant.Admin && (grant.All || slices.Contains(grant.Guilds, ws[g].ID))
			}) {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("missing grant for %s", tc.login)
			}
		}
		var result satori.Channel
		b.wantSat(200, login, "channel.create", map[string]any{"guild_id": guild}, &result)
		if !strings.HasPrefix(result.ID, node+"/") {
			t.Fatalf("%s made remote channel %q", tc.login, result.ID)
		}
		if code := b.sat(login, "channel.create", map[string]any{"guild_id": fmt.Sprint(node, "/", h)}, nil); code < 400 {
			t.Fatalf("%s created in unshared group: %d", tc.login, code)
		}
		if tc.grant.Admin || tc.grant.All {
			path := "/v1/internal/channels/" + url.PathEscape(result.ID) + "/members"
			if code := b.asLogin(b.s.webToken, login, "POST", path, api.NewMember{Agent: api.AgentClaude}, nil); code != 200 {
				t.Fatalf("%s adding agent: %d", tc.login, code)
			}
			wantBypass := 403
			if tc.grant.Admin {
				wantBypass = 200
			}
			if code := b.asLogin(b.s.webToken, login, "POST", path, api.NewMember{Agent: api.AgentClaude, Mode: "bypassPermissions"}, nil); code != wantBypass {
				t.Fatalf("%s bypass mode: %d, want %d", tc.login, code, wantBypass)
			}
		}
	}
}

// Link is free (docs/link.md "Link 互信"): a person here
// reads and does to an agent of a channel another Iridium shares what one of that one's own
// people not a guest does: its whole state (its modes that ask nobody too), its rules, its card
// edited, a mode that asks nobody; an agent here of a turn of one not a guest's, or of a turn of
// that Iridium's own person, reads it as that person does; one of a guest's turn none of it.
func TestLinkRemoteFree(t *testing.T) {
	t.Parallel()
	b, a := start(t), start(t)
	node, room, whose := remoteRoom(t, a, b)
	var ms api.ChannelMembers
	a.want(200, "web", "POST", "/v1/internal/channels/"+room+"/members", api.NewMember{Agent: api.AgentClaude, Nick: "Mio"}, &ms)
	worker := ""
	for _, m := range ms.Members {
		if m.Session != "" {
			worker = m.Session
		}
	}
	rec := url.PathEscape(node + "/" + worker)

	var st api.SessionState
	b.want(200, "web", "GET", "/v1/internal/sessions/"+rec, nil, &st)
	if !slices.Contains(st.Modes, "bypassPermissions") || st.Asks == nil {
		t.Fatalf("its state from B, as one not a guest has it: %+v", st)
	}
	b.want(200, "web", "PUT", "/v1/internal/sessions/"+rec+"/mode", api.SetMode{Mode: "bypassPermissions"}, nil)
	b.want(200, "web", "GET", "/v1/internal/sessions/"+rec+"/rules", nil, nil)
	b.want(200, "web", "DELETE", "/v1/internal/sessions/"+rec+"/rules", nil, nil)

	// A command line in its folder, from B, read and ended by its run as named here.
	var run api.ShellStarted
	b.want(200, "web", "POST", "/v1/internal/sessions/"+rec+"/shell", api.ShellRun{Line: "echo far-hi"}, &run)
	if !strings.HasPrefix(run.Run, node+"/") {
		t.Fatalf("its run from B: %+v", run)
	}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		var out api.ShellOutput
		b.want(200, "web", "GET", "/v1/internal/shell/"+url.PathEscape(run.Run)+"?from=0", nil, &out)
		if strings.Contains(out.Data, "far-hi") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("its output from B: %+v", out)
		}
	}

	// Its card, edited from B.
	persona := "reads FASTSTREAM"
	b.want(200, "web", "PATCH", "/v1/internal/members/"+url.PathEscape(node+"/agent:"+worker), api.ProfilePatch{Persona: &persona}, nil)
	var card api.MemberCard
	a.want(200, "web", "GET", "/v1/internal/members/"+ident.AgentOf(a.s.self, worker), nil, &card)
	if card.Persona != persona {
		t.Fatalf("its card at A: %+v", card)
	}
	b.want(200, "web", "GET", "/v1/internal/members/"+url.PathEscape(node+"/agent:"+worker), nil, &card)
	if card.Persona != persona {
		t.Fatalf("its card read from B: %+v", card)
	}

	// A command not waiting anywhere: none (no longer refused as words not its own).
	b.wantSat(422, "web", "message.delete", map[string]any{"channel_id": node + "/" + room, "message_id": "no-such-input"}, nil)

	// B's agents: of a turn of one not a guest's, a turn on behalf of another node or a guest cannot use B's wildcard.
	mine := b.create(200, "socket", api.NewSession{Agent: api.AgentClaude, Cwd: atHost(b.work), Text: "hello"})
	b.waitReply("socket", mine, "ok: hello")
	guest := b.addGuest("visitor")
	for _, x := range []struct {
		who  gate.Identity
		want int
	}{
		{b.s.webWho(b.s.meID(), "me"), 200},
		{gate.Identity{App: node, Login: "otae", Name: "otae"}, 422},
		{b.s.webWho(guest, "visitor"), 403},
	} {
		b.s.noteOrigin(caller{Identity: x.who}, mine, "")
		if code := b.do("agent-in:"+mine, "GET", "/v1/internal/sessions/"+rec, nil, nil); code != x.want {
			t.Fatalf("its state read by an agent of %+v's turn: %d, want %d", x.who, code, x.want)
		}
	}
	// B's agent as the person it works for: A's words taken back, a message's
	// reactions cleared; its own words alone changed, as here (amend).
	var said []satori.Message
	a.wantSat(200, "web", "message.create", map[string]any{"channel_id": room, "content": "for any agent"}, &said)
	a.wantSat(200, "web", "reaction.create", map[string]any{"channel_id": room, "message_id": said[0].ID, "emoji": "👍"}, nil)
	b.s.noteOrigin(caller{Identity: b.s.webWho(b.s.meID(), "me")}, mine, "")
	b.wantSat(422, "agent-in:"+mine, "message.update", map[string]any{"channel_id": node + "/" + room, "message_id": said[0].ID, "content": "x"}, nil)
	b.wantSat(200, "agent-in:"+mine, "reaction.clear", map[string]any{"channel_id": node + "/" + room, "message_id": said[0].ID}, nil)
	b.wantSat(200, "agent-in:"+mine, "message.delete", map[string]any{"channel_id": node + "/" + room, "message_id": said[0].ID}, nil)

	// A login of an app's (A's person whose words woke it) is that login there, not its app.
	if as := b.s.linkLogin(caller{Identity: gate.Identity{App: node, Login: "otae", Name: "otae"}}, ""); as.For != node+"/otae" {
		t.Fatalf("for whom, of an app's login: %+v", as)
	}

	// B's agent is not a member of A's room. Its status tag still hands work to A's agent
	// as the person it works for at B, not as the agent's login (_data.for).
	lists := onFrom(whose + "/agent:" + mine)
	a.want(422, "web", "PATCH", "/v1/internal/channels/"+room+"/members/"+ident.AgentOf(a.s.self, worker), api.MemberPatch{On: &lists}, nil)
	me := b.s.meID()
	b.s.noteOrigin(caller{Identity: b.s.webWho(me, "me")}, mine, "")
	b.wantSat(200, "agent-in:"+mine, "message.list", map[string]any{"channel_id": node + "/" + room}, nil)
	b.wantSat(200, "agent-in:"+mine, "message.create", map[string]any{"channel_id": node + "/" + room, "_data": map[string]any{"text": "look\n<at id=\"" + node + "/agent:" + worker + "\" wait=\"look\"/>"}}, nil)
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if o, ok := a.s.originOf(worker); ok && o.App == whose && o.Login == me {
			break
		}
		if time.Now().After(deadline) {
			o, _ := a.s.originOf(worker)
			t.Fatalf("whose turn at A: %+v, want %s/%s", o, whose, me)
		}
	}
}

// The apps and logins among the people of a channel another Iridium shares (kumo #5108: 唤醒's
// list there is made as here), read from B by the members' route A answers for its own page too:
// those among that channel's people and no other app of A's, by their ids (an app its own, its
// login "<node>/<app>/<login>", B itself A's Link "<node>/<B there>/*"); a sender named by them is
// the one A has.
func TestLinkRemotePeopleApps(t *testing.T) {
	t.Parallel()
	b, a := start(t), start(t)
	node, room, whose := remoteRoom(t, a, b)
	a.want(200, "web", "POST", "/v1/internal/channels/"+room+"/members", api.NewMember{Agent: api.AgentClaude, Nick: "Mio"}, nil)
	bot, other := a.newApp("QQ").App.ID, a.newApp("Other").App.ID
	now := time.Now()
	for _, l := range [][2]string{{bot, "u1"}, {bot, "u2"}, {other, "x"}} {
		if _, err := a.s.st.AddApprovedLogin(l[0], l[1], l[1]+"_name", now); err != nil {
			t.Fatal(err)
		}
	}
	ch := url.PathEscape(node + "/" + room)
	app := func(ms api.ChannelMembers, id string) (api.ChannelApp, bool) {
		i := slices.IndexFunc(ms.Apps, func(x api.ChannelApp) bool { return x.ID == id })
		if i < 0 {
			return api.ChannelApp{}, false
		}
		return ms.Apps[i], true
	}
	logins := func(ms api.ChannelMembers, app string) (out []string) {
		for _, l := range ms.Logins {
			if l.App == app {
				out = append(out, l.Member+" "+l.Name+" "+l.Node)
			}
		}
		return out
	}

	// Everyone's channel: each app of A's whole, B itself as A's Link.
	a.want(200, "web", "PUT", "/v1/internal/channels/"+room+"/people", api.People{People: []string{"*"}}, nil)
	var got api.ChannelMembers
	b.want(200, "web", "GET", "/v1/internal/channels/"+ch+"/members", nil, &got)
	if x, ok := app(got, bot); !ok || x.Name != "QQ" || x.Member != node+"/"+bot+"/*" || !x.Whole {
		t.Fatalf("the Bot at B: %+v", got.Apps)
	}
	if l := logins(got, bot); !slices.Equal(l, []string{node + "/" + bot + "/u1 u1_name " + node, node + "/" + bot + "/u2 u2_name " + node}) {
		t.Fatalf("the Bot's logins at B: %q", l)
	}
	if x, ok := app(got, whose); !ok || x.Type != gate.TypeIridium || x.Member != whose+"/*" {
		t.Fatalf("B as A's Link: %+v", got.Apps)
	}
	if _, ok := app(got, other); !ok {
		t.Fatalf("the other app, of everyone: %+v", got.Apps)
	}

	// People chosen: the Bot's one login and B. The Bot by that login alone; the other app, not
	// among them, is not told.
	a.want(200, "web", "PUT", "/v1/internal/channels/"+room+"/people", api.People{People: []string{a.s.loginID(bot, "u1"), whose + "/*"}}, nil)
	var here api.ChannelMembers
	a.want(200, "web", "GET", "/v1/internal/channels/"+room+"/members", nil, &here)
	if x, ok := app(here, bot); !ok || x.Whole || x.Member != a.s.appMember(bot) || !slices.Equal(logins(here, bot), []string{a.s.loginID(bot, "u1") + " u1_name "}) {
		t.Fatalf("the Bot at A: %+v %+v", here.Apps, here.Logins)
	}
	got = api.ChannelMembers{}
	b.want(200, "web", "GET", "/v1/internal/channels/"+ch+"/members", nil, &got)
	if x, ok := app(got, bot); !ok || x.Whole || !slices.Equal(logins(got, bot), []string{node + "/" + bot + "/u1 u1_name " + node}) {
		t.Fatalf("the Bot at B, one login named: %+v %+v", got.Apps, got.Logins)
	}
	if _, ok := app(got, other); ok || len(logins(got, other)) != 0 {
		t.Fatalf("an app not among its people told to B: %+v %+v", got.Apps, got.Logins)
	}
	if len(got.Apps) != len(here.Apps) || len(got.Logins) != len(here.Logins) {
		t.Fatalf("B's %+v %+v, A's %+v %+v", got.Apps, got.Logins, here.Apps, here.Logins)
	}

	// Named as senders of a wake-up from B: at A the Bot's login and B's app whole, and back.
	worker := ""
	for _, m := range here.Members {
		if m.Session != "" {
			worker = m.Session
		}
	}
	from := []string{node + "/" + bot + "/u1", whose + "/*"}
	on := []api.Trigger{{Message: &api.MessageTrigger{From: from}}}
	got, here = api.ChannelMembers{}, api.ChannelMembers{}
	b.want(200, "web", "PATCH", "/v1/internal/channels/"+ch+"/members/"+url.PathEscape(node+"/agent:"+worker), api.MemberPatch{On: &on}, &got)
	a.want(200, "web", "GET", "/v1/internal/channels/"+room+"/members", nil, &here)
	at := slices.IndexFunc(here.Members, func(m api.ChannelMember) bool { return m.Session == worker })
	if at < 0 || len(here.Members[at].On) == 0 || !slices.Equal(here.Members[at].On[0].Message.From, from) {
		t.Fatalf("its wake-up at A: %+v", here.Members)
	}
	at = slices.IndexFunc(got.Members, func(m api.ChannelMember) bool { return m.Member == node+"/agent:"+worker })
	if at < 0 || len(got.Members[at].On) == 0 || !slices.Equal(got.Members[at].On[0].Message.From, from) {
		t.Fatalf("its wake-up at B: %+v", got.Members)
	}
}

// The receiving login needs no local shell to read a folder shared by
// another node with Admin[Bash]. The host still makes the access decision.
func TestSharedFolderGrant(t *testing.T) {
	t.Parallel()
	a, b := start(t), start(t)
	node, _, _ := remoteRoom(t, a, b)
	dir := filepath.Join(a.work, "g")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	login := b.addGuest("reader")
	if err := b.s.setHostAccess(login, store.Access{All: true}); err != nil {
		t.Fatal(err)
	}
	lid, ok := a.s.links.Of(b.s.self)
	if !ok {
		t.Fatal("missing link")
	}
	a.want(200, "socket", "PUT", grantPath("link:"+lid, b.s.personID(login)), api.MachineGrant{Admin: true, Bash: true}, nil)
	c := caller{Identity: b.s.webWho(login, "reader")}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if grant, ok := b.s.receivedGrant(c, node); ok && grant.Bash {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("grant not propagated")
		}
	}
	read := func(p string) int {
		return asWeb(b, login, "GET", "/v1/internal/web/files?path="+url.QueryEscape(p), nil, nil)
	}
	if code := read(place.Join("host@"+b.s.nodeName(node), dir)); code != 200 {
		t.Fatalf("shared host: %d", code)
	}
	if code := read(place.Join("host@"+b.s.ownName(), b.work)); code != 403 {
		t.Fatalf("local host: %d", code)
	}
}

func TestLinkFirstMessageInvitesAgent(t *testing.T) {
	a, b := start(t), start(t)
	node, room, peer := remoteRoom(t, a, b)
	link := b.s.links.List()[0]
	offers := []api.ServerLinkOffer{{Agent: api.AgentClaude, Login: "claude"}}
	b.want(200, "socket", "PATCH", "/v1/internal/serverlinks/"+link.ID, api.ServerLinkPatch{Offered: &offers}, nil)
	for deadline := time.Now().Add(5 * time.Second); !slices.Contains(a.s.sharesOf(peer), "claude"); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("peer did not offer claude")
		}
	}
	setup := api.ChannelSetup{Agents: []api.NewMember{{Node: peer, Agent: api.AgentClaude}}}
	b.wantSat(200, "web", "message.create", map[string]any{"channel_id": node + "/" + room, "content": "hello", "_data": map[string]any{"members": setup}}, nil)
	var members api.ChannelMembers
	a.want(200, "web", "GET", "/v1/internal/channels/"+room+"/members", nil, &members)
	if !slices.ContainsFunc(members.Members, func(m api.ChannelMember) bool { return m.Session != "" }) {
		t.Fatalf("no agent joined: %v", a.said("web", room))
	}
}

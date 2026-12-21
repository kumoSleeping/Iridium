package server

import (
	"strings"
	"testing"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/channel"
	"github.com/kumoSleeping/iridium/internal/satori"
)

// Words sent with members (message.create's _data.members; kumo, 2026-12-13: the empty channel's
// cards): the words land first, kept as they were typed (never "@pi hello"), then the agents come
// in, each told as guild-member-added and said in a line of Iridium's, and each, woken by the
// words of the one who brought it in, hears and answers them. The same input id sent again brings
// none in twice.
func TestWordsBringMembersIn(t *testing.T) {
	t.Parallel()
	l := start(t)
	var tok api.Token
	l.want(200, "socket", "POST", "/v1/internal/apps", api.NewApp{Name: "koishi"}, &tok)
	bot := l.botOf(tok.App.ID)
	w := l.satoriDial(nil)
	w.send(satori.OpIdentify, satori.Identify{Token: tok.Token})
	var ready satori.Ready
	if op, err := w.read(&ready); op != satori.OpReady || err != nil {
		t.Fatalf("READY: %d %v", op, err)
	}
	room := l.create(200, "socket", api.NewSession{Cwd: atHost(l.work), Members: &api.ChannelSetup{People: []string{l.s.self + "/*", l.s.loginID(tok.App.ID, bot)}}})
	const id = "0a1b2c3d-0000-4000-8000-000000000001"
	body := map[string]any{"channel_id": room, "content": "hello", "_data": map[string]any{"id": id, "members": api.ChannelSetup{Agents: []api.NewMember{{Agent: api.AgentClaude}, {Agent: api.AgentClaude}}}}}
	l.wantSat(200, "web", "message.create", body, nil)
	var seen []string
	added := 0
	w.event(func(ev satori.Event) bool {
		if ev.Channel == nil || ev.Channel.ID != room {
			return false
		}
		switch {
		case ev.Type == "guild-member-added" && ev.User != nil && strings.HasPrefix(ev.User.ID, l.s.self+"/agent:"):
			if ev.Member == nil || ev.Member.User == nil || ev.Member.User.ID != ev.User.ID {
				t.Fatalf("guild-member-added: member %+v", ev.Member)
			}
			seen = append(seen, "added")
			added++
			return added == 2
		case ev.Type == "message-created" && ev.XData != nil && ev.XData.Kind == "user":
			if ev.Message == nil || ev.Message.Content != "hello" {
				t.Fatalf("the words changed: %+v", ev.Message)
			}
			seen = append(seen, "words")
		}
		return false
	})
	if strings.Join(seen, " ") != "words added added" {
		t.Fatalf("events: %v", seen)
	}
	l.waitReply("web", room, "ok: hello")
	l.waitSaid("web", room, "@claude2 ", "ok: #1: hello")
	// Kept in that order: the words as typed first, then both join lines, then the agents' replies.
	said := l.said("web", room)
	var order []string
	for _, x := range said {
		switch f := strings.SplitN(x, " ", 3); {
		case strings.HasPrefix(f[1], "event:"):
			order = append(order, "join")
		case strings.HasPrefix(f[1], "@"):
			order = append(order, "reply")
		default:
			order = append(order, f[2])
		}
	}
	if strings.Join(order, "|") != "hello|join|join|reply|reply" {
		t.Fatalf("said: %q", said)
	}
	ags := l.s.ch.Agents(room)
	if len(ags) != 2 {
		t.Fatalf("%d agents in it, want 2", len(ags))
	}
	ms, _ := l.s.ch.Members(room)
	heard := 0
	for _, m := range ms {
		if m.Agent() && len(channel.TriggersOf(m.Triggers)) != 0 {
			heard++
		}
	}
	if heard != 2 {
		t.Fatalf("%d agents hear their inviter's words, want both: %+v", heard, ms)
	}
	// Sent again (the page lost the answer): no agent brought in twice.
	l.wantSat(200, "web", "message.create", body, nil)
	if n := len(l.s.ch.Agents(room)); n != 2 {
		t.Fatalf("%d agents in it, want 2", n)
	}
	// People are PUT …/people's, not the words'.
	bad := map[string]any{"channel_id": room, "content": "x", "_data": map[string]any{"members": api.ChannelSetup{People: []string{"*"}}}}
	l.wantSat(400, "web", "message.create", bad, nil)
}

// A rejected remote name must leave the channel open and explain the failed
// invitation without exposing the peer's raw error.
func TestTakenNameOnLinkedInvite(t *testing.T) {
	t.Parallel()
	provider, viewer := start(t), start(t)
	_, node := pairBoth(t, provider, viewer)
	provider.create(200, "web", api.NewSession{Agent: api.AgentClaude, Cwd: atHost(provider.work), Nick: "Hina"})
	room := viewer.create(200, "web", api.NewSession{Cwd: atHost(viewer.work)})
	setup := api.ChannelSetup{Agents: []api.NewMember{{Node: node, Agent: api.AgentClaude, Nick: "Hina"}}}
	viewer.wantSat(200, "web", "message.create", map[string]any{
		"channel_id": room, "content": "hello", "_data": map[string]any{"members": setup},
	}, nil)
	said := viewer.said("web", room)
	if len(said) != 2 || !strings.Contains(said[1], "Hina") || !strings.Contains(said[1], "名字已被占用") || len(viewer.s.ch.Agents(room)) != 0 {
		t.Fatalf("rejected invitation: %q", said)
	}
}

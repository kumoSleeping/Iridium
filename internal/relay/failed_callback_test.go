package relay

import (
	"strings"
	"testing"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/channel"
	"github.com/kumoSleeping/iridium/internal/gate"
	"github.com/kumoSleeping/iridium/internal/ident"
	"github.com/kumoSleeping/iridium/internal/route"
	"github.com/kumoSleeping/iridium/internal/satori"
	"github.com/kumoSleeping/iridium/internal/session"
	"github.com/kumoSleeping/iridium/internal/store"
)

func (g *rig) sayAgent(ch, sess, text string) channel.Message {
	g.t.Helper()
	m, _, err := g.log.Say(channel.Message{
		ChannelMessage: store.ChannelMessage{
			Channel: ch,
			Author:  ident.AgentOf(testNode, sess),
			Kind:    channel.KindSaid,
			Text:    text,
		},
		D: channel.Data{Session: sess, Final: true},
	})
	if err != nil {
		g.t.Fatal(err)
	}
	return m
}

func (g *rig) silentEvents(ch string) []channel.Event {
	var out []channel.Event
	for _, ev := range g.ev.since(0) {
		if ev.what == "note" && ev.m.Channel == ch && ev.m.D.Event != nil && ev.m.D.Event.Type == "silent" {
			out = append(out, *ev.m.D.Event)
		}
	}
	return out
}

func TestFailedTurnCallsBackSpokenCaller(t *testing.T) {
	g := newRig(t)
	g.channel("c1", 0, "chisa", "neon")
	g.withFacts("chisa", "neon")
	callMsg := g.sayAgent("c1", "chisa", "@neon draw layer 4")

	in := session.NewInputID()
	g.h.origins = map[string]gate.Identity{in: web("kumo")}
	if _, err := g.rt.Add(route.Call{Session: "neon", Input: in, Channel: "c1", Seq: callMsg.Seq}); err != nil {
		t.Fatal(err)
	}
	g.r.Notice(session.Notice{Session: "neon", Kind: session.NoticeTaken, Turn: "t1", Text: in})
	g.notice("neon", "t1", session.Notice{Kind: session.NoticeTurnStart, Input: in})
	g.notice("neon", "t1", session.Notice{Kind: session.NoticeMessage, Text: "Working on near.jpg"})
	g.notice("neon", "t1", session.Notice{Kind: session.NoticeTurnEnd, Failed: "agent executor error: generating and executing: generation error"})

	evs := g.silentEvents("c1")
	if len(evs) != 1 || evs[0].Seq != callMsg.Seq || !strings.Contains(evs[0].Reason, "agent executor error:") {
		t.Fatalf("silent events = %+v", evs)
	}
	got := g.ss.given("chisa")
	if len(got) != 1 {
		t.Fatalf("chisa woken %d times, want 1: %+v", len(got), got)
	}
	cb := got[0]
	if !strings.Contains(cb.text, "neon") || !strings.Contains(cb.text, "room c1") || !strings.Contains(cb.text, "#1") ||
		!strings.Contains(cb.text, "agent executor error:") || !strings.Contains(cb.text, "(after posting earlier in this turn)") {
		t.Fatalf("unexpected callback text:\n%s", cb.text)
	}
	if cb.call.Channel != "c1" || cb.call.Seq != callMsg.Seq || cb.call.Who != "n1/kumo" {
		t.Fatalf("unexpected callback call: %+v", cb.call)
	}
	open := g.rt.Open("chisa")
	if len(open) != 1 || !open[0].React || open[0].Channel != "c1" || open[0].Seq != callMsg.Seq {
		t.Fatalf("unexpected caller route call: %+v", open)
	}

	// If the caller's callback turn also fails, it must not recursively call back anyone.
	g.r.Notice(session.Notice{Session: "chisa", Kind: session.NoticeTaken, Turn: "tc1", Text: cb.input})
	g.notice("chisa", "tc1", session.Notice{Kind: session.NoticeTurnStart, Input: cb.input})
	g.notice("chisa", "tc1", session.Notice{Kind: session.NoticeTurnEnd, Failed: "429 too many requests"})
	if n := len(g.ss.given("neon")); n != 0 {
		t.Fatalf("recursive callback woke neon %d times", n)
	}
	if n := len(g.ss.given("chisa")); n != 1 {
		t.Fatalf("chisa woken recursively: %d times", n)
	}
}

func TestFailedTurnSilentCallerFallsBackToSpawned(t *testing.T) {
	g := newRig(t)
	g.channel("c1", 1, "chisa", "neon")
	g.withFacts("chisa", "neon")
	g.h.spawned = map[string]*api.Spawned{"neon": {By: "chisa", Channel: "c1"}}

	g.called("neon", "t1", "c1", 1)
	g.notice("neon", "t1", session.Notice{Kind: session.NoticeTurnStart})
	g.notice("neon", "t1", session.Notice{Kind: session.NoticeTurnEnd, Failed: "401 unauthorized"})

	got := g.ss.given("chisa")
	if len(got) != 1 {
		t.Fatalf("chisa woken %d times, want 1", len(got))
	}
	if !strings.Contains(got[0].text, "认证失败") || strings.Contains(got[0].text, "after posting earlier") {
		t.Fatalf("unexpected callback text:\n%s", got[0].text)
	}
}

func TestFailedTurnGuards(t *testing.T) {
	t.Run("stopped does not call back", func(t *testing.T) {
		g := newRig(t)
		g.channel("c1", 0, "chisa", "neon")
		g.withFacts("chisa", "neon")
		m := g.sayAgent("c1", "chisa", "@neon go")
		g.called("neon", "t1", "c1", m.Seq)
		g.notice("neon", "t1", session.Notice{Kind: session.NoticeTurnStart})
		g.notice("neon", "t1", session.Notice{Kind: session.NoticeMessage, Text: "working"})
		g.r.MarkStopped("neon", satori.User{ID: "n1/kumo", Name: "kumo"})
		g.notice("neon", "t1", session.Notice{Kind: session.NoticeTurnEnd, Failed: "agent executor error: aborted"})
		if got := g.ss.given("chisa"); len(got) != 0 {
			t.Fatalf("stopped turn woke chisa: %+v", got)
		}
	})

	t.Run("human caller gets error event without agent wake", func(t *testing.T) {
		g := newRig(t)
		g.channel("c1", 1, "chisa", "neon")
		g.withFacts("chisa", "neon")
		g.called("neon", "t1", "c1", 1)
		g.notice("neon", "t1", session.Notice{Kind: session.NoticeTurnStart})
		g.notice("neon", "t1", session.Notice{Kind: session.NoticeMessage, Text: "partial"})
		g.notice("neon", "t1", session.Notice{Kind: session.NoticeTurnEnd, Failed: "agent executor error: failed"})
		if evs := g.silentEvents("c1"); len(evs) != 1 || !strings.Contains(evs[0].Reason, "agent executor error:") {
			t.Fatalf("silent events = %+v", evs)
		}
		if got := g.ss.given("chisa"); len(got) != 0 {
			t.Fatalf("chisa should not be woken for human call: %+v", got)
		}
	})

	t.Run("same author does not call itself back", func(t *testing.T) {
		g := newRig(t)
		g.channel("c1", 0, "neon")
		g.withFacts("neon")
		m := g.sayAgent("c1", "neon", "self")
		g.called("neon", "t1", "c1", m.Seq)
		g.notice("neon", "t1", session.Notice{Kind: session.NoticeTurnStart})
		g.notice("neon", "t1", session.Notice{Kind: session.NoticeMessage, Text: "working"})
		g.notice("neon", "t1", session.Notice{Kind: session.NoticeTurnEnd, Failed: "agent executor error: failed"})
		if evs := g.silentEvents("c1"); len(evs) != 1 {
			t.Fatalf("expected 1 error event, got %+v", evs)
		}
		if got := g.ss.given("neon"); len(got) != 0 {
			t.Fatalf("neon called itself back: %+v", got)
		}
	})

	t.Run("caller who left channel still notified without route call", func(t *testing.T) {
		g := newRig(t)
		g.channel("c1", 0, "chisa", "neon")
		g.withFacts("chisa", "neon")
		m := g.sayAgent("c1", "chisa", "@neon go")
		if err := g.log.Leave("c1", ident.AgentOf(testNode, "chisa")); err != nil {
			t.Fatal(err)
		}
		g.called("neon", "t1", "c1", m.Seq)
		g.notice("neon", "t1", session.Notice{Kind: session.NoticeTurnStart})
		g.notice("neon", "t1", session.Notice{Kind: session.NoticeMessage, Text: "working"})
		g.notice("neon", "t1", session.Notice{Kind: session.NoticeTurnEnd, Failed: "agent executor error: failed"})
		if got := g.ss.given("chisa"); len(got) != 1 {
			t.Fatalf("chisa woken %d times, want 1", len(got))
		}
		if open := g.rt.Open("chisa"); len(open) != 0 {
			t.Fatalf("caller outside channel should have no open route call: %+v", open)
		}
	})

	t.Run("multiple calls from same caller notified once", func(t *testing.T) {
		g := newRig(t)
		g.channel("c1", 0, "chisa", "neon")
		g.withFacts("chisa", "neon")
		m1 := g.sayAgent("c1", "chisa", "@neon task 1")
		m2 := g.sayAgent("c1", "chisa", "@neon task 2")
		g.called("neon", "t1", "c1", m1.Seq)
		g.called("neon", "t1", "c1", m2.Seq)
		g.notice("neon", "t1", session.Notice{Kind: session.NoticeTurnStart})
		g.notice("neon", "t1", session.Notice{Kind: session.NoticeMessage, Text: "working"})
		g.notice("neon", "t1", session.Notice{Kind: session.NoticeTurnEnd, Failed: "agent executor error: failed"})
		if got := g.ss.given("chisa"); len(got) != 1 {
			t.Fatalf("chisa woken %d times, want 1", len(got))
		}
	})
}

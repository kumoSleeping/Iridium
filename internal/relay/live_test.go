package relay

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/channel"
	"github.com/kumoSleeping/iridium/internal/session"
	"github.com/kumoSleeping/iridium/internal/store"
)

// whats are the kinds of what was told, "<what>[:kind]#<seq>" each.
func whats(l []told) string {
	var out []string
	for _, t := range l {
		w := t.what
		if t.kind != "" {
			w += ":" + t.kind
		}
		out = append(out, w+"#"+strconv.FormatInt(t.m.Seq, 10))
	}
	return strings.Join(out, " ")
}

func askOf(request, kind string) *api.Ask {
	return &api.Ask{RequestID: request, Kind: kind, Tool: "Bash"}
}

// What an agent writes in a turn a channel called it for is one message of that channel from its
// start: made as its turn begins (no words, at work), its words as it writes them, its calls that
// message's work; said whole on its way (progress), and the work done as the turn ends. Its
// number never changes; a nested call is no step.
func TestLiveMessage(t *testing.T) {
	g := newRig(t)
	g.channel("c1", 2, "s1")
	g.called("s1", "t1", "c1", 2)
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeTurnStart, From: "app1"})
	at := g.ev.since(0)
	if len(at) != 1 || at[0].what != "message-created" || at[0].m.Seq != 3 || at[0].m.D.Work == nil || !at[0].m.D.Work.Running || at[0].m.Author != "agent:s1" {
		t.Fatalf("its turn begun: %s %+v", whats(at), at)
	}
	n := g.ev.count()
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeWriting, Text: "I will "})
	if l := g.ev.since(n); len(l) != 1 || l[0].what != "message-updated" || l[0].m.Seq != 3 || l[0].m.Text != "I will " {
		t.Fatalf("its words: %s", whats(l))
	}
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeMessage, Text: "I will look."})
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeTool, Tool: "Bash"})
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeTool, Tool: "Read"})
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeTool, Tool: "nested", ToolParent: "call-read"})
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeTurnEnd})
	whole := 0
	for _, x := range g.ev.since(0) {
		if x.m.Seq != 3 {
			t.Fatalf("a second message: %s", whats(g.ev.since(0)))
		}
		if x.what == "whole" {
			whole++
			if x.kind != "progress" || x.m.Text != "I will look." {
				t.Errorf("said whole: %+v", x)
			}
		}
	}
	if whole != 1 {
		t.Errorf("said whole %d times: %s", whole, whats(g.ev.since(0)))
	}
	m, _ := g.log.Get("c1", 3)
	if m.Text != "I will look." || m.D.Work == nil || m.D.Work.Running || m.D.Work.Steps != 2 || m.D.Work.Tool != "Read" {
		t.Fatalf("the message: %q %+v", m.Text, m.D.Work)
	}
}

func TestTurnTimingFollowsTheSessionAcrossChannels(t *testing.T) {
	g := newRig(t)
	g.channel("c1", 2, "s1")
	g.channel("c2", 2, "s1")
	start := time.Now().Add(-time.Hour).UnixMilli()
	g.called("s1", "first", "c1", 2)
	g.notice("s1", "first", session.Notice{Kind: session.NoticeTurnStart, At: start})
	g.notice("s1", "first", session.Notice{Kind: session.NoticeMessage, Text: "First progress."})
	g.notice("s1", "first", session.Notice{Kind: session.NoticeUserRecorded, Before: 10, After: 20})
	g.notice("s1", "first", session.Notice{Kind: session.NoticeMessage, Text: "Second progress."})
	g.notice("s1", "first", session.Notice{Kind: session.NoticeTurnEnd, At: start + 4000})
	g.notice("s1", "", session.Notice{Kind: session.NoticeProcessStopped, At: start + 5000})
	m, _ := g.log.Get("c1", 3)
	if m.D.Timing == nil || *m.D.Timing != (channel.TurnTiming{Ms: 4000, Total: 4000}) {
		t.Fatalf("completed clock: %+v", m.D.Timing)
	}
	for _, seq := range []int64{4, 5} {
		if m, ok := g.log.Get("c1", seq); ok && m.D.Timing != nil {
			t.Fatalf("clock repeated on message %d: %+v", seq, m.D.Timing)
		}
	}

	g.called("s1", "second", "c2", 2)
	second := start + 600_000
	g.notice("s1", "second", session.Notice{Kind: session.NoticeTurnStart, At: second})
	g.notice("s1", "second", session.Notice{Kind: session.NoticeTool, Tool: "Read"})
	m, _ = g.log.Get("c2", 3)
	if m.D.Timing == nil || *m.D.Timing != (channel.TurnTiming{Since: second, Total: 4000}) {
		t.Fatalf("live clock in next channel: %+v", m.D.Timing)
	}
	g.notice("s1", "second", session.Notice{Kind: session.NoticeEnded, At: second + 2500})
	m, _ = g.log.Get("c2", 3)
	if m.D.Timing == nil || *m.D.Timing != (channel.TurnTiming{Ms: 2500, Total: 6500}) {
		t.Fatalf("stopped clock: %+v", m.D.Timing)
	}
}

func TestTurnTimingFreezesAfterRestart(t *testing.T) {
	g := newRig(t)
	g.channel("c1", 2, "s1")
	start := time.Now().Add(-time.Minute).UnixMilli()
	g.called("s1", "first", "c1", 2)
	g.notice("s1", "first", session.Notice{Kind: session.NoticeTurnStart, At: start})
	g.notice("s1", "first", session.Notice{Kind: session.NoticeMessage, Text: "Working."})
	g.r.Close()
	r := New(Deps{Log: g.log, Sessions: g.ss, Route: g.rt, Store: g.st, Events: g.ev, Host: g.h})
	defer r.Close()
	ids, err := g.log.OpenTurnClocks()
	if err != nil || len(ids) != 1 || ids[0] != "s1" {
		t.Fatalf("open clocks: %v (%v)", ids, err)
	}
	r.Notice(session.Notice{Session: ids[0], Kind: session.NoticeProcessStopped, At: start + 9000})
	r.Settled(3 * time.Second)
	m, _ := g.log.Get("c1", 3)
	if m.D.Timing == nil || *m.D.Timing != (channel.TurnTiming{Ms: 9000, Total: 9000}) {
		t.Fatalf("recovered clock: %+v", m.D.Timing)
	}
}

// An agent that calls a tool before it says anything: a message of no words carries the work;
// what it says then is the next message.
func TestLiveWorkFirst(t *testing.T) {
	g := newRig(t)
	g.channel("c1", 2, "s1")
	g.called("s1", "t1", "c1", 2)
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeTurnStart})
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeTool, Tool: "Bash"})
	if l := g.ev.since(0); len(l) != 2 || l[1].what != "message-updated" || l[1].m.Seq != 3 || l[1].m.D.Work.Steps != 1 || l[1].m.D.Work.Tool != "Bash" {
		t.Fatalf("work first: %s", whats(l))
	}
	n := g.ev.count()
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeWriting, Text: "Done."})
	l := g.ev.since(n)
	if len(l) != 2 || l[0].what != "message-updated" || l[0].m.Seq != 3 || l[0].m.D.Work.Running {
		t.Fatalf("work done: %s", whats(l))
	}
	if l[1].what != "message-created" || l[1].m.Seq != 4 || l[1].m.Text != "Done." {
		t.Fatalf("words: %s %q", whats(l), l[1].m.Text)
	}
}

// A turn that says and does nothing: the message made as it began is taken away again, and its
// call gets a line that it said nothing.
func TestLiveNothing(t *testing.T) {
	g := newRig(t)
	g.channel("c1", 2, "s1")
	g.called("s1", "t1", "c1", 2)
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeTurnStart})
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeTurnEnd})
	l := g.ev.since(0)
	if len(l) < 2 || l[0].what != "message-created" || l[1].what != "gone" || l[1].m.Seq != l[0].m.Seq {
		t.Fatalf("%s", whats(l))
	}
	g.wait("its silence told", func() bool {
		ms, _ := g.log.List("c1", 0, -1, 10)
		return len(ms) == 3 && ms[2].Kind == channel.KindNote && strings.Contains(ms[2].Text, "@s1 无回复（#2）")
	})
}

// A tool call heard with no turn's start (a restart mid-turn): its work begins where the record
// is, not at line 0.
func TestLiveStepWithoutTurnStartSetsFrom(t *testing.T) {
	g := newRig(t)
	g.session("s1", 5)
	g.channel("c1", 2, "s1")
	g.called("s1", "t1", "c1", 2)
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeTool, Tool: "Bash"})
	l := g.ev.since(0)
	if len(l) != 1 || l[0].what != "message-created" || l[0].m.D.Work.From != 50 {
		t.Fatalf("its work from: %s %+v", whats(l), l)
	}
}

// A message steered in and taken (NoticeUserRecorded) settles the work before it at its line and
// opens a new message below it; a tool call before it is taken stays on the old one.
func TestLiveUserRecordedSplitsCarrier(t *testing.T) {
	g := newRig(t)
	g.session("s1", 10)
	g.channel("c1", 2, "s1")
	g.called("s1", "t1", "c1", 2)
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeTurnStart, From: "app1"})
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeWriting, Text: "Working on it."})
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeMessage, Text: "Working on it."})
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeTool, Tool: "Read"})
	if _, _, err := g.log.Say(channel.Message{ChannelMessage: store.ChannelMessage{Channel: "c1", Author: "u1", Kind: channel.KindUser, Text: "status?"}}); err != nil {
		t.Fatal(err)
	}
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeTool, Tool: "Bash"})
	if m, _ := g.log.Get("c1", 3); m.D.Work == nil || m.D.Work.Steps != 2 {
		t.Fatalf("a step before the steer was taken split off: %+v", m.D.Work)
	}
	n := g.ev.count()
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeUserRecorded, Before: 250, After: 310})
	l := g.ev.since(n)
	if len(l) != 2 || l[0].m.Seq != 3 || l[0].m.D.Work.Running || l[0].m.D.Work.To != 250 {
		t.Fatalf("the old one settled: %s %+v", whats(l), l)
	}
	if l[1].what != "message-created" || l[1].m.Seq <= 4 || !l[1].m.D.Work.Running || l[1].m.D.Work.From != 310 {
		t.Fatalf("the new one: %s %+v", whats(l), l[1].m.D.Work)
	}
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeTool, Tool: "Edit"})
	if m, _ := g.log.Get("c1", l[1].m.Seq); m.D.Work.Steps != 1 || m.D.Work.From != 310 {
		t.Fatalf("the step after: %+v", m.D.Work)
	}
}

// A turn no call woke (words typed in the agent's own terminal): written in no channel, nothing
// told; its record alone has it.
func TestLiveNoCall(t *testing.T) {
	g := newRig(t)
	g.session("s1", 2)
	g.channel("c1", 2, "s2")
	for _, n := range []session.Notice{
		{Kind: session.NoticeTurnStart},
		{Kind: session.NoticeWriting, Text: "on my own"},
		{Kind: session.NoticeMessage, Text: "on my own"},
		{Kind: session.NoticeTool, Tool: "Bash"},
		{Kind: session.NoticeTurnEnd, Text: "done"},
	} {
		g.notice("s1", "t1", n)
	}
	if l := g.ev.since(0); len(l) != 0 {
		t.Errorf("told of a turn no call woke: %s", whats(l))
	}
	if n := g.log.End("c1"); n != 2 {
		t.Errorf("written in a channel: %d", n)
	}
}

// An ask is told in each channel its agent is in, an error too; a manual one calls the person
// who last spoke there, the host where none did.
func TestAsksAndErrors(t *testing.T) {
	g := newRig(t)
	g.channel("c1", 1, "s1")
	g.channel("c2", 0, "s1")
	g.notice("s1", "", session.Notice{Kind: session.NoticeAsk, Ask: askOf("r1", session.AskManual)})
	var chs []string
	for _, x := range g.ev.since(0) {
		if x.what == "asked" {
			chs = append(chs, x.m.Channel)
		}
	}
	if strings.Join(chs, ",") != "c1,c2" {
		t.Fatalf("asked in: %v", chs)
	}
	g.h.mu.Lock()
	names := strings.Join(g.h.names, "|")
	g.h.mu.Unlock()
	if !strings.Contains(names, `c1 2 <at id="u1"/>`) || !strings.Contains(names, `c2 1 <at id="local"/>`) {
		t.Errorf("who a manual ask calls: %s", names)
	}
	n := g.ev.count()
	g.notice("s1", "", session.Notice{Kind: session.NoticeError, Text: "boom"})
	if l := g.ev.since(n); len(l) != 2 || l[0].kind != "boom" {
		t.Errorf("the error: %s", whats(l))
	}
}

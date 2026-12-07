package relay

import (
	"strconv"
	"strings"
	"testing"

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
		return len(ms) == 3 && ms[2].Kind == channel.KindEvent && strings.Contains(ms[2].Text, "@s1 无回复（#2）")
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
// who last spoke there; none where no one did.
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
	if !strings.Contains(names, `c1 2 <at id="u1"/>`) || strings.Contains(names, "c2 ") {
		t.Errorf("who a manual ask calls: %s", names)
	}
	n := g.ev.count()
	g.notice("s1", "", session.Notice{Kind: session.NoticeError, Text: "boom"})
	if l := g.ev.since(n); len(l) != 2 || l[0].kind != "boom" {
		t.Errorf("the error: %s", whats(l))
	}
}

// A turn cut short in a tool call its agent has not yet written to its record: its work is done
// with no end, so the page reads its calls from where it began; one written by then ends there.
func TestLiveCutInUnwrittenToolLeavesEndOpen(t *testing.T) {
	for _, written := range []bool{false, true} {
		g := newRig(t)
		g.session("s1", 5)
		g.channel("c1", 2, "s1")
		g.called("s1", "t1", "c1", 2)
		g.notice("s1", "t1", session.Notice{Kind: session.NoticeTurnStart})
		g.notice("s1", "t1", session.Notice{Kind: session.NoticeTool, Tool: "Bash"})
		if written {
			g.ss.mu.Lock()
			g.ss.blocks["s1"] = append(g.ss.blocks["s1"], api.Block{At: "50.0", Kind: api.BlockKindTool, Name: "Bash"})
			g.ss.states["s1"].End = 60
			g.ss.mu.Unlock()
		}
		g.notice("s1", "t1", session.Notice{Kind: session.NoticeTurnEnd})
		ms, _ := g.log.List("c1", 0, -1, 10)
		var w *channel.Work
		for _, m := range ms {
			if m.D.Work != nil {
				w = m.D.Work
			}
		}
		want := int64(0)
		if written {
			want = 60
		}
		if w == nil || w.Running || w.From != 50 || w.To != want {
			t.Fatalf("written %v: %+v", written, w)
		}
	}
}

// A turn cut short while a call was still being written: Claude never writes that message to its
// record, words or call. Its work's end, left open, is its next input's start, and the calls are
// what the record has by then: none, and the message is its words alone (kumo, 2026-12-06: 已派出
// 1 个子代理, opened to nothing); one written after the turn is its step.
func TestLiveOpenWorkEndsAtNextInput(t *testing.T) {
	for _, written := range []bool{false, true} {
		g := newRig(t)
		g.session("s1", 5)
		g.channel("c1", 2, "s1")
		g.called("s1", "t1", "c1", 2)
		g.notice("s1", "t1", session.Notice{Kind: session.NoticeTurnStart})
		g.notice("s1", "t1", session.Notice{Kind: session.NoticeMessage, Text: "Reviewing each."})
		g.notice("s1", "t1", session.Notice{Kind: session.NoticeTool, Tool: "Agent"})
		g.notice("s1", "t1", session.Notice{Kind: session.NoticeEnded})
		g.ss.mu.Lock()
		if written {
			g.ss.blocks["s1"] = append(g.ss.blocks["s1"], api.Block{At: "50.0", Kind: api.BlockKindTool, Name: "Agent"})
		}
		g.ss.blocks["s1"] = append(g.ss.blocks["s1"], api.Block{At: "70.0", Kind: api.BlockKindUser, Text: "next"})
		g.ss.states["s1"].End = 80
		g.ss.mu.Unlock()
		g.notice("s1", "t2", session.Notice{Kind: session.NoticeUserRecorded, Before: 70, After: 80})
		ms, _ := g.log.List("c1", 0, -1, 10)
		var said *channel.Message
		for i := range ms {
			if ms[i].Text == "Reviewing each." {
				said = &ms[i]
			}
		}
		if said == nil {
			t.Fatalf("written %v: no message", written)
		}
		w := said.D.Work
		if w == nil || w.Running || w.From != 50 || w.To != 70 {
			t.Fatalf("written %v: %+v", written, w)
		}
		if written && (w.Steps != 1 || w.Agents != 1 || w.Tool != "Agent") || !written && (w.Steps != 0 || w.Agents != 0 || w.Tool != "") {
			t.Fatalf("written %v: steps %+v", written, w)
		}
	}
}

// While its agent thinks, the message that carries its work says so and since when, with the
// start of the last of what it thinks, at most once a second; before its first step and between
// its steps; a step, its words or the turn's end ends it.
func TestLiveThinking(t *testing.T) {
	g := newRig(t)
	g.channel("c1", 2, "s1")
	g.called("s1", "t1", "c1", 2)
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeTurnStart, From: "app1"})
	work := func() *channel.Work {
		m, _ := g.log.Get("c1", 3)
		return m.D.Work
	}
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeThinking, Text: "Planning it.\n\n**Reading** the "})
	if w := work(); w == nil || w.Thinking == 0 || w.Thought != "Reading the" || !w.Running {
		t.Fatalf("thinking: %+v", w)
	}
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeThinking, Text: "files."})
	if w := work(); w.Thought != "Reading the" {
		t.Fatalf("told again within a second: %+v", w)
	}
	g.wait("told a second after", func() bool { return work().Thought == "Reading the files." })
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeTool, Tool: "Bash"})
	if w := work(); w.Steps != 1 || w.Thinking != 0 || w.Thought != "" {
		t.Fatalf("a step ends it: %+v", w)
	}
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeThinking, Text: "Then the config."})
	if w := work(); w.Steps != 1 || w.Thinking == 0 || w.Thought != "Then the config." {
		t.Fatalf("thinking after a step: %+v", w)
	}
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeWriting, Text: "Done."})
	if w := work(); w.Thinking != 0 || w.Thought != "" {
		t.Fatalf("still thinking as it writes: %+v", w)
	}
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeThinking})
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeTurnEnd, Text: "Done."})
	if w := work(); w.Running || w.Thinking != 0 {
		t.Fatalf("its turn's end: %+v", w)
	}
}

func TestThoughtLine(t *testing.T) {
	long := strings.Repeat("字", thoughtMax+10)
	for in, want := range map[string]string{
		"":                                 "",
		"One.\n\n**Two** and\nthree\n\n  ": "Two and three",
		"Only one, still being written":    "Only one, still being written",
		"a\n\n" + long:                     strings.Repeat("字", thoughtMax-1) + "…",
	} {
		if got := thoughtLine(in); got != want {
			t.Errorf("thoughtLine(%q) = %q, want %q", in, got, want)
		}
	}
}

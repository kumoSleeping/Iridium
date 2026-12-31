package relay

import (
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/channel"
	"github.com/kumoSleeping/iridium/internal/ident"
	"github.com/kumoSleeping/iridium/internal/route"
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
	if len(at) != 1 || at[0].what != "message-created" || at[0].m.Seq != 3 || at[0].m.D.Work == nil || !at[0].m.D.Work.Running || at[0].m.Author != "n1/agent:s1" {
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
	if m.Text != "I will look." || m.D.Work == nil || m.D.Work.Running || m.D.Work.Steps != 2 || m.D.Work.Tool != "Read" || m.D.Work.Tools != "Bash Read" {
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
	// The new words first: a page takes the old line away as they come, never before.
	if len(l) != 2 || l[0].what != "message-created" || l[0].m.Seq != 4 || l[0].m.Text != "Done." {
		t.Fatalf("words: %s %q", whats(l), l[0].m.Text)
	}
	if l[1].what != "message-updated" || l[1].m.Seq != 3 || l[1].m.D.Work.Running {
		t.Fatalf("work done: %s", whats(l))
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
		if len(ms) != 3 || ms[2].D.Event == nil {
			return false
		}
		ev := ms[2].D.Event
		return ev.Type == "silent" && ev.Nick == "s1" && ev.Seq == 2 && ev.Reason == ""
	})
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
	if _, _, err := g.log.Say(channel.Message{ChannelMessage: store.ChannelMessage{Channel: "c1", Author: "n1/u1", Name: "u1", Kind: channel.KindUser, Text: "status?"}}); err != nil {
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

// The input that began the turn, its record read only after the agent's first words and call
// (a session's later turns, its record tailed late): no steer; its work stays on one message
// (kumo, 2026-12-08: "1 步" / "1 步" where one line said "2 步").
func TestLiveOwnInputRecordedLate(t *testing.T) {
	g := newRig(t)
	g.session("s1", 10)
	g.channel("c1", 2, "s1")
	g.called("s1", "t1", "c1", 2)
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeTurnStart, Input: "in-1"})
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeWriting, Text: "Looking first."})
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeMessage, Text: "Looking first."})
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeTool, Tool: "Bash"})
	n := g.ev.count()
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeUserRecorded, Text: "in-1", Before: 100, After: 160})
	if l := g.ev.since(n); len(l) != 0 {
		t.Fatalf("its own input split its work: %s", whats(l))
	}
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeTool, Tool: "Read"})
	if m, _ := g.log.Get("c1", 3); m.D.Work == nil || m.D.Work.Steps != 2 || !m.D.Work.Running {
		t.Fatalf("one work of two steps: %+v", m.D.Work)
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

// An ask is told in each channel its agent is in, an error too.
func TestAsksAndErrors(t *testing.T) {
	g := newRig(t)
	g.channel("c1", 1, "s1")
	g.channel("c2", 0, "s1")
	g.notice("s1", "", session.Notice{Kind: session.NoticeAsk, Ask: askOf("r1", "permission")})
	var chs []string
	for _, x := range g.ev.since(0) {
		if x.what == "asked" {
			chs = append(chs, x.m.Channel)
		}
	}
	if strings.Join(chs, ",") != "c1,c2" {
		t.Fatalf("asked in: %v", chs)
	}
	n := g.ev.count()
	g.notice("s1", "", session.Notice{Kind: session.NoticeError, Text: "boom"})
	if l := g.ev.since(n); len(l) != 2 || l[0].kind != "boom" {
		t.Errorf("the error: %s", whats(l))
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
	synctest.Test(t, func(t *testing.T) {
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
	})
}

// Words said and the turn not over, nothing told since (its agent writes a long call): a moment
// after, the message says it is at work; the call is its first step. A turn over in that moment
// leaves its reply without work.
func TestLiveGoesOnAfterWords(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := newRig(t)
		g.channel("c1", 2, "s1")
		g.called("s1", "t1", "c1", 2)
		g.notice("s1", "t1", session.Notice{Kind: session.NoticeTurnStart, From: "app1"})
		work := func(seq int64) *channel.Work {
			m, _ := g.log.Get("c1", seq)
			return m.D.Work
		}
		g.notice("s1", "t1", session.Notice{Kind: session.NoticeMessage, Text: "I will draw six."})
		if w := work(3); w != nil {
			t.Fatalf("at work as it said it: %+v", w)
		}
		g.wait("at work a moment after", func() bool { w := work(3); return w != nil && w.Running && w.Thinking != 0 && w.Steps == 0 })
		g.notice("s1", "t1", session.Notice{Kind: session.NoticeTool, Tool: "Bash"})
		if w := work(3); !w.Running || w.Steps != 1 || w.Tool != "Bash" || w.Thinking != 0 {
			t.Fatalf("its call: %+v", w)
		}
		g.notice("s1", "t1", session.Notice{Kind: session.NoticeMessage, Text: "Done."})
		g.notice("s1", "t1", session.Notice{Kind: session.NoticeTurnEnd, Text: "Done."})
		time.Sleep(time.Minute)
		synctest.Wait()
		if w := work(4); w != nil {
			t.Fatalf("its reply, the turn over: %+v", w)
		}
	})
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

// writingIn are the messages of channel ch still being written.
func writingIn(g *rig, ch string) []string {
	ms, _ := g.log.List(ch, 0, -1, 50)
	var out []string
	for _, m := range ms {
		if m.D.Writing {
			out = append(out, strconv.FormatInt(m.Seq, 10)+":"+m.Text)
		}
	}
	return out
}

// Words streamed whose whole message was never told (its line lost, 2026-12-09: #71 "那"
// _data.writing over a long Bash call): its call says they are as written; nothing is left
// being written under the work, nor once the turn ends.
func TestLiveWordsUntoldThenTool(t *testing.T) {
	g := newRig(t)
	g.session("s1", 10)
	g.channel("c1", 2, "s1")
	g.called("s1", "t1", "c1", 2)
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeTurnStart, From: "app1"})
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeWriting, Text: "那"})
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeWriting, Text: "边已经跑了一个多小时。"})
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeTool, Tool: "Bash"})
	m, _ := g.log.Get("c1", 3)
	if m.D.Writing || m.Text != "那边已经跑了一个多小时。" || m.D.Work == nil || m.D.Work.Steps != 1 || !m.D.Work.Running {
		t.Fatalf("under its work: %q writing=%v %+v", m.Text, m.D.Writing, m.D.Work)
	}
	if w := writingIn(g, "c1"); len(w) != 0 {
		t.Fatalf("being written: %q", w)
	}
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeTurnEnd})
	if w := writingIn(g, "c1"); len(w) != 0 {
		t.Fatalf("being written past its turn: %q", w)
	}
}

// Words that came to nothing (their message begun again, with none): the message made of them
// goes; the call after it is a message of no words.
func TestLiveUnwritten(t *testing.T) {
	g := newRig(t)
	g.session("s1", 10)
	g.channel("c1", 2, "s1")
	g.called("s1", "t1", "c1", 2)
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeTurnStart, From: "app1"})
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeMessage, Text: "Waiting for it."})
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeTool, Tool: "Bash"})
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeWriting, Text: "那"})
	n := g.ev.count()
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeUnwritten})
	if l := g.ev.since(n); len(l) != 1 || l[0].what != "gone" || l[0].m.Text != "那" {
		t.Fatalf("its draft: %s", whats(l))
	}
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeTool, Tool: "Bash"})
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeTurnEnd, Text: "Waiting for it."})
	ms, _ := g.log.List("c1", 0, -1, 50)
	var said []string
	for _, m := range ms[2:] {
		said = append(said, m.Kind+":"+m.Text)
		if m.D.Writing {
			t.Errorf("being written: %d %q", m.Seq, m.Text)
		}
	}
	if strings.Join(said, "|") != channel.KindSaid+":Waiting for it.|"+channel.KindWork+":" {
		t.Errorf("its messages: %q", said)
	}
}

// A turn ending as it writes, its reply the words it said before (its agent's last told): those
// are not said again over what it was writing.
func TestLiveTurnEndNotSaidTwice(t *testing.T) {
	g := newRig(t)
	g.session("s1", 10)
	g.channel("c1", 2, "s1")
	g.called("s1", "t1", "c1", 2)
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeTurnStart, From: "app1"})
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeMessage, Text: "Waiting for it."})
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeTool, Tool: "Bash"})
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeWriting, Text: "那"})
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeTurnEnd, Text: "Waiting for it."})
	ms, _ := g.log.List("c1", 0, -1, 50)
	var said []string
	for _, m := range ms[2:] {
		said = append(said, m.Text)
		if m.D.Writing {
			t.Errorf("being written: %d %q", m.Seq, m.Text)
		}
	}
	if strings.Join(said, "|") != "Waiting for it.|那" {
		t.Errorf("its messages: %q", said)
	}
}

// A turn ended while nobody listened, a background task of it running still: its call, kept from
// before this process, is held for that task once its agent is seen at rest with it (SettleMissed),
// as the turn's end would have held it, and its last words of that turn are said there. The turn
// that reports the task, and the one after a task that one started, write there too.
func TestRestartBackgroundReports(t *testing.T) {
	g := newRig(t)
	g.channel("work", 1, "a")
	g.channel("other", 1, "a")
	if _, err := g.rt.Add(route.Call{Session: "a", Channel: "other", Seq: 1, Held: true, Tasks: []string{"old-task"}}); err != nil {
		t.Fatal(err)
	}
	for _, ch := range []string{"other", "work"} {
		if _, err := g.rt.Add(route.Call{Session: "a", Channel: ch, Seq: 1}); err != nil {
			t.Fatal(err)
		}
	}
	g.rt.Reopen()
	state := g.ss.states["a"]
	state.Status = api.StatusIdle
	state.Tasks, state.End = []api.Task{{ID: "build"}}, 10
	// The record has already grown past the state's End when it is read.
	g.ss.blocks["a"] = []api.Block{
		{At: "0.0", Kind: api.BlockKindAssistant, Text: "started the build"},
		{At: "10.0", Kind: api.BlockKindAssistant, Text: "later words"},
	}
	g.r.SettleMissed()
	g.wait("snapshot settled", func() bool { return !g.r.Answering("a") })
	open := g.rt.Open("a")
	if len(open) != 1 || !open[0].Held || !open[0].Spoke || open[0].Line != 10 || !slices.Equal(open[0].Tasks, []string{"build"}) {
		t.Fatalf("restored: %+v", open)
	}
	// Looked at again (another state of it): held still.
	g.ss.mu.Lock()
	state.Tasks = nil
	g.ss.mu.Unlock()
	g.r.SettleMissed()
	g.wait("looked at again", func() bool { return !g.r.Answering("a") })
	g.notice("a", "report", session.Notice{Kind: session.NoticeTurnStart})
	g.ss.mu.Lock()
	state.Tasks = []api.Task{{ID: "verify"}}
	g.ss.mu.Unlock()
	g.notice("a", "report", session.Notice{Kind: session.NoticeTurnEnd, Text: "built; checking", Background: true})
	g.wait("next task held", func() bool {
		cs := g.rt.Open("a")
		return len(cs) == 1 && cs[0].Held && slices.Equal(cs[0].Tasks, []string{"verify"})
	})
	g.ss.mu.Lock()
	state.Tasks = nil
	g.ss.mu.Unlock()
	g.notice("a", "result", session.Notice{Kind: session.NoticeTurnStart})
	g.notice("a", "result", session.Notice{Kind: session.NoticeTurnEnd, Text: "verified"})
	g.wait("call closed", func() bool { return len(g.rt.Open("a")) == 0 })
	for ch, want := range map[string][]string{"work": {"started the build", "built; checking", "verified"}, "other": nil} {
		var got []string
		rows, err := g.log.List(ch, 0, -1, 20)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range rows {
			if m.Kind == channel.KindSaid {
				got = append(got, m.Text)
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: got %q, want %q", ch, got, want)
		}
	}
}

// One another Iridium runs, not connected as SettleMissed looks: the state that one said last is
// no sign the turn ended. Its call waits for the first state that one says connected again.
func TestMissedWaitsForItsIridium(t *testing.T) {
	g := newRig(t)
	g.channel("work", 1, "a")
	if _, err := g.rt.Add(route.Call{Session: "a", Channel: "work", Seq: 1}); err != nil {
		t.Fatal(err)
	}
	g.rt.Reopen()
	g.ss.mu.Lock()
	state := g.ss.states["a"]
	state.Status, state.Offline, state.End = api.StatusIdle, true, 10
	g.ss.blocks["a"] = []api.Block{{At: "0.0", Kind: api.BlockKindAssistant, Text: "done"}}
	g.ss.mu.Unlock()
	g.r.SettleMissed()
	g.wait("looked at", func() bool { return !g.r.Answering("a") })
	if open := g.rt.Open("a"); len(open) != 1 {
		t.Fatalf("closed while its Iridium was away: %+v", open)
	}
	st := *state
	st.Offline = false
	g.r.ObserveState(st)
	g.wait("call closed", func() bool { return len(g.rt.Open("a")) == 0 })
	rows, err := g.log.List("work", 0, -1, 20)
	if err != nil {
		t.Fatal(err)
	}
	var said []string
	for _, m := range rows {
		if m.Kind == channel.KindSaid {
			said = append(said, m.Text)
		}
	}
	if !slices.Equal(said, []string{"done"}) {
		t.Errorf("said: %q", said)
	}
}

// A call from before this process is settled when its session's record is read to now
// (session.NoticeCaught), not before: what it wrote meanwhile may not be read yet.
func TestSettledWhenCaught(t *testing.T) {
	g := newRig(t)
	g.channel("work", 1, "a")
	if _, err := g.rt.Add(route.Call{Session: "a", Channel: "work", Seq: 1}); err != nil {
		t.Fatal(err)
	}
	g.rt.Reopen()
	state := g.ss.states["a"]
	state.Status = api.StatusIdle
	state.Tasks, state.End = []api.Task{{ID: "build"}}, 10
	g.ss.blocks["a"] = []api.Block{{At: "0.0", Kind: api.BlockKindAssistant, Text: "started the build"}}
	g.ss.reading = map[string]bool{"a": true}
	g.r.SettleMissed()
	g.wait("looked at", func() bool { return !g.r.Answering("a") })
	if open := g.rt.Open("a"); len(open) != 1 || open[0].Held {
		t.Fatalf("settled before its record was read: %+v", open)
	}
	g.ss.mu.Lock()
	g.ss.reading = nil
	g.ss.mu.Unlock()
	g.r.Notice(session.Notice{Session: "a", Kind: session.NoticeCaught})
	g.wait("held for its task", func() bool {
		open := g.rt.Open("a")
		return len(open) == 1 && open[0].Held && slices.Equal(open[0].Tasks, []string{"build"})
	})
	g.wait("its words said", func() bool { return !g.r.Answering("a") })
	rows, err := g.log.List("work", 0, -1, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) == 0 || rows[len(rows)-1].Text != "started the build" {
		t.Fatalf("work: %+v", rows)
	}
}

// Leaving a channel mid-turn stops further auto-delivery (streaming, final reply, work) into that
// channel even though the turn cached its channel at the start, while rest() still settles any
// work card already opened before leaving.
func TestLeaveMidTurnStopsAutoDelivery(t *testing.T) {
	g := newRig(t)
	g.channel("work", 1, "a")
	g.called("a", "t1", "work", 1)

	// Turn starts and runs a tool while still a member -> opens a running work card.
	g.notice("a", "t1", session.Notice{Kind: session.NoticeTurnStart})
	g.notice("a", "t1", session.Notice{Kind: session.NoticeTool, Tool: "Bash"})
	g.wait("work card opened", func() bool {
		rows, _ := g.log.List("work", 0, -1, 20)
		for _, m := range rows {
			if m.D.Work != nil && m.D.Work.Running {
				return true
			}
		}
		return false
	})

	// Agent leaves the channel mid-turn (e.g. via DELETE .../members/self).
	if err := g.log.Leave("work", ident.AgentOf(g.st.Node(), "a")); err != nil {
		t.Fatalf("leave: %v", err)
	}

	// Agent writes and finishes its turn after leaving.
	g.notice("a", "t1", session.Notice{Kind: session.NoticeWriting, Text: "已离开该频道"})
	g.notice("a", "t1", session.Notice{Kind: session.NoticeMessage, Text: "已离开该频道"})
	g.notice("a", "t1", session.Notice{Kind: session.NoticeTurnEnd})
	g.wait("turn ended", func() bool { return !g.r.Answering("a") })

	rows, err := g.log.List("work", 0, -1, 20)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range rows {
		if m.Kind == channel.KindSaid || strings.Contains(m.Text, "已离开该频道") {
			t.Errorf("post-leave message delivered into left channel: %+v", m)
		}
		if m.D.Work != nil && m.D.Work.Running {
			t.Errorf("pre-leave work card left running after turn ended: %+v", m)
		}
		if m.Kind == channel.KindEvent && m.D.Event != nil && m.D.Event.Type == "silent" {
			t.Errorf("unexpected silent event after leaving: %+v", m)
		}
	}
}

// A live turn can outlast a relay. The holder's record may have advanced
// further than the notifications received on either side of the restart.
func TestResumedWorkStaysWithProgress(t *testing.T) {
	g := newRig(t)
	g.session("s1", 1)
	g.channel("c1", 1, "s1")
	g.called("s1", "before", "c1", 1)
	g.notice("s1", "before", session.Notice{Kind: session.NoticeTurnStart})
	g.notice("s1", "before", session.Notice{Kind: session.NoticeMessage, Text: "Looking."})
	g.notice("s1", "before", session.Notice{Kind: session.NoticeTool, Tool: "Read"})
	g.r.Close()
	g.rt = route.New(g.st)
	g.r = New(Deps{Log: g.log, Sessions: g.ss, Route: g.rt, Store: g.st, Events: g.ev, Host: g.h, Logf: t.Logf})
	g.ss.mu.Lock()
	for i, name := range []string{"Read", "Agent", "Bash"} {
		g.ss.blocks["s1"] = append(g.ss.blocks["s1"], api.Block{At: strconv.Itoa(10*(i+1)) + ".0", Kind: api.BlockKindTool, Name: name})
	}
	g.ss.states["s1"].End = 40
	g.ss.mu.Unlock()
	g.notice("s1", "after", session.Notice{Kind: session.NoticeTool, Tool: "Bash"})
	g.notice("s1", "after", session.Notice{Kind: session.NoticeMessage, Text: "Finished."})
	g.notice("s1", "after", session.Notice{Kind: session.NoticeTurnEnd})
	ms, err := g.log.List("c1", 0, -1, 10)
	if err != nil || len(ms) != 3 || ms[1].Text != "Looking." || ms[2].Text != "Finished." {
		t.Fatalf("expected a single progress message followed by the reply: %v, events %s", err, whats(g.ev.since(0)))
	}
	if w := ms[1].D.Work; w == nil || w.Running || w.From != 10 || w.To != 40 || w.Steps != 3 || w.Tool != "Bash" || w.Agents != 1 {
		t.Fatalf("work after restart: %+v", w)
	}
}

func TestDelayedCompletionAfterTool(t *testing.T) {
	g := newRig(t)
	g.session("s1", 10)
	g.channel("c1", 2, "s1")
	g.called("s1", "t1", "c1", 2)
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeTurnStart})
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeWriting, Text: "Checking."})
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeTool, Tool: "Read"})
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeMessage, Text: "Checking."})
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeMessage, Text: "Done."})
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeTurnEnd, Text: "Done."})
	rows, err := g.log.List("c1", 0, -1, 20)
	var got []string
	for _, m := range rows[2:] {
		got = append(got, m.Text)
	}
	if err != nil || !slices.Equal(got, []string{"Checking.", "Done."}) || rows[2].D.Work == nil || rows[2].D.Work.Steps != 1 {
		t.Fatalf("messages %q, err %v", got, err)
	}
}

func TestLiveStreamingButtonNotSplitBySubagentTool(t *testing.T) {
	g := newRig(t)
	g.channel("c1", 2, "s1")
	g.called("s1", "t1", "c1", 2)
	const full = "请选择：\n<button type=\"send\">确定执行</button>\n<at name=\"kumo\" wait=\"确认执行\"/>"
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeTurnStart, From: "app1"})
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeWriting, Text: "请选择：\n<button type=\""})
	// Half-streamed <button type=" must stay hidden during live streaming.
	if m, ok := g.log.Get("c1", 3); !ok || m.Text != "请选择：" {
		t.Fatalf("live draft leaked raw button prefix: %+v", m)
	}
	// Interleaved background subagent tool call must not split or settle the parent's draft.
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeTool, Tool: "read", ToolParent: "subagent:f784a945-767e-4c53-948b-167ecc7ebd58"})
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeWriting, Text: "send\">确定执行</button>\n<at name=\"kumo\" wait=\"确认执行\"/>"})
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeMessage, Text: full})
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeTurnEnd, Text: full})

	rows, err := g.log.List("c1", 0, -1, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 {
		t.Fatalf("expected single continuous reply #3, got %d rows: %+v", len(rows), rows)
	}
	m := rows[2]
	if m.Seq != 3 || m.Text != "请选择：" {
		t.Fatalf("message #3 = seq %d text %q, want #3 %q", m.Seq, m.Text, "请选择：")
	}
	if len(m.D.Buttons) != 1 || m.D.Buttons[0].Type != "send" || m.D.Buttons[0].Label != "确定执行" || m.D.Buttons[0].Text != "确定执行" {
		t.Fatalf("buttons = %+v", m.D.Buttons)
	}
	if m.D.Wait == nil || m.D.Wait.Text != "确认执行" {
		t.Fatalf("wait = %+v", m.D.Wait)
	}
}

// NoticeMessage carries exact [Before, After) of the assistant text block. Even when the next
// tool call is already written to the transcript (with no result yet) before relay handles
// NoticeWriting, NoticeMessage revises the previous work span's To back to Before, pushes the
// update, sets the new message's stretch To/call.Line to After, and starts its work at After.
func TestLiveMessageBoundsPreventToolSlice(t *testing.T) {
	g := newRig(t)
	g.session("s1", 1) // End = 10
	g.channel("c1", 2, "s1")
	g.called("s1", "t1", "c1", 2)
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeTurnStart, From: "app1"})
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeWriting, Text: "Step 1."})
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeMessage, Text: "Step 1.", Before: 10, After: 60})
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeTool, Tool: "Bash"})

	// Simulate the exact agy race: before relay processes NoticeWriting for message #4,
	// the transcript already has assistant text [200, 260) AND the next Read call [260, 340)
	// with NO result written yet (End = 340).
	g.ss.mu.Lock()
	g.ss.states["s1"].End = 340
	g.ss.blocks["s1"] = []api.Block{
		{At: "10.0", Kind: api.BlockKindAssistant, Text: "Step 1."},
		{At: "60.0", Kind: api.BlockKindTool, ID: "c1", Name: "Bash", Result: &api.Result{At: "120.0", Text: "ok"}},
		{At: "200.0", Kind: api.BlockKindAssistant, Text: "Checking image."},
		{At: "260.0", Kind: api.BlockKindTool, ID: "c2", Name: "Read", Input: `{"file_path":"/tmp/a.png"}`},
	}
	g.ss.mu.Unlock()

	// Provisional settle on NoticeWriting sees End=340 and temporarily swallows Read at 260.
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeWriting, Text: "Checking image."})
	m3, _ := g.log.Get("c1", 3)
	if m3.D.Work == nil || m3.D.Work.Running || m3.D.Work.To != 340 {
		t.Fatalf("provisional #3 work = %+v, want To=340", m3.D.Work)
	}

	// NoticeMessage arrives with exact [200, 260): must revise #3 Work.To back to 200 and push update.
	evn := g.ev.count()
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeMessage, Text: "Checking image.", Before: 200, After: 260})
	m3, _ = g.log.Get("c1", 3)
	if m3.D.Work == nil || m3.D.Work.From != 60 || m3.D.Work.To != 200 {
		t.Fatalf("revised #3 work = %+v, want [60, 200)", m3.D.Work)
	}
	pushed := false
	for _, x := range g.ev.since(evn) {
		if x.what == "message-updated" && x.m.Seq == 3 && x.m.D.Work != nil && x.m.D.Work.To == 200 {
			pushed = true
		}
	}
	if !pushed {
		t.Fatalf("revised #3 Work.To=200 was not pushed: %s", whats(g.ev.since(evn)))
	}

	// Next tool call flushes #4 with stretch To=After=260 (matching call.Line) and opens #4's work at 260.
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeTool, Tool: "Read"})
	m4, _ := g.log.Get("c1", 4)
	if m4.D.To != 260 {
		t.Fatalf("#4 D.To = %d, want 260 (After)", m4.D.To)
	}
	if m4.D.Work == nil || m4.D.Work.From != 260 || !m4.D.Work.Running || m4.D.Work.Steps != 1 {
		t.Fatalf("#4 work = %+v, want running From=260 Steps=1", m4.D.Work)
	}
	open := g.rt.Open("s1")
	if len(open) != 1 || open[0].Line != 260 || open[0].Line != m4.D.To {
		t.Fatalf("call.Line = %+v, want 260 == #4.D.To", open)
	}
}

// When NoticeMessage carries no bounds (0, 0 — older peer, unflushed file-tailed record, or
// text+tool sharing one transcript line), relay falls back to the current record end.
func TestLiveMessageWithoutBoundsFallsBackToEnd(t *testing.T) {
	g := newRig(t)
	g.session("s1", 1) // End = 10
	g.channel("c1", 2, "s1")
	g.called("s1", "t1", "c1", 2)
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeTurnStart, From: "app1"})
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeWriting, Text: "Step 1."})
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeMessage, Text: "Step 1."})
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeTool, Tool: "Bash"})

	g.ss.mu.Lock()
	g.ss.states["s1"].End = 340
	g.ss.mu.Unlock()

	g.notice("s1", "t1", session.Notice{Kind: session.NoticeWriting, Text: "Step 2."})
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeMessage, Text: "Step 2."})
	g.notice("s1", "t1", session.Notice{Kind: session.NoticeTool, Tool: "Read"})

	m3, _ := g.log.Get("c1", 3)
	m4, _ := g.log.Get("c1", 4)
	if m3.D.Work == nil || m3.D.Work.To != 340 {
		t.Fatalf("#3 fallback Work.To = %+v, want 340", m3.D.Work)
	}
	if m4.D.Work == nil || m4.D.Work.From != 340 || m4.D.To != 340 {
		t.Fatalf("#4 fallback = D.To:%d work:%+v, want 340", m4.D.To, m4.D.Work)
	}
	if open := g.rt.Open("s1"); len(open) != 1 || open[0].Line != 340 {
		t.Fatalf("fallback call.Line = %+v, want 340", open)
	}
}

// Restart after speaking a progress line while its tool is still running must resume the turn:
// call.Line and m.D.To use After (180), so recoverReply reads strictly past the progress text
// at 100.0 instead of mistaking it for an already-delivered final reply and closing the call.
func TestRestartAfterProgressMidToolResumes(t *testing.T) {
	g := newRig(t)
	g.session("a", 1)
	g.channel("c1", 0, "a")
	g.withFacts("a")
	g.called("a", "t1", "c1", 1)

	g.ss.mu.Lock()
	g.ss.states["a"].End = 250
	g.ss.blocks["a"] = []api.Block{
		{At: "100.0", Kind: api.BlockKindAssistant, Text: "Checking the preview image."},
		{At: "180.0", Kind: api.BlockKindTool, ID: "c1", Name: "Read", Input: `{"file_path":"/tmp/a.png"}`},
	}
	g.ss.mu.Unlock()

	g.notice("a", "t1", session.Notice{Kind: session.NoticeTurnStart, From: "app1"})
	g.notice("a", "t1", session.Notice{Kind: session.NoticeWriting, Text: "Checking the preview image."})
	g.notice("a", "t1", session.Notice{Kind: session.NoticeMessage, Text: "Checking the preview image.", Before: 100, After: 180})
	g.notice("a", "t1", session.Notice{Kind: session.NoticeTool, Tool: "Read"})

	m, ok := g.log.Get("c1", 1)
	if !ok || m.D.To != 180 {
		t.Fatalf("progress message = %+v, want D.To=180", m)
	}
	if open := g.rt.Open("a"); len(open) != 1 || open[0].Line != 180 {
		t.Fatalf("call before restart = %+v, want Line=180", open)
	}

	// Simulate Iridium restarting while Read is still mid-flight (process died, Live=false).
	g.ss.mu.Lock()
	g.ss.states["a"].Live = false
	g.ss.states["a"].Status = api.StatusIdle
	g.ss.mu.Unlock()

	facts, ledger := g.r.facts, g.r.ledger
	g.r.Close()
	g.rt = route.New(g.st)
	g.r = New(Deps{Log: g.log, Sessions: g.ss, Route: g.rt, Store: g.st, Events: g.ev, Host: g.h, Facts: facts, Ledger: ledger, Logf: t.Logf})
	g.r.SettleMissed()

	g.wait("resumed after restart", func() bool { return len(g.ss.given("a")) > 0 })
	got := g.ss.given("a")[0]
	if !strings.Contains(got.text, "Iridium restarted") {
		t.Fatalf("expected restart continuation prompt, got:\n%s", got.text)
	}
}

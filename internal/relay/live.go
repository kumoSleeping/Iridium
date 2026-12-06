package relay

import (
	"strconv"
	"strings"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/channel"
	"github.com/kumoSleeping/iridium/internal/session"
)

// Messages as they are written (docs/next/ui.md): what an agent says in a turn a channel's
// message woke is a message of that channel (docs/route.md: routeOf says which) from the moment it
// begins to write it (message-created, _data.writing), changed as it grows (message-updated, the
// whole of it each time) and once more when it is whole. What it does after is that message's
// work (<iridium:work>), changed with each call; an agent that calls a tool before it said
// anything in its turn has a message of no words that carries it. A turn no call woke writes in
// no channel: it is its record's alone. These go to the connections that asked for them
// (Identify.Live); the others are told each message once, whole, as before.

// noticeWritten: the relay's own, to itself: what an agent wrote since it was last told is
// told now (the pieces come faster than they are worth telling).
const noticeWritten session.NoticeKind = "relay:written"

// writeEvery is how often at most a message being written is told again.
const writeEvery = 120 * time.Millisecond

// saying is what an agent is at in its turn.
type saying struct {
	// turn: the turn it is of (session.Notice.Turn); ch: the channel its words are written in
	// (routeOf), "" not known yet or none.
	turn, ch string
	// seq: the message being written, 0 none; text, what there is of it; told, when it was
	// last told; due, a noticeWritten is on its way.
	seq  int64
	text strings.Builder
	told time.Time
	due  bool
	// carrier: the message of this turn that carries the work now (the last it said, or one of
	// no words), 0 none yet.
	carrier int64
	// last: the words of the last message it said in this turn.
	last string
	// pre: the message made as its turn began, of no words and no work yet: its first words are
	// that message's, or its first work; neither come, it is taken away again. greet: its turn
	// began where it was not known yet where it was called: pre is made once that is known.
	pre   int64
	greet bool
	// from: how far its record went when the message that carries the work began (or its turn,
	// for one of no words): where that work's steps begin, whatever of them the record has by
	// the time the first is told. hasFrom: whether from has been set (0 is valid for a new record).
	from    int64
	hasFrom bool
}

func (r *Relay) sayingOf(id string) *saying {
	r.mu.Lock()
	defer r.mu.Unlock()
	st := r.live[id]
	if st == nil {
		st = &saying{}
		r.live[id] = st
	}
	return st
}

// turnOf is what id's agent is at in turn: anew where it was at another (one going on from
// before this process, whose start was not told). turn "": whichever it is at.
func (r *Relay) turnOf(id, turn, origin string) *saying {
	r.mu.Lock()
	st := r.live[id]
	r.mu.Unlock()
	if st != nil && turn != "" && st.turn != "" && st.turn != turn {
		r.rest(id, origin)
	}
	st = r.sayingOf(id)
	if st.turn == "" {
		st.turn = turn
	}
	return st
}

// where is the channel what id's agent writes in its turn is written in (routeOf); "" none.
func (r *Relay) where(id string, st *saying) string {
	if st.ch == "" && r.log != nil {
		st.ch = r.routeOf(id, st.turn)
	}
	return st.ch
}

// endOf is how far session id's record goes now: where what its agent does next begins.
func (r *Relay) endOf(id string) int64 {
	if st, err := r.ss.State(id); err == nil {
		return st.End
	}
	return 0
}

// toolFrom is where a tool call begins in session id's record when st.from was not set before it
// (a turn running across a restart, or a tool call after a steered message): the call itself if
// the record already ends with it, else the record's end now.
func (r *Relay) toolFrom(id, tool string) int64 {
	end := r.endOf(id)
	if end == 0 {
		return 0
	}
	p, err := r.ss.Messages(id, -1, -1)
	if err != nil || len(p.Blocks) == 0 {
		return end
	}
	if last := p.Blocks[len(p.Blocks)-1]; last.Kind == api.BlockKindTool && (tool == "" || last.Name == tool) && last.Result == nil {
		if line, _, _ := strings.Cut(last.At, "."); line != "" {
			if n, err := strconv.ParseInt(line, 10, 64); err == nil {
				return n
			}
		}
	}
	return end
}

// settle: the work message seq of st's channel carries is done, at id's record's end.
func (r *Relay) settle(id string, st *saying, seq int64, origin string) {
	r.settleAt(id, st.ch, seq, r.endOf(id), origin)
}

// settleAt ends the work on message seq of channel ch with To capped at to (falling back to
// endOf(id) when to <= 0).
func (r *Relay) settleAt(id, ch string, seq, to int64, origin string) {
	if seq == 0 || ch == "" {
		return
	}
	cur, ok := r.log.Get(ch, seq)
	if !ok || cur.D.Work == nil || !cur.D.Work.Running {
		return
	}
	if to <= 0 {
		to = r.endOf(id)
	}
	if m, ok := r.log.SetWork(ch, seq, func(w *channel.Work) {
		w.Running = false
		if w.At != 0 {
			w.Ms = max(time.Now().UnixMilli()-w.At, 1)
		}
		w.To = to
	}); ok {
		r.out.Live("message-updated", m, false, origin)
	}
}

// userRecorded: id's agent genuinely accepted a user message into its transcript at [before, after).
// When the agent already had an active carrier in this turn, settle that carrier strictly before
// the user block and open a fresh pre-message starting at after so subsequent work/words appear
// directly below the user's message in the channel it was called in (kumo, 2026-11-25).
func (r *Relay) userRecorded(id string, st *saying, before, after int64, origin string) {
	if r.log == nil {
		return
	}
	ch := r.where(id, st)
	if st.carrier == 0 || st.seq != 0 {
		if after > 0 {
			st.from, st.hasFrom = after, true
			if st.carrier == 0 && st.pre != 0 {
				_, _ = r.log.SetWork(ch, st.pre, func(w *channel.Work) {
					if w.Steps == 0 {
						w.From = after
					}
				})
			}
		}
		return
	}
	r.settleAt(id, ch, st.carrier, before, origin)
	st.carrier = 0
	if after > 0 {
		st.from, st.hasFrom = after, true
	} else {
		st.from, st.hasFrom = r.endOf(id), true
	}
	if st.pre == 0 {
		m, err := r.log.BeginWork(ch, id, channel.Work{Running: true, At: time.Now().UnixMilli(), From: st.from})
		if err == nil && m.Seq != 0 {
			st.pre = m.Seq
			r.out.Live("message-created", m, false, origin)
		}
	}
}

// writing: session id's agent wrote piece of a message.
func (r *Relay) writing(id string, st *saying, piece, origin string) {
	if r.log == nil || piece == "" {
		return
	}
	st.text.WriteString(piece)
	ch := r.where(id, st)
	if ch == "" {
		return // written in no channel: its record's alone
	}
	if st.seq == 0 {
		if strings.TrimSpace(st.text.String()) == "" {
			return // nothing to show yet
		}
		st.from, st.hasFrom = r.endOf(id), true
		pre := st.pre
		m, err := r.log.Begin(ch, id, st.text.String(), true, pre)
		if err != nil || m.Seq == 0 {
			r.logf("relay: channel %s of %s: %v", ch, id, err)
			st.text.Reset()
			return
		}
		// It speaks again: what it did since it last spoke is done.
		r.settle(id, st, st.carrier, origin)
		st.seq, st.carrier, st.told = m.Seq, m.Seq, time.Now()
		r.begun(id, st, pre, m, origin)
		return
	}
	if time.Since(st.told) >= writeEvery {
		r.written(id, origin)
		return
	}
	if !st.due {
		st.due = true
		time.AfterFunc(writeEvery, func() { r.queue(session.Notice{Session: id, Kind: noticeWritten}) })
	}
}

// written tells what there is now of the message id's agent is writing.
func (r *Relay) written(id, origin string) {
	r.mu.Lock()
	st := r.live[id]
	r.mu.Unlock()
	if st == nil {
		return
	}
	st.due = false
	if st.seq == 0 {
		return
	}
	m, ok := r.log.Get(st.ch, st.seq)
	if !ok {
		return
	}
	m.Text, m.D.Writing = st.text.String(), true
	st.told = time.Now()
	r.out.Live("message-updated", m, true, origin)
}

// say: id's agent said text, whole: the message it was writing is that, or (an agent that says
// its words whole) a message is made of it now. It is held: what the agent does next tells
// whether it was its reply.
func (r *Relay) say(id string, st *saying, text, origin string) {
	ch := r.where(id, st)
	var m channel.Message
	switch {
	case ch == "":
		st.seq, st.last = 0, text
		st.text.Reset()
		return
	case st.seq != 0:
		got, ok := r.log.Wrote(ch, st.seq, text)
		if !ok {
			st.seq = 0
			st.text.Reset()
			return
		}
		m = got
		r.out.Live("message-updated", m, false, origin)
	default:
		if strings.TrimSpace(text) == "" {
			return
		}
		st.from, st.hasFrom = r.endOf(id), true
		pre := st.pre
		got, err := r.log.Begin(ch, id, text, false, pre)
		if err != nil || got.Seq == 0 {
			r.logf("relay: channel %s of %s: %v", ch, id, err)
			return
		}
		m = got
		r.settle(id, st, st.carrier, origin)
		r.begun(id, st, pre, m, origin)
	}
	st.seq, st.carrier, st.last = 0, m.Seq, text
	st.text.Reset()
	r.flush(id, "progress", origin)
	r.mu.Lock()
	r.held[id] = held{m, st.turn}
	r.mu.Unlock()
}

// step: id's agent calls tool.
func (r *Relay) step(id string, st *saying, tool, origin string) {
	if r.log == nil {
		return
	}
	ch := r.where(id, st)
	if ch == "" {
		return
	}
	now := time.Now().UnixMilli()
	if !st.hasFrom {
		st.from, st.hasFrom = r.toolFrom(id, tool), true
	}
	if st.carrier == 0 && st.pre != 0 {
		st.carrier, st.pre = st.pre, 0
	}
	if st.carrier == 0 {
		m, err := r.log.BeginWork(ch, id, channel.Work{Steps: 1, Tool: tool, Running: true, At: now, From: st.from, Agents: sendsAgent(tool)})
		if err != nil || m.Seq == 0 {
			r.logf("relay: channel %s of %s: %v", ch, id, err)
			return
		}
		st.carrier = m.Seq
		r.out.Live("message-created", r.timed(id, m, 0), false, origin)
		return
	}
	m, ok := r.log.SetWork(ch, st.carrier, func(w *channel.Work) {
		if w.Steps == 0 {
			w.At, w.From = now, st.from
		}
		w.Steps++
		w.Agents += sendsAgent(tool)
		w.Tool, w.Running, w.Ms, w.To = tool, true, 0, 0
	})
	if ok {
		r.out.Live("message-updated", m, true, origin)
	}
}

// rest: id's agent is at nothing (its turn ended, was cut short, or another begins): what it
// was writing is as far as it got, its work done.
func (r *Relay) rest(id, origin string) {
	if r.log == nil {
		return
	}
	r.mu.Lock()
	st := r.live[id]
	delete(r.live, id)
	r.mu.Unlock()
	if st == nil || st.ch == "" {
		return
	}
	if st.seq != 0 {
		if m, ok := r.log.Wrote(st.ch, st.seq, st.text.String()); ok {
			r.out.Live("message-updated", m, false, origin)
		}
	}
	r.settle(id, st, st.carrier, origin)
	if st.pre != 0 {
		r.gone(st.ch, st.pre, origin)
	}
}

// greet: id's agent begins a turn: a message of its at once where it was called, of no words
// yet, that says it is at it (kumo, 2026-11-24: nothing told a person their words were taken till
// the agent wrote its first). What it first says or does is that message's. Where it was called
// is not known yet (the input that woke it not taken yet), it is made once it is (Taken).
func (r *Relay) greet(id string, st *saying, origin string) {
	if r.log == nil || st.pre != 0 || st.carrier != 0 || st.seq != 0 {
		st.greet = false
		return
	}
	ch := r.where(id, st)
	if st.greet = ch == ""; st.greet {
		return
	}
	st.from, st.hasFrom = r.endOf(id), true
	m, err := r.log.BeginWork(ch, id, channel.Work{Running: true, At: time.Now().UnixMilli(), From: st.from})
	if err != nil || m.Seq == 0 {
		return
	}
	st.pre = m.Seq
	r.out.Live("message-created", r.timed(id, m, 0), false, origin)
}

// begun: m is the message st's agent begins to say: the one made as its turn began (pre), now
// with words, or another, and then that one is not needed.
func (r *Relay) begun(id string, st *saying, pre int64, m channel.Message, origin string) {
	m = r.timed(id, m, pre)
	st.pre = 0
	if pre != 0 && m.Seq == pre {
		r.out.Live("message-updated", m, false, origin)
		return
	}
	if pre != 0 {
		r.gone(st.ch, pre, origin)
	}
	r.out.Live("message-created", m, false, origin)
}

func (r *Relay) timed(id string, m channel.Message, previous int64) channel.Message {
	if timed, ok := r.log.BindTiming(id, m.Channel, m.Seq, previous); ok {
		return timed
	}
	return m
}

func (r *Relay) finishTiming(id string, at int64, origin string) {
	if r.log != nil {
		if m, ok := r.log.FinishTiming(id, at); ok {
			r.out.Live("message-updated", m, false, origin)
		}
	}
}

// gone takes message seq of channel ch away, one made as a turn began that came to nothing.
func (r *Relay) gone(ch string, seq int64, origin string) {
	m, ok := r.log.Get(ch, seq)
	if !ok {
		return
	}
	r.log.Forget(ch, seq)
	r.out.Gone(m, origin)
}

// sendsAgent is 1 where a call of tool sends a subagent off (Claude's Agent, Task before it).
func sendsAgent(tool string) int {
	if tool == "Agent" || tool == "Task" {
		return 1
	}
	return 0
}

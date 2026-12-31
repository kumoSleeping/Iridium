package session

import (
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
)

// NoticeKind is what happened in a session, for those that pass it on: plugins, bots.
type NoticeKind string

const (
	NoticeTurnStart NoticeKind = "turn_start"
	NoticeMessage   NoticeKind = "message"  // the agent said Text mid-turn (the last one is the reply)
	NoticeTool      NoticeKind = "tool"     // the agent calls Tool
	NoticeTurnEnd   NoticeKind = "turn_end" // Text: its reply; Background: tasks still run
	NoticeAsk       NoticeKind = "ask"      // Ask opened: needs you
	NoticeAskDone   NoticeKind = "ask_done" // RequestID answered or withdrawn
	NoticeError     NoticeKind = "error"    // the agent process ended badly: Text says how
	NoticeStatus    NoticeKind = "status"   // the lamp changed to Status
	NoticeCompacted NoticeKind = "compacted"
	// NoticeStarted: the agent's process started (new or again), given its system prompt anew
	// unless Kept (docs/inputs.md "账").
	NoticeStarted NoticeKind = "started"
	// NoticeQuota: the agent was refused for its quota till Resets (ms; 0 not said), or, Resets
	// -1, told it may go on (docs/inputs.md, timing 5).
	NoticeQuota NoticeKind = "quota"
	// NoticeTaken: input Text is given to the agent now, told before it is written: what the
	// agent says after this notice may answer it, what it said before may not.
	NoticeTaken NoticeKind = "taken"
	// NoticeEnded: the agent process ended while a turn ran and the turn is not run again (a stop,
	// a crash not continued): no turn_end follows. Waiting as at a turn's end.
	NoticeEnded NoticeKind = "ended"
	// NoticeModel: the model the session runs as became known or changed (its agent said it, or
	// one was picked): what follows its model (its face) is looked at again.
	NoticeModel NoticeKind = "model"
	// NoticeWriting: the agent is writing a message, Text what came of it now (a piece; the
	// whole follows as NoticeMessage). Many a second: who watches must take it lightly.
	NoticeWriting NoticeKind = "writing"
	// NoticeThinking: the agent is thinking, Text what came of it now (a piece). Many a second,
	// as NoticeWriting; it ends as the agent writes, calls a tool or its turn ends.
	NoticeThinking NoticeKind = "thinking"
	// NoticeUnwritten: what the agent was writing (NoticeWriting) came to nothing: no
	// NoticeMessage of it follows.
	NoticeUnwritten NoticeKind = "unwritten"
	// NoticeUserRecorded: a user message was actually recorded into the agent's transcript at
	// byte range [Before, After). Unlike NoticeTaken (fired before Send), this marks the exact
	// moment the agent accepted the input into its conversation (matching TranscriptView).
	NoticeUserRecorded NoticeKind = "user_recorded"
	// NoticeTasks: the agent's background tasks changed (one began, one ended; none are left once
	// its process is gone): the session's state has them.
	// NoticeCaught: the session's record is read to now as it is taken up (what an earlier
	// daemon saw read again, what it wrote meanwhile read; one that ended before this daemon, its
	// record read): its state is whole. Once each time it is taken up.
	NoticeCaught NoticeKind = "caught"
	NoticeTasks  NoticeKind = "tasks"
)

// Notice is one thing that happened in a session, live (never from a replay).
type Notice struct {
	Session    string
	Kind       NoticeKind
	Text       string
	Tool       string
	ToolParent string // enclosing call for a nested NoticeTool
	Ask        *api.Ask
	RequestID  string
	Status     api.Status
	Background bool
	TaskIDs    []string `json:",omitempty"` // Running tasks on NoticeCaught and NoticeTasks.
	// Before, After on NoticeUserRecorded and NoticeMessage: byte offsets [Before, After) of the
	// recorded block in the session's transcript. On NoticeUserRecorded they bound the user block;
	// on NoticeMessage (when After > Before) Before closes the prior work span and After starts the
	// next work span and advances the call's spoken line. Zero when unknown so relay falls back.
	Before, After int64
	// Resets, on NoticeQuota: when the quota that refused it comes back (ms; 0 not said; -1 it was
	// not refused).
	Resets int64 `json:",omitempty"`
	// QuotaLimit, on NoticeQuota: true when stopped by a local Master quota limit (not provider exhaustion).
	QuotaLimit bool `json:",omitempty"`
	// QuotaGrace, QuotaTier, QuotaCap, on NoticeQuota when QuotaLimit is true: whether task grace
	// (>0%) was reached vs stopped directly on the tier cap, and which tier/cap % triggered it.
	QuotaGrace bool   `json:",omitempty"`
	QuotaTier  string `json:",omitempty"`
	QuotaCap   *int   `json:",omitempty"`
	// Kept, on NoticeStarted: the agent resumed keeping the system prompt it began with.
	Kept bool `json:",omitempty"`
	// Asked: a compaction you asked for (/compact), not the agent's own as its context ran full.
	Asked bool
	// Failed, at a turn's end: why it failed, as its agent said (agent.TurnFailed); "" it did not.
	Failed string
	// Waiting, at a turn's end: the inputs that still wait in the queue, or in the agent's own
	// (sent, not taken by it yet: told taken again after the end, the next turn's), which the
	// turn did not take (what was given before it ended and is not among them, it took).
	Waiting []string
	// From, on a turn's start and an ask: the terminal that began the turn; Via, the session whose
	// agent sent the message that began it (ir send, ir new), if one did.
	From, Via string
	// Input, on a turn's start: the input that began it, as its agent's driver tells; "": none
	// (the agent began it itself), or not told.
	Input string
	// Reports, on the start of a turn its agent began itself: the turn whose call, held for its
	// background tasks, it reports on (route.Router.Of), as the Iridium that runs it says; "":
	// none, or not said.
	Reports string `json:",omitempty"`
	// Turn: the turn of the session it is of (docs/route.md), stamped here, never by a driver
	// (Turns): from a turn's start to its end every notice has its id; an input taken (NoticeTaken)
	// has the id of the turn it goes into, the next one where none runs. "" for one of no turn (a
	// lamp, an ask, between turns).
	Turn string
}

// Watch calls f with every notice from now on, in order per session. f runs on the session's
// reading goroutine: it must not block for long, nor call back into a session synchronously.
func (m *Manager) Watch(f func(Notice)) {
	m.wmu.Lock()
	m.watchers = append(m.watchers, f)
	m.wmu.Unlock()
}

// goesOn: hosted session id's agent is in a turn as it is taken up (Turns.GoesOn).
func (m *Manager) goesOn(id string) {
	m.wmu.Lock()
	m.turns.GoesOn(id)
	m.wmu.Unlock()
}

func (m *Manager) notify(ns ...Notice) {
	if len(ns) == 0 {
		return
	}
	m.wmu.Lock()
	ws := m.watchers
	for i := range ns {
		m.turns.Stamp(&ns[i])
	}
	m.wmu.Unlock()
	for _, n := range ns {
		for _, f := range ws {
			f(n)
		}
	}
}

// Turns stamps notices with the turn they are of (Notice.Turn), per session, as they are told in
// order. A turn begins with NoticeTurnStart, or with the first thing its agent writes or does
// where none was begun; it is over with NoticeTurnEnd or NoticeEnded. One going on across a
// restart keeps its id (Before): its calls, its person and its grants are kept under it. Its zero
// value is ready; it is not safe for use by two at a time.
type Turns struct {
	now  map[string]string // session: the turn going on
	next map[string]string // session: the id the next turn will have (an input taken between turns)
	// before: by session, the turn going on as the process before this one ended, until this one
	// is told that it goes on, that it is over, or that another began.
	before map[string]string
}

// Before: turn was going on in session as the process before this one ended.
func (t *Turns) Before(session, turn string) {
	if t.before == nil {
		t.before = map[string]string{}
	}
	t.before[session] = turn
}

// GoesOn: session's agent is in a turn as this process takes it up, before a notice of it.
func (t *Turns) GoesOn(session string) {
	if was := t.before[session]; was != "" && t.now[session] == "" {
		t.init()
		t.now[session] = was
		delete(t.before, session)
	}
}

func (t *Turns) init() {
	if t.now == nil {
		t.now, t.next = map[string]string{}, map[string]string{}
	}
}

// Stamp gives n its turn, where it has none.
func (t *Turns) Stamp(n *Notice) {
	if n.Turn != "" || n.Session == "" {
		return
	}
	t.init()
	next := func() string {
		id := t.next[n.Session]
		if id == "" {
			id = NewTurnID()
		}
		delete(t.next, n.Session)
		return id
	}
	switch n.Kind {
	case NoticeTurnStart:
		t.now[n.Session] = next()
		n.Turn = t.now[n.Session]
		delete(t.before, n.Session)
	case NoticeTaken:
		if n.Turn = t.now[n.Session]; n.Turn == "" {
			if t.next[n.Session] == "" {
				t.next[n.Session] = NewTurnID()
			}
			n.Turn = t.next[n.Session]
		}
	case NoticeMessage, NoticeWriting, NoticeTool, NoticeUserRecorded:
		t.GoesOn(n.Session)
		if t.now[n.Session] == "" {
			// Not the next one an input was taken for: that one begins with its start.
			t.now[n.Session] = NewTurnID()
		}
		n.Turn = t.now[n.Session]
	case NoticeTurnEnd, NoticeEnded:
		t.GoesOn(n.Session)
		n.Turn = t.now[n.Session]
		delete(t.now, n.Session)
	default:
		n.Turn = t.now[n.Session]
	}
}

// NewTurnID is a turn's id: unique to its session, across restarts too.
func NewTurnID() string {
	return "t" + strconv.FormatInt(time.Now().UnixNano(), 36) + strconv.FormatUint(uint64(turnN.Add(1)), 36)
}

var turnN atomic.Uint32

// failedWords is why a turn failed, said short: its first line that says something, at most 500
// characters (an API's error may be a whole HTML page).
func failedWords(why string) string {
	for _, l := range strings.Split(why, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			if r := []rune(l); len(r) > 500 {
				l = string(r[:500]) + "…"
			}
			return l
		}
	}
	return ""
}

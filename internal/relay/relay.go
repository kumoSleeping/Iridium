// Package relay is Iridium's middle layer (docs/route.md "三层"): whom a channel's message wakes
// (its members and their triggers, package deliver), what each is given (package ctx/assemble),
// the call kept of it (package route) and how it is handed to the agent (sessions.Sessions:
// queued, steered in, a turn of its own). On the way back the sessions' notices come here: what
// an agent writes in a turn is written in the channel its turn was called from (route.Of), and
// told out as Satori's events (Events). Agents and sessions know no channel; Satori knows no
// session as a channel. The server only wires the layers together.
package relay

import (
	"sync"
	"time"

	"github.com/kumoSleeping/iridium/internal/activity"
	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/channel"
	"github.com/kumoSleeping/iridium/internal/ctx/assemble"
	"github.com/kumoSleeping/iridium/internal/gate"
	"github.com/kumoSleeping/iridium/internal/route"
	"github.com/kumoSleeping/iridium/internal/satori"
	"github.com/kumoSleeping/iridium/internal/session"
	"github.com/kumoSleeping/iridium/internal/sessions"
	"github.com/kumoSleeping/iridium/internal/store"
)

// Log is the channels' log (package channel's Service): who is in each channel, what was said
// there, how far each agent has read it.
type Log interface {
	Members(ch string) ([]channel.Member, error)
	Agents(ch string) []string
	Of(session string) []string
	In(ch, session string) bool
	Nick(session string) string
	// Named: a channel's members, each agent with its name and what calls it there; Shown, what
	// an agent is shown as (its nick, else its name).
	Named(ch string) ([]channel.Member, error)
	Shown(session string) string
	Call(ch, session string) string
	Channel(id string) (store.Channel, bool)
	Get(ch string, seq int64) (channel.Message, bool)
	ByRef(ch, ref string) (channel.Message, bool)
	List(ch string, before, after int64, limit int) ([]channel.Message, error)
	Between(ch string, after, before int64, limit int) ([]channel.Message, error)
	Seen(ch, session string, seq int64)
	Unseen(ch, session string, seq int64)
	Given(f func(at int64))
	Doing(session string) activity.Activity
	Unsay(ch string, seq int64)
	Revise(ch string, seq int64, text *string, f func(*channel.Data)) (channel.Message, bool)
	// What an agent writes in a turn, as it writes it (live.go).
	Begin(ch, session, text string, writing bool, pre int64) (channel.Message, error)
	BeginWork(ch, session string, w channel.Work) (channel.Message, error)
	Wrote(ch string, seq int64, text string) (channel.Message, bool)
	SetWork(ch string, seq int64, f func(*channel.Work)) (channel.Message, bool)
	Forget(ch string, seq int64)
	Final(m channel.Message) channel.Message
	SettleLive()
	StartTiming(session string, at int64)
	BindTiming(session, ch string, seq, previous int64) (channel.Message, bool)
	FinishTiming(session string, at int64) (channel.Message, bool)
}

// Events are the channels' writes told out (Satori's events; package satori's Service): each
// writes into the log as it says and tells those who see the channel.
type Events interface {
	// Note writes a line of Iridium's own into channel ch.
	Note(ch, text, origin string, ev *channel.Event) int64
	// Input writes what someone wrote in channel ch (an agent's ir words: of's Sent).
	Input(ch, id, text string, from satori.User, origin string, of ...channel.Data) int64
	// Said writes session's agent's words whole in channel ch (a reply written while nobody
	// listened).
	Said(ch, session, text, origin string, d channel.Data) (channel.Message, bool)
	// Live tells m, being written, to the connections that take messages live (typ
	// message-created or message-updated; passing: told again soon); Whole tells m, said, to all
	// (kind progress, reply); Gone, that m is no more.
	Live(typ string, m channel.Message, passing bool, origin string)
	Whole(m channel.Message, kind, origin string)
	Gone(m channel.Message, origin string)
	// Asked writes session's agent's ask in channel ch, a card answered from any channel it is
	// told in; AskOver closes it in channels chs; Failed writes its error in channels chs.
	Asked(ch, session string, a api.Ask, origin string) (seq int64, noted bool)
	AskOver(session, request string, chs []string)
	Failed(chs []string, session, text, origin string)
}

// Store is what the relay keeps in the store: what each agent was given (its injections), and
// what it reads of a channel's overlay, scripts and roles.
type Store interface {
	Injections(session string, limit int) ([]store.Injection, error)
	AddInjection(in store.Injection) error
	RemoveInjection(session, input string) error
	Overlay(id string) store.Overlay
	Scripts(ch string) ([]store.Script, error)
	RoleOf(session string) string
}

// Host is the rest of Iridium the relay asks (the server): an agent's own (its ir, hints, the
// title's turn), names and faces, terminals, profiles, recalls, whose turn is whose, the @-marks,
// the scripts.
type Host interface {
	// HasIR: session's agent has ir; TakeHints, Iridium's lines waiting for it, once; TitleDue,
	// TitleGiven: a channel's title is due to it again (session.Manager's).
	HasIR(session string) bool
	TakeHints(session string) (assemble.Injection, bool)
	TitleDue(session string) bool
	TitleGiven(session string)
	// ChannelName is channel ch's name or title, masked; Title its name or title unmasked, its
	// id if none (session.Manager.Called); Mask masks the credentials' values in text.
	ChannelName(ch string) string
	Title(ch string) string
	Mask(text string) string
	// EndpointName is what an app or a computer goes by now; Far, the app of the other Iridium
	// that runs session, if one does; OwnName, this Iridium's name.
	EndpointName(id string) string
	Far(session string) (app string, ok bool)
	OwnName() string
	// TriggerWords and OnText say a member's triggers as its agent is told them.
	TriggerWords(on []api.Trigger) string
	OnText(ts []api.Trigger) string
	// ProfileChanges are the changes of the channel's people since session to was last told;
	// Recalled and Edited, the messages taken back and changed since it was given them.
	ProfileChanges(ch, to string) []assemble.ProfileChange
	Recalled(session, ch string, seen int64) []int64
	Edited(session, ch string, seen int64) []assemble.Edited
	// NoteInput notes whose an input given to session is; UnnoteInput forgets it; SaidOrigin is
	// whose turn session's agent writes in now; CallBy is call c with whose it is (origin o: its
	// Who and Name), so another Iridium that runs the session counts its use to them.
	NoteInput(session, input string, o gate.Identity)
	UnnoteInput(input string)
	SaidOrigin(session string) (gate.Identity, bool)
	CallBy(c session.Call, o *gate.Identity) session.Call
	// Names marks the logins message seq of ch names (author: who wrote it); Unnames takes the
	// marks back.
	Names(ch string, seq int64, text, author string) []string
	Unnames(ch string, seq int64, members []string)
	// Heard: message seq of ch was said, the scripts listening there hear it (lk: where its turn
	// stands in the channel's run).
	Heard(ch string, seq int64, text, member, name string, lk Link)
	// Spawned is what session was started for (by whom, for which channel); nil none.
	Spawned(session string) *api.Spawned
	// TellIn: session's asks and errors are told in channel ch, one it is in.
	TellIn(session, ch string) bool
	// ReadsChanged: how far channel ch is read changed.
	ReadsChanged(ch string)
}

// Relay is the middle layer: New, then Notice each session's notice, Close at the end.
type Relay struct {
	log   Log
	ss    sessions.Sessions
	route *route.Router
	st    Store
	out   Events
	host  Host
	logf  func(string, ...any)

	// Chain: each channel's run of agents passing messages on.
	Chain   Chains
	answers answers
	goneOn  goOns
	halts   halts
	// stoppedBy: who stopped each session's turn, by name, till its calls are closed (closeCalls).
	stoppedBy sync.Map

	notices notices
	// held, origin, live: each session's turn as its notices tell it (live.go); the worker's.
	mu     sync.Mutex
	held   map[string]held
	origin map[string]string
	live   map[string]*saying
}

// Deps are the layers the relay is between.
type Deps struct {
	Log      Log
	Sessions sessions.Sessions
	Route    *route.Router
	Store    Store
	Events   Events
	Host     Host
	Logf     func(string, ...any)
}

// New is the relay over d. What was being written when the last process ended is settled first.
func New(d Deps) *Relay {
	if d.Logf == nil {
		d.Logf = func(string, ...any) {}
	}
	r := &Relay{log: d.Log, ss: d.Sessions, route: d.Route, st: d.Store, out: d.Events, host: d.Host, logf: d.Logf,
		held: map[string]held{}, origin: map[string]string{}, live: map[string]*saying{}}
	r.notices.init()
	if r.log != nil {
		r.log.SettleLive()
	}
	go r.work()
	return r
}

// Close stops taking notices and waits a little for what is being done.
func (r *Relay) Close() {
	r.answers.close()
	r.notices.close()
}

// heldGrace is how long a held call whose tasks are all over waits for the turn that reports
// them, the agent at rest: that turn begins as the last one ends, when it comes at all.
var HeldGrace = 30 * time.Second

// MarkStopped keeps who stops session id's turn (by name), for the lines its calls get.
func (r *Relay) MarkStopped(id, by string) { r.stoppedBy.Store(id, by) }

// Unmark forgets who stopped session id's turn (the stop failed).
func (r *Relay) Unmark(id string) { r.stoppedBy.Delete(id) }

// Lock holds session's agent for one message at a time: each is given what it has not seen,
// once, and its turn's end is not looked at between.
func (r *Relay) Lock(session string) func() { return r.Chain.lock(session) }

// FromIridium is who Iridium's own lines to an agent are from.
var FromIridium = session.From(gate.HostID, "Iridium")

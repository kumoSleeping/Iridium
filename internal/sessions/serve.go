package sessions

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"sync"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/hub"
	"github.com/kumoSleeping/iridium/internal/session"
)

// PeerMay are the calls another Iridium may make of a session this one runs for it: what a
// person in its channel does with the agent there. Its mode, its rules, a command line in its
// folder, an approval asked: this Iridium's own people's alone (kumo, 2026-12-05).
var PeerMay = map[string]bool{
	"State": true, "Where": true, "Messages": true, "Raw": true, "Full": true, "Image": true,
	"InTurn": true, "AskKind": true, "IsCommand": true, "RunsItself": true, "SessionPresets": true, "File": true, "Quota": true, "Usage": true,
	"SendAs": true, "SendIfRunning": true, "EditQueued": true, "DeleteQueued": true, "Requeue": true,
	"Continue": true, "Steer": true, "Interrupt": true, "Stop": true, "StopTask": true,
	"Answer": true, "AnswerCard": true, "Press": true,
	"SetModel": true, "SetEffort": true, "SetPreset": true, "SetUltracode": true,
}

// Open is what another Iridium asks a session of: the login shared with it (a role, a kind of
// agent behind it), the one to carry on (revive), what is set for it there.
type Open struct {
	Login  string `json:"login"`
	Resume string `json:"resume,omitempty"`
	// Only: Resume or nothing (ErrNotFound), never one made anew.
	Only   bool   `json:"only,omitempty"`
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
	// Channel, Nick: where it is a member there, as what (this Iridium's list of what it runs
	// for others).
	Channel string `json:"channel,omitempty"`
	Nick    string `json:"nick,omitempty"`
	// Cwd: the folder it is made in, there, within a folder of a group shared with this one
	// (PeerFolders); refused outside them. None: the one the login was shared with.
	Cwd string `json:"cwd,omitempty"`
}

// Peer is the other Iridium as this one serves it.
type Peer interface {
	// Owns: session id is one this Iridium runs for it.
	Owns(id string) bool
	// Open makes, or finds again, the session it asks for: its ID.
	Open(ctx context.Context, o Open) (string, error)
	// Close: it has done with session id.
	Close(ctx context.Context, id string) error
	// Choices: what a session of the login shared with it may be started with (its models,
	// efforts), asked before it is opened.
	Choices(ctx context.Context, login string) (api.AgentChoices, error)
	// From is where what it gives session id in call c comes from here (session.From): its
	// words are its own, whoever said them there; whose the call is there (c.Who) the login of it
	// they came by, its use counted to (docs/link.md "用量").
	From(id string, c session.Call) string
	// Ir names it as a session.Call's Ir: the link's ID here.
	Ir() string
	// Greeted: its hello, what it takes beyond the calls (Hello.Takes); Hello{} as it connects,
	// till it says (an Iridium before 0.2.111 never does).
	Greeted(h Hello)
	// Alias is the session here that id, as it names it, is: id, or, for one it named by an ID
	// of its own before 0.2.108, the one this Iridium made for it.
	Alias(id string) string
	// The files of the folders shared with it (PeerFolders).
	PeerFolders
}

// PeerCalls are the calls of Peer another Iridium may make, made by their names as those of
// Sessions are (none is written out here); every other is refused. Each checks at its entry what
// it is of: a session, run for that Iridium (Owns); a folder's file, in a shared group's folder
// (PeerFolders).
var PeerCalls = map[string]bool{
	"Open": true, "Close": true, "Choices": true,
	"Folders": true, "FolderList": true, "FolderStat": true, "FolderRead": true,
}

var (
	peerType     = reflect.TypeOf((*Peer)(nil)).Elem()
	sessionsType = reflect.TypeOf((*Sessions)(nil)).Elem()
	ctxType      = reflect.TypeOf((*context.Context)(nil)).Elem()
	errType      = reflect.TypeOf((*error)(nil)).Elem()
)

// Methods are the calls that cross: those of Sessions but Watch, which is the pushes, and those
// of Peer another Iridium may make (PeerCalls).
func Methods() []string {
	var out []string
	for i := range sessionsType.NumMethod() {
		if n := sessionsType.Method(i).Name; n != "Watch" {
			out = append(out, n)
		}
	}
	for i := range peerType.NumMethod() {
		if n := peerType.Method(i).Name; PeerCalls[n] {
			out = append(out, n)
		}
	}
	return out
}

// Feed is the notices of this Iridium's sessions, for each connection that watches some.
type Feed struct {
	mu   sync.Mutex
	n    int
	taps map[int]func(session.Notice)
}

// NewFeed is the notices of local's sessions.
func NewFeed(local Sessions) *Feed {
	f := &Feed{taps: map[int]func(session.Notice){}}
	local.Watch(func(n session.Notice) {
		f.mu.Lock()
		fs := make([]func(session.Notice), 0, len(f.taps))
		for _, t := range f.taps {
			fs = append(fs, t)
		}
		f.mu.Unlock()
		for _, t := range fs {
			t(n)
		}
	})
	return f
}

func (f *Feed) tap(t func(session.Notice)) (stop func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.n++
	n := f.n
	f.taps[n] = t
	return func() {
		f.mu.Lock()
		delete(f.taps, n)
		f.mu.Unlock()
	}
}

// Serve is A's side of the connection c to peer p till it or ctx ends: its calls answered by
// local, what happens in the sessions it watches told it (notices from feed; states and drafts
// from h, as A's own pages get them).
func Serve(ctx context.Context, c Conn, local Sessions, feed *Feed, h *hub.Hub, p Peer, version string, logf func(string, ...any)) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if err := c.Write(ctx, Msg{Hello: &Hello{Methods: Methods(), Version: version, Gives: []string{TakesIr}}}); err != nil {
		return err
	}
	p.Greeted(Hello{}) // till it says what it takes
	var mu sync.Mutex
	watched := map[string]string{} // here: as it names it
	stopTap := feed.tap(func(n session.Notice) {
		mu.Lock()
		as, w := watched[n.Session]
		mu.Unlock()
		if w && n.Kind != session.NoticeWriting && n.Kind != session.NoticeThinking { // as they come, they go as drafts
			n := n
			n.Session = as
			if err := c.Write(ctx, Msg{S: as, Notice: &n}); err != nil {
				cancel()
			}
		}
	})
	defer stopTap()
	var sub *hub.Sub
	defer func() {
		if sub != nil {
			sub.Close()
		}
	}()
	watch := func(ids []string) {
		var keys []string
		w := map[string]string{}
		for _, id := range ids {
			if here := p.Alias(id); p.Owns(here) {
				w[here] = id
				keys = append(keys, "session:"+here, "context:"+here)
			}
		}
		mu.Lock()
		watched = w
		mu.Unlock()
		if sub != nil {
			sub.Close()
		}
		sub = h.Subscribe(keys)
		s := sub
		as := func(here string) string {
			mu.Lock()
			defer mu.Unlock()
			return watched[here]
		}
		go func() {
			_ = s.Run(ctx, func(event string, data []byte) error {
				switch event {
				case "state":
					var st api.StateEvent
					if json.Unmarshal(data, &st) != nil {
						return nil
					}
					_, here, _ := strings.Cut(st.Key, ":")
					id := as(here)
					return c.Write(ctx, Msg{S: id, State: renamed(data, here, id)})
				case "draft":
					var d api.DraftEvent
					if json.Unmarshal(data, &d) != nil {
						return nil
					}
					d.Session = as(d.Session)
					return c.Write(ctx, Msg{S: d.Session, Draft: &d})
				}
				return nil
			}, func() error { return nil }, func() {})
		}()
	}
	for {
		m, err := c.Read(ctx)
		if err != nil {
			return err
		}
		switch {
		case m.Hello != nil:
			p.Greeted(*m.Hello)
		case m.Sub != nil:
			watch(*m.Sub)
		case m.M != "":
			go func() {
				r, err := answer(ctx, local, p, m)
				out := Msg{ID: m.ID, R: r}
				if err != nil {
					out = Msg{ID: m.ID, E: errOf(err)}
				}
				if err := c.Write(ctx, out); err != nil {
					logf("sessions: answering %s: %v", m.M, err)
				}
			}()
		}
	}
}

// answer is call m of p's, made of local if p may: a call of Peer's own (PeerCalls) by its name,
// each checking at its entry what it is of; else one of Sessions' (PeerMay) of a session run for
// p (Owns).
func answer(ctx context.Context, local Sessions, p Peer, m Msg) ([]json.RawMessage, error) {
	if PeerCalls[m.M] {
		return call(ctx, reflect.ValueOf(p), peerType, m.M, m.A)
	}
	if !PeerMay[m.M] {
		return nil, fmt.Errorf("%w: %s is not for another Iridium", session.ErrBadRequest, m.M)
	}
	id, err := sessionOf(m)
	if err != nil {
		return nil, err
	}
	here := p.Alias(id)
	if !p.Owns(here) {
		return nil, session.ErrNotFound // none of its: as if there were none
	}
	for i := range m.A {
		m.A[i] = renamed(m.A[i], id, here)
	}
	// What another Iridium sends: its words from it (From), its call of that Iridium (Ir), the
	// channel and message there as it says (an Iridium before 0.2.111 sends a bare from: none).
	if (m.M == "SendAs") && len(m.A) > 3 {
		var call session.Call
		_ = json.Unmarshal(m.A[3], &call)
		call.From, call.Ir = p.From(here, call), p.Ir()
		m.A[3], _ = json.Marshal(call)
	}
	r, err := Call(ctx, local, m.M, m.A)
	for i := range r {
		r[i] = renamed(r[i], here, id)
	}
	return r, err
}

// renamed is JSON b with session from named to (an ID is no other's: each of its places is it).
func renamed(b []byte, from, to string) []byte {
	if from == to || from == "" {
		return b
	}
	return bytes.ReplaceAll(b, []byte(from), []byte(to))
}

// sessionOf is the session call m is of: its first argument, or the one its card names.
func sessionOf(m Msg) (string, error) {
	if len(m.A) == 0 {
		return "", fmt.Errorf("%w: no session", session.ErrBadRequest)
	}
	if m.M == "AnswerCard" {
		var a api.CardAnswer
		if json.Unmarshal(m.A[0], &a) != nil {
			return "", fmt.Errorf("%w: no card", session.ErrBadRequest)
		}
		if id, ok := CardSession(a.Card); ok {
			return id, nil
		}
		return "", fmt.Errorf("%w: no card %q", session.ErrBadRequest, a.Card)
	}
	var id string
	if json.Unmarshal(m.A[0], &id) != nil {
		return "", fmt.Errorf("%w: no session", session.ErrBadRequest)
	}
	return id, nil
}

// CardSession is the session card is of ("ask:<session>:<request>").
func CardSession(card string) (string, bool) {
	rest, ok := strings.CutPrefix(card, "ask:")
	id, _, ok2 := strings.Cut(rest, ":")
	return id, ok && ok2 && id != ""
}

// Call makes call method of s with args (JSON, in order; its context, ctx): what it gave, all
// but its error, as JSON. Any method of Sessions, by its name: none is written out here.
func Call(ctx context.Context, s Sessions, method string, args []json.RawMessage) ([]json.RawMessage, error) {
	if method == "Watch" {
		return nil, fmt.Errorf("%w: no call %s", session.ErrBadRequest, method)
	}
	return call(ctx, reflect.ValueOf(s), sessionsType, method, args)
}

// call makes call method of v, a value of interface t, with args (JSON, in order; its context
// ctx): what it gave, all but its error, as JSON.
func call(ctx context.Context, v reflect.Value, t reflect.Type, method string, args []json.RawMessage) ([]json.RawMessage, error) {
	if _, ok := t.MethodByName(method); !ok {
		return nil, fmt.Errorf("%w: no call %s", session.ErrBadRequest, method)
	}
	fn := v.MethodByName(method)
	ft := fn.Type()
	in := make([]reflect.Value, 0, ft.NumIn())
	i := 0
	for k := range ft.NumIn() {
		pt := ft.In(k)
		if pt == ctxType {
			in = append(in, reflect.ValueOf(ctx))
			continue
		}
		v := reflect.New(pt)
		if i < len(args) {
			if err := json.Unmarshal(args[i], v.Interface()); err != nil {
				return nil, fmt.Errorf("%w: %s: argument %d: %v", session.ErrBadRequest, method, i, err)
			}
		} else if !(ft.IsVariadic() && k == ft.NumIn()-1) {
			return nil, fmt.Errorf("%w: %s takes more", session.ErrBadRequest, method)
		}
		in = append(in, v.Elem())
		i++
	}
	var out []reflect.Value
	if ft.IsVariadic() {
		out = fn.CallSlice(in)
	} else {
		out = fn.Call(in)
	}
	var r []json.RawMessage
	for j, o := range out {
		if ft.Out(j) == errType {
			if !o.IsNil() {
				return nil, o.Interface().(error)
			}
			continue
		}
		b, err := json.Marshal(o.Interface())
		if err != nil {
			return nil, err
		}
		r = append(r, b)
	}
	return r, nil
}

// missing are the methods of Sessions hello does not say it answers, sorted.
func missing(h Hello) []string {
	has := map[string]bool{}
	for _, m := range h.Methods {
		has[m] = true
	}
	var out []string
	for _, m := range Methods() {
		if !has[m] {
			out = append(out, m)
		}
	}
	sort.Strings(out)
	return out
}

var errClosed = errors.New("the connection ended")

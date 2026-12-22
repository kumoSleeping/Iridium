package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/sessions"
)

// Reconnect the channel to an executor fixture which either predates RevokeTurn
// or loses its connection after receiving the request, before the acknowledgement.
type turnConnection struct {
	hello       *sessions.Hello
	state       json.RawMessage
	replies     chan sessions.Msg
	ready, lost chan struct{}
}

func (c *turnConnection) Read(ctx context.Context) (sessions.Msg, error) {
	if h := c.hello; h != nil {
		c.hello = nil
		return sessions.Msg{Hello: h}, nil
	}
	select {
	case m := <-c.replies:
		return m, nil
	case <-c.lost:
		return sessions.Msg{}, io.EOF
	case <-ctx.Done():
		return sessions.Msg{}, ctx.Err()
	}
}
func (c *turnConnection) Ping(context.Context) error { return nil }
func (c *turnConnection) Write(_ context.Context, m sessions.Msg) error {
	if m.Hello != nil {
		close(c.ready)
	}
	if m.M == "State" {
		c.replies <- sessions.Msg{ID: m.ID, R: []json.RawMessage{c.state}}
	}
	if m.M == "RevokeTurn" {
		close(c.lost)
	}
	return nil
}

func TestTurnWithdrawalWithoutConfirmation(t *testing.T) {
	t.Parallel()
	rig := newRestartRig(t)
	a, stop := rig.up()
	r := newFarRigAt(t, a)
	b, id := r.b, r.far
	rm := b.s.far.Remote(a.s.self)
	b.speakTo(r.kumo, r.ch, id, "review BUSY")
	r.waitTurn()
	holder := b.s.personID(r.kumo)
	wantRunningHolders(t, b.watchTurn(id), holder)
	st, err := json.Marshal(rm.Last(id))
	if err != nil {
		t.Fatal(err)
	}
	stop()
	for _, mode := range []string{"older", "disconnect"} {
		t.Run(mode, func(t *testing.T) {
			h := &sessions.Hello{Node: rm.App, Wire: sessions.WireNow, Methods: []string{"State"}}
			if mode == "disconnect" {
				h.Methods = append(h.Methods, "RevokeTurn")
			}
			c := &turnConnection{hello: h, state: st, replies: make(chan sessions.Msg, 8), ready: make(chan struct{}), lost: make(chan struct{})}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			done := make(chan error, 1)
			go func() { done <- rm.Attach(ctx, c) }()
			defer func() { cancel(); <-done }()
			select {
			case <-c.ready:
			case <-ctx.Done():
				t.Fatal("no hello")
			}
			code := asWeb(b, r.kumo, http.MethodDelete, "/v1/internal/sessions/"+id+"/turn/permission", nil, nil)
			// Refused before it went out, or sent with no answer: it may have run there.
			if want := map[string]int{"older": 409, "disconnect": 504}[mode]; code != want {
				t.Fatalf("withdraw: status %d", code)
			}
			select {
			case <-c.lost:
				if mode != "disconnect" {
					t.Fatal("request sent to older peer")
				}
			default:
				if mode != "older" {
					t.Fatal("peer did not receive withdrawal")
				}
			}
			if ctx.Err() != nil {
				t.Fatal(ctx.Err())
			}
			checkRoster(t, b, id, holder)
		})
	}
}

func TestTurnDifferentRoles(t *testing.T) {
	t.Parallel()
	r := newFarRig(t)
	a, b, id := r.a, r.b, r.far
	link, _ := a.s.links.Of(b.s.self)
	first, second := b.s.personID(r.kumo), b.s.personID(r.other)
	a.want(200, "socket", "PUT", grantPath("link:"+link, second), api.MachineGrant{All: true}, nil)
	b.speakTo(r.kumo, r.ch, id, "review BUSY")
	r.waitTurn()
	states := b.watchTurn(id)
	wantRunningHolders(t, states, first)
	b.speakTo(r.other, r.ch, id, "also check this")
	wantRunningHolders(t, states, first, second)
	checkRoster(t, a, id, first)
	b.withdraw(r.kumo, id, true, false)
	wantRunningHolders(t, states, second)
	checkRoster(t, a, id)
	b.withdraw(r.other, id, true, true)
	wantRunningHolders(t, states)
	checkRoster(t, a, id)
}

// B must display a participant who holds a role only on A and let that person
// withdraw from B. Only then should both nodes show an empty roster.
func TestTurnHostedEmptyRoster(t *testing.T) {
	t.Parallel()
	r := newFarRig(t)
	a, b, id := r.a, r.b, r.far
	link, _ := a.s.links.Of(b.s.self)
	first, second := b.s.personID(r.kumo), b.s.personID(r.guest)
	a.want(200, "socket", "PUT", grantPath("link:"+link, second), api.MachineGrant{Admin: true, Bash: true}, nil)
	waitLinkGrant(t, b, r.guest, a.s.self)
	b.speakTo(r.kumo, r.ch, id, "review BUSY")
	r.waitTurn()
	states := b.watchTurn(id)
	wantRunningHolders(t, states, first)
	b.speakTo(r.guest, r.ch, id, "also check this")
	wantRunningHolders(t, states, first, second)
	checkRoster(t, a, id, first, second)
	b.withdraw(r.kumo, id, true, false)
	wantRunningHolders(t, states, second)
	checkRoster(t, a, id, second)
	a.turnFiles(id, 200)
	if err := b.s.checkMachine(caller{Identity: b.s.webWho(r.kumo, ""), agent: true, session: id}, "host"); err == nil {
		t.Fatal("B unexpectedly allowed host access when only a B-restricted holder remained")
	}
	b.withdraw(r.guest, id, true, true)
	wantRunningHolders(t, states)
	checkRoster(t, a, id)
	a.turnFiles(id, 403)
}

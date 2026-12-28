package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/config"
	"github.com/kumoSleeping/iridium/internal/fault"
	"github.com/kumoSleeping/iridium/internal/remote"
	"github.com/kumoSleeping/iridium/internal/remote/wire"
)

// The same connection must survive a failed removal so that a person can
// retry it. A transport success without positive confirmation is not enough.
func TestRemoveLiteBash(t *testing.T) {
	t.Parallel()
	hub := &remote.Hub{}
	l := startWith(t, func(s *Server, _ config.Config, _ string) { s.Remote = hub; s.WatchMachines() })
	box, err := l.s.pairAllowed(api.Need{Name: "lite", Pair: &api.PairRequest{
		Type: api.TypeComputer, OS: "linux", Program: "ir-script 1",
	}}, l.s.meID())
	if err != nil {
		t.Fatal(err)
	}
	path := "/v1/internal/apps/" + box.app.ID
	kept := func(kind *fault.Kind) {
		t.Helper()
		var got api.Error
		l.want(kind.Status, "web", http.MethodDelete, path, nil, &got)
		if _, ok := l.s.gate().ByToken(box.token); !ok || got.Code != kind.Code {
			t.Fatalf("expected %s and a retained connection, got %q / present=%v", kind.Code, got.Code, ok)
		}
	}
	kept(fault.Offline)

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	var confirm atomic.Bool
	connect := func(caps []string, temporary bool) *wire.Conn {
		t.Helper()
		ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(l.base, "http")+"/v1/internal/exec",
			&websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + box.token}}})
		if err != nil {
			t.Fatal(err)
		}
		conn := wire.NewConn(ws)
		t.Cleanup(conn.Close)
		conn.OnRequest = func(_ context.Context, method string, _ json.RawMessage) (any, error) {
			if method != wire.CapUnregister {
				return nil, &wire.Error{Code: wire.CodeUnsupported}
			}
			if !confirm.Load() {
				return struct{}{}, nil
			}
			return map[string]bool{"unregistered": true}, nil
		}
		go conn.Run(ctx)
		if err := conn.Call(ctx, "hello", wire.Hello{Protocol: wire.Protocol, OS: "linux", Sep: "/", Program: "ir-script 1", Caps: caps, NoService: temporary}, nil); err != nil {
			t.Fatal(err)
		}
		return conn
	}
	connect(nil, false)
	kept(fault.UnregisterUnsupported)
	connect([]string{wire.CapUnregister}, false)
	kept(fault.UnregisterFailed)
	confirm.Store(true)
	l.want(http.StatusOK, "web", http.MethodDelete, path, nil, nil)
	if _, ok := l.s.gate().ByToken(box.token); ok {
		t.Fatal("confirmed removal left an active registration")
	}

	// A foreground-only connection that already confirmed no startup task
	// can still be removed after the user closes their terminal.
	box, err = l.s.pairAllowed(api.Need{Name: "temp", Pair: &api.PairRequest{
		Type: api.TypeComputer, OS: "linux", Program: "ir-script 1",
	}}, l.s.meID())
	if err != nil {
		t.Fatal(err)
	}
	changes := make(chan bool, 2)
	hub.OnChanged(func(id string) {
		if id == box.app.ID {
			_, online := hub.Machine(id).Hello()
			changes <- online
		}
	})
	wait := func(want bool) {
		t.Helper()
		select {
		case online := <-changes:
			if online != want {
				t.Fatalf("connected=%v, want %v", online, want)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	tmp := connect([]string{wire.CapUnregister}, true)
	wait(true)
	tmp.Close()
	wait(false)
	l.want(http.StatusOK, "web", http.MethodDelete, "/v1/internal/apps/"+box.app.ID, nil, nil)
}

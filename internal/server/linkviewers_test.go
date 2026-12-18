package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/gate"
	"github.com/kumoSleeping/iridium/internal/satori"
)

func TestLinkViewers(t *testing.T) {
	t.Parallel()
	a, b := start(t), start(t)
	node, room, _ := remoteRoom(t, a, b)
	// Both logins have the same name and picture on different nodes.
	for _, l := range []*live{a, b} {
		if _, err := l.s.gate().UpdateProfile(l.s.meID(), gate.Profile{Avatar: testPNG(t)}); err != nil {
			t.Fatal(err)
		}
	}
	watch := func(t *testing.T, l *live, ch string) <-chan satori.State {
		return watchStates(t, l.base, http.Header{"Cookie": {pageCookie(l.s)}}, "viewers:"+ch)
	}
	want := func(t *testing.T, states <-chan satori.State, ch string, n int) []api.Viewer {
		t.Helper()
		var ev struct {
			Key, Ignored string
			Value        []api.Viewer
		}
		for deadline := time.After(5 * time.Second); ; {
			select {
			case st, ok := <-states:
				if !ok || json.Unmarshal(st.Data, &ev) != nil || ev.Ignored != "" || ev.Key != "viewers:"+ch {
					t.Fatalf("unexpected state: %s", st.Data)
				}
				if len(ev.Value) == n {
					return ev.Value
				}
			case <-deadline:
				t.Fatalf("want %d viewers on %s, last: %+v", n, ch, ev)
			}
		}
	}
	local := watch(t, a, room)
	me := want(t, local, room, 1)[0].Member
	t.Run("linked page", func(t *testing.T) {
		far := node + "/" + room
		remote := watch(t, b, far)
		there := want(t, remote, far, 2)
		here := want(t, local, room, 2)
		if here[0].Member != me || here[1].Member != b.s.personID(b.s.meID()) || there[0].Member != me || there[1].Member != here[1].Member {
			t.Fatalf("viewer identities: here %+v, there %+v", here, there)
		}
		// By their own name, not their node's (every one of otae's was "otae", kumo 2026-12-18).
		if mine, _ := b.s.gate().Endpoint(b.s.meID()); here[1].Name != mine.Name {
			t.Fatalf("viewer name: %q, want %q", here[1].Name, mine.Name)
		}
		if here[1].Avatar == "" || !strings.HasPrefix(there[0].Avatar, "/v1/internal/nodes/") || b.do("web", "GET", there[0].Avatar, nil, nil) != 200 {
			t.Fatalf("viewer avatars: here %+v, there %+v", here, there)
		}
	})
	if got := want(t, local, room, 1)[0].Member; got != me {
		t.Fatalf("remaining viewer: %s", got)
	}
}

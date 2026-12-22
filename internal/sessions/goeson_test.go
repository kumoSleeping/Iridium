package sessions

import (
	"encoding/json"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
)

// A session's work going on past its turn, across a lost connection: not said while it is lost,
// said again once that Iridium is back with the record and the process as they were, and no more
// where a turn ran or the process changed unheard. That Iridium's own word, of a channel of its
// own, is left as it is.
func TestGoesOnAcrossReconnect(t *testing.T) {
	state := func(end int64, proc int) api.SessionState {
		return api.SessionState{Session: api.Session{ID: "s1", Status: api.StatusIdle, Live: true}, End: end, Proc: proc}
	}
	for _, tc := range []struct {
		name string
		back []api.SessionState // what that Iridium says once back, in order
		lit  []bool             // after each
	}{
		{"as it was", []api.SessionState{state(10, 1)}, []bool{true}},
		{"its record read again", []api.SessionState{state(0, 1), state(4, 1), state(10, 1)}, []bool{false, false, true}},
		{"a turn ran", []api.SessionState{state(20, 1), state(20, 1)}, []bool{false, false}},
		{"another process", []api.SessionState{state(10, 2)}, []bool{false}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := NewRemote("peer")
				told := 0
				r.OnGoesOn = func(string) { told++ }
				push := func(a *pipe, st api.SessionState) {
					v, _ := json.Marshal(st)
					b, _ := json.Marshal(api.StateEvent{Key: "session:s1", Value: json.RawMessage(v)})
					a.out <- Msg{S: "s1", State: b}
					synctest.Wait()
				}
				lit := func(when string, want bool) {
					t.Helper()
					if st := r.Last("s1"); st.Background != want || (st.WorkChannel == "c1") != want {
						t.Fatalf("%s: background=%t in %q, want %t", when, st.Background, st.WorkChannel, want)
					}
				}
				r.Follow([]string{"s1"})
				a := attachStatePeer(t, r)
				push(a, state(10, 1))
				r.GoesOn("s1", "c1")
				r.GoesOn("s1", "c1")
				if told != 1 {
					t.Fatalf("told %d times, want once", told)
				}
				lit("said", true)
				close(a.deaf)
				time.Sleep(PingEvery + 2*PongWait)
				lit("lost", false)
				a = attachStatePeer(t, r)
				for i, st := range tc.back {
					push(a, st)
					lit(tc.name, tc.lit[i])
				}
				r.GoesOn("s1", "")
				own := state(30, 1)
				own.Background, own.WorkChannel = true, "theirs"
				push(a, own)
				if st := r.Last("s1"); !st.Background || st.WorkChannel != "theirs" {
					t.Fatalf("its own word: %+v", st.Session)
				}
			})
		})
	}
}

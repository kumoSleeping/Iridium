package agy

import (
	"testing"

	"github.com/kumoSleeping/iridium/internal/agent"
)

// The turn's prompt answered with an error (an API's): the turn ends, told failed before it.
func TestTurnFailed(t *testing.T) {
	r := newRig(t)
	r.open("auto")
	r.take()
	send(t, r.d, "in-1", "hi")
	r.next("session/prompt")
	r.feed(
		upd(`{"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":"Let me"}}`),
		`{"jsonrpc":"2.0","error":{"code":-32603,"message":"RESOURCE_EXHAUSTED: quota"},"id":"in-1"}`,
	)
	evs := r.take()
	f, e := -1, -1
	for i, ev := range evs {
		switch v := ev.(type) {
		case agent.TurnFailed:
			if v.Why != "RESOURCE_EXHAUSTED: quota" {
				t.Errorf("why %q", v.Why)
			}
			f = i
		case agent.TurnEnd:
			e = i
		}
	}
	if f < 0 || e < 0 || f > e {
		t.Errorf("failed at %d, end at %d: %#v", f, e, evs)
	}
}

// Live #1379: agy emits fatal executor/retry-exhaustion errors as plain assistant text and ends
// the prompt with end_turn. Keep the text visible and report TurnFailed before TurnEnd.
func TestExecutorErrorTextReportedAsTurnFailed(t *testing.T) {
	r := newRig(t)
	r.open("auto")
	r.take()
	send(t, r.d, "in-1", "draw layer 4")
	r.next("session/prompt")
	errText := "\n⚠ agent executor error: generating and executing: A response attempt was discarded due to a generation error\nOutput retries exhausted after 4 attempts\n"
	r.feed(
		upd(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Working on near.jpg"}}`),
		upd(`{"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":"Checking image"}}`),
		upd(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":`+jsonString(errText)+`}}`),
		`{"jsonrpc":"2.0","result":{"stopReason":"end_turn"},"id":"in-1"}`,
	)
	evs := r.take()
	m, f, e := -1, -1, -1
	for i, ev := range evs {
		switch v := ev.(type) {
		case agent.MessageDone:
			if v.Text == errText {
				m = i
			}
		case agent.TurnFailed:
			want := "agent executor error: generating and executing: A response attempt was discarded due to a generation error\nOutput retries exhausted after 4 attempts"
			if v.Why != want {
				t.Errorf("why = %q, want %q", v.Why, want)
			}
			f = i
		case agent.TurnEnd:
			e = i
		}
	}
	if m < 0 || f < 0 || e < 0 || !(m < f && f < e) {
		t.Fatalf("message=%d failed=%d end=%d: %#v", m, f, e, evs)
	}
}

func TestExecutorErrorTextGuards(t *testing.T) {
	cases := []struct {
		name     string
		openCode bool
		loading  bool
		updates  []string
		resp     string
		wantFail string
		wantCnt  int
	}{
		{
			name: "quoted in prose is ignored",
			updates: []string{
				upd(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Saw:\n⚠ agent executor error: boom"}}`),
			},
			resp: `{"jsonrpc":"2.0","result":{"stopReason":"end_turn"},"id":"in-1"}`,
		},
		{
			name: "recovered by later non-empty text",
			updates: []string{
				upd(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"\n⚠ agent executor error: transient\n"}}`),
				upd(`{"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":"retrying"}}`),
				upd(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Recovered"}}`),
			},
			resp: `{"jsonrpc":"2.0","result":{"stopReason":"end_turn"},"id":"in-1"}`,
		},
		{
			name: "cancelled stop reason is ignored",
			updates: []string{
				upd(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"\n⚠ agent executor error: aborted\n"}}`),
			},
			resp: `{"jsonrpc":"2.0","result":{"stopReason":"cancelled"},"id":"in-1"}`,
		},
		{
			name:     "opencode does not use agy executor error matching",
			openCode: true,
			updates: []string{
				upd(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"\n⚠ agent executor error: nope\n"}}`),
			},
			resp: `{"jsonrpc":"2.0","result":{"stopReason":"end_turn"},"id":"in-1"}`,
		},
		{
			name:    "replay loading does not emit TurnFailed",
			loading: true,
			updates: []string{
				upd(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"\n⚠ agent executor error: old\n"}}`),
			},
			resp: `{"jsonrpc":"2.0","result":{"stopReason":"end_turn"},"id":"in-1"}`,
		},
		{
			name: "json-rpc error wins without duplicate TurnFailed",
			updates: []string{
				upd(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"\n⚠ agent executor error: text err\n"}}`),
			},
			resp:     `{"jsonrpc":"2.0","error":{"code":-32603,"message":"rpc boom"},"id":"in-1"}`,
			wantFail: "rpc boom",
			wantCnt:  1,
		},
		{
			name: "trailing whitespace chunk does not clear executor error",
			updates: []string{
				upd(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"\n⚠ agent executor error: fatal\n"}}`),
				upd(`{"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":"done"}}`),
				upd(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"  \n "}}`),
			},
			resp:     `{"jsonrpc":"2.0","result":{"stopReason":"end_turn"},"id":"in-1"}`,
			wantFail: "agent executor error: fatal",
			wantCnt:  1,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			r.open("auto")
			r.take()
			r.d.openCode = tc.openCode
			send(t, r.d, "in-1", "hi")
			r.next("session/prompt")
			if tc.loading {
				r.d.loading = true
				for _, u := range tc.updates {
					r.d.Feed([]byte(u), true)
				}
				r.d.Feed([]byte(tc.resp), true)
				r.d.loading = false
			} else {
				r.feed(append(tc.updates, tc.resp)...)
			}
			var fails []agent.TurnFailed
			for _, ev := range r.take() {
				if f, ok := ev.(agent.TurnFailed); ok {
					fails = append(fails, f)
				}
			}
			if len(fails) != tc.wantCnt {
				t.Fatalf("got %d TurnFailed events (%+v), want %d", len(fails), fails, tc.wantCnt)
			}
			if tc.wantCnt > 0 && fails[0].Why != tc.wantFail {
				t.Fatalf("why = %q, want %q", fails[0].Why, tc.wantFail)
			}
		})
	}
}

func jsonString(s string) string {
	b := make([]byte, 0, len(s)+2)
	b = append(b, '"')
	for _, r := range s {
		switch r {
		case '\\':
			b = append(b, '\\', '\\')
		case '"':
			b = append(b, '\\', '"')
		case '\n':
			b = append(b, '\\', 'n')
		case '\r':
			b = append(b, '\\', 'r')
		case '\t':
			b = append(b, '\\', 't')
		default:
			b = append(b, string(r)...)
		}
	}
	b = append(b, '"')
	return string(b)
}

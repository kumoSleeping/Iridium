package satori

import (
	"strconv"
	"strings"
	"testing"

	"github.com/kumoSleeping/iridium/internal/channel"
)

// A guest is told the agent thinks and since when, not what it thinks: neither live nor as it reads.
func TestThoughtNotForGuests(t *testing.T) {
	r := newRig(t)
	r.called("s1", "c1", 0)
	w := r.dial(nil)
	w.send(OpIdentify, Identify{Token: "ir_good", Live: true})
	w.want(OpReady, nil)
	m, err := r.s.log.BeginWork("c1", "s1", channel.Work{Running: true, At: 1, Thinking: 1, Thought: "Reading the files."})
	if err != nil || m.Seq == 0 {
		t.Fatalf("begin: %v %+v", err, m)
	}
	r.s.Live("message-created", m, false, "")
	// each login's (u1's, then u2's, the guest's) event of it
	var u1, u2 Event
	for u1.Message == nil || u2.Message == nil {
		var ev Event
		w.want(OpEvent, &ev)
		if ev.Message == nil || ev.Message.ID != strconv.FormatInt(m.Seq, 10) {
			continue
		}
		if ev.Login.User.ID == "u1" {
			u1 = ev
		} else {
			u2 = ev
		}
	}
	if !strings.Contains(u1.Message.Content, `thought="Reading the files."`) {
		t.Fatalf("not a guest: %+v", u1.Message)
	}
	if !strings.Contains(u2.Message.Content, `thinking="1"`) || strings.Contains(u2.Message.Content, "thought=") {
		t.Fatalf("a guest, live: %+v", u2.Message)
	}
	var got Message
	if status, e := r.as("u2", "message.get", map[string]any{"channel_id": "c1", "message_id": u2.Message.ID}, &got); status != 200 {
		t.Fatalf("message.get: %d %+v", status, e)
	}
	if !strings.Contains(got.Content, `thinking="1"`) || strings.Contains(got.Content, "thought=") {
		t.Fatalf("a guest, read: %q", got.Content)
	}
	if r.as("u1", "message.get", map[string]any{"channel_id": "c1", "message_id": u1.Message.ID}, &got); !strings.Contains(got.Content, `thought="Reading the files."`) {
		t.Fatalf("not a guest, read: %q", got.Content)
	}
}

package session

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/ctx/assemble"
	"github.com/kumoSleeping/iridium/internal/hold"
	"github.com/kumoSleeping/iridium/internal/testagent"
	"github.com/kumoSleeping/iridium/internal/transcript"
)

// agy keeps no record Iridium can read: Iridium keeps it, from the driver, in the session's hold
// directory. A stop and a new message resume agy's session (no second one opened); a new daemon
// taken up writes nothing twice. Not in parallel: its daemon restart beside the others' turns
// made their timing flaky.
func TestAgyRecord(t *testing.T) {
	t.Run("echo", func(t *testing.T) { agyRecord(t) })
	// agy 1.5.10 says no prompt back: the record has it as it went out, after a restart too.
	t.Run("no echo", func(t *testing.T) {
		t.Setenv(testagent.AgyNoEcho, "1")
		agyRecord(t)
	})
}

func agyRecord(t *testing.T) {
	r := newRig(t, nil)
	id, err := r.m.Create(context.Background(), api.NewSession{Agent: api.AgentAgy, Cwd: r.cwd, Text: "hello"}, "网页")
	if err != nil {
		t.Fatal(err)
	}
	s := r.waitState(id, "the reply", func(s *api.SessionState) bool {
		return s.Status == api.StatusIdle && s.Last != nil && s.Last.Text == "ok"
	})
	if !s.Live || s.Model != "fake-flash" || s.Mode != "auto" || s.Title != "hello" {
		t.Errorf("state: %+v", s)
	}
	b := r.messages(id)
	if len(b) != 2 || b[0].Kind != api.BlockKindUser || b[0].Text != "hello" || b[0].From != "网页" || b[1].Text != "ok" {
		t.Fatalf("blocks: %+v", b)
	}
	dir := filepath.Join(r.cfg.StatePath(), "hold", id)
	if _, err := os.Stat(filepath.Join(dir, transcript.OwnFile)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the usage row", func() bool { u, _ := r.store.UsageSince(0); return len(u) == 1 })

	if err := r.m.Stop(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	r.waitState(id, "the stop", func(s *api.SessionState) bool { return !s.Live })
	if _, err := r.m.Send(context.Background(), id, "two", "网页"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the second reply", func() bool { return len(r.messages(id)) >= 4 })
	in, _ := os.ReadFile(filepath.Join(dir, hold.FileInLog))
	if n := strings.Count(string(in), `"method":"session/new"`); n != 1 || !strings.Contains(string(in), `"method":"session/resume"`) {
		t.Errorf("session/new %d times; in.log %s", n, in)
	}
	if b := r.messages(id); len(b) != 4 {
		out, _ := os.ReadFile(filepath.Join(dir, hold.FileOutLog))
		rec, _ := os.ReadFile(filepath.Join(dir, transcript.OwnFile))
		t.Fatalf("blocks after resume: %+v\nin %s\nout %s\nrecord %s", b, in, out, rec)
	}

	r.again() // the daemon goes; the holder and agy stay
	r.waitState(id, "the session taken up", func(s *api.SessionState) bool { return s.Live && s.Model == "fake-flash" })
	if _, err := r.m.Send(context.Background(), id, "three", "网页"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the third reply", func() bool { return len(r.messages(id)) >= 6 })
	r.usageOf(3) // its turn over: nothing more is written
	if b := r.messages(id); len(b) != 6 || b[4].Text != "three" {
		t.Errorf("blocks after the restart: %+v", b)
	}
}

// Live 2026-12-23: the daemon was updated in the second agy was started; agy's answer to session/new
// came to no one, and every message after failed with "agy: no session open". A process taken up
// before its session opened is started again, in the model, level and mode asked.
func TestAgyTakenUpOpening(t *testing.T) {
	t.Setenv(testagent.AgySlowOpen, "1m") // not open however late the daemon goes
	r := newRig(t, nil)
	id, err := r.m.Create(context.Background(), api.NewSession{Agent: api.AgentAgy, Cwd: r.cwd, Mode: "default"}, "网页")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(r.cfg.StatePath(), "hold", id)
	asked := func() int {
		in, _ := os.ReadFile(filepath.Join(dir, hold.FileInLog))
		return strings.Count(string(in), `"method":"session/new"`)
	}
	waitFor(t, "session/new asked", func() bool { return asked() == 1 })
	t.Setenv(testagent.AgySlowOpen, "")
	r.again()
	if _, err := r.m.Send(context.Background(), id, "hello", "网页"); err != nil {
		t.Fatal(err)
	}
	s := r.waitState(id, "the reply", func(s *api.SessionState) bool {
		return s.Status == api.StatusIdle && s.Last != nil && s.Last.Text == "ok"
	})
	if s.Mode != "default" || asked() != 2 {
		t.Errorf("mode %q, session/new %d times", s.Mode, asked())
	}
	// Opened: the next daemon takes the same process up, and leaves it be.
	r.again()
	if _, err := r.m.Send(context.Background(), id, "two", "网页"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the second reply", func() bool { return len(r.messages(id)) >= 4 })
	if s, _ := r.m.State(id); s.Proc != 2 {
		t.Errorf("process %d after the second restart, want 2", s.Proc)
	}
}

// Live 2026-11-26: a message sent while agy writes a code block has the running prompt answered
// at once, the block still being written. The record keeps the message whole (not cut inside a
// word and its fence) and has the new one after it, where the model's next step begins; the
// user's block is told recorded (NoticeUserRecorded) only then, so a channel splits there.
func TestAgyJoinedMidMessage(t *testing.T) {
	t.Setenv(testagent.AgyNoEcho, "1")
	r := newRig(t, nil)
	var mu sync.Mutex
	var notes []Notice
	r.m.Watch(func(n Notice) {
		mu.Lock()
		notes = append(notes, n)
		mu.Unlock()
	})
	id, err := r.m.Create(context.Background(), api.NewSession{Agent: api.AgentAgy, Cwd: r.cwd, Text: testagent.AgySteer + " write it"}, "网页")
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the block's start", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return slices.ContainsFunc(notes, func(n Notice) bool { return n.Kind == NoticeWriting })
	})
	if _, _, err := r.m.SendWith(context.Background(), id, "@Neon also check", "网页", true); err != nil {
		t.Fatal(err)
	}
	r.waitState(id, "the reply", func(s *api.SessionState) bool {
		return s.Status == api.StatusIdle && s.Last != nil && s.Last.Text == "ok"
	})
	var got []string
	for _, b := range r.messages(id) {
		if b.Kind == api.BlockKindUser || b.Kind == api.BlockKindAssistant {
			got = append(got, string(b.Kind)+":"+b.Text)
		}
	}
	want := []string{"user:" + testagent.AgySteer + " write it", "assistant:Here:\n```go\nfunc main() {}\n```", "user:@Neon also check", "assistant:ok"}
	if !slices.Equal(got, want) {
		t.Fatalf("blocks %q, want %q", got, want)
	}
	mu.Lock()
	defer mu.Unlock()
	var seq []string
	for _, n := range notes {
		if n.Session == id && (n.Kind == NoticeUserRecorded || n.Kind == NoticeMessage) {
			seq = append(seq, string(n.Kind)+":"+n.Text)
		}
	}
	// The second user block is told recorded after the whole message, never between its halves.
	if len(seq) < 3 || seq[len(seq)-3] != string(NoticeMessage)+":Here:\n```go\nfunc main() {}\n```" || !strings.HasPrefix(seq[len(seq)-2], string(NoticeUserRecorded)+":") {
		t.Fatalf("notices %q", seq)
	}
}

// What Iridium itself puts into a running turn (SendIfRunning: tool images, notes) is not told as a
// user's message (NoticeUserRecorded), so the channel's live work carrier is not split into a new
// message on every screenshot. What a person says next is, whether Iridium keeps the record (agy)
// or reads the agent's own (Claude).
func TestSendIfRunningSuppressesUserRecorded(t *testing.T) {
	hint := assemble.Of(assemble.IridiumPart(assemble.Iridium{Events: []string{"auto-denied hint"}}))
	begin := func(t *testing.T, agent api.Agent, text string) (r *rig, before *api.SessionState, recorded func() []string) {
		r = newRig(t, nil)
		var mu sync.Mutex
		var told []string
		r.m.Watch(func(n Notice) {
			if n.Kind == NoticeUserRecorded {
				mu.Lock()
				defer mu.Unlock()
				told = append(told, n.Text)
			}
		})
		id, err := r.m.Create(context.Background(), api.NewSession{Agent: agent, Cwd: r.cwd, Text: text}, "网页")
		if err != nil {
			t.Fatal(err)
		}
		// Its turn runs, and its message is in the record.
		before = r.waitState(id, "the turn", func(s *api.SessionState) bool { return s.Status == api.StatusRunning && s.Last != nil })
		if ok, err := r.m.SendIfRunning(context.Background(), id, "", hint); err != nil || !ok {
			t.Fatalf("SendIfRunning = (%v, %v), want (true, nil)", ok, err)
		}
		return r, before, func() []string {
			mu.Lock()
			defer mu.Unlock()
			return slices.Clone(told)
		}
	}

	t.Run("agy", func(t *testing.T) {
		t.Setenv(testagent.AgyNoEcho, "1")
		r, before, recorded := begin(t, api.AgentAgy, testagent.AgySteer+" write it")
		id := before.ID
		r.waitState(id, "the hint answered", func(s *api.SessionState) bool {
			return s.Status == api.StatusIdle && s.Last != nil && s.Last.Text == "ok"
		})
		next, err := r.m.Send(context.Background(), id, "real follow-up", "网页")
		if err != nil {
			t.Fatal(err)
		}
		waitFor(t, "the next message told", func() bool { return slices.Contains(recorded(), next) })
		if got := recorded(); len(got) != 2 {
			t.Fatalf("told as a user's: %q, want the first message and %s", got, next)
		}
	})

	t.Run("claude", func(t *testing.T) {
		r, before, recorded := begin(t, api.AgentClaude, filepath.Join(t.TempDir(), "never")+" UNTIL")
		id := before.ID
		r.waitState(id, "the hint in the record", func(s *api.SessionState) bool { return s.End > before.End })
		next, _, err := r.m.SendWith(context.Background(), id, "real follow-up", "网页", true)
		if err != nil {
			t.Fatal(err)
		}
		waitFor(t, "the next message told", func() bool { return slices.Contains(recorded(), next) })
		if got := recorded(); !slices.Equal(got, []string{next}) {
			t.Fatalf("told as a user's: %q, want only %s", got, next)
		}
	})
}

// OwnRecord (agy) attaches exact [Before, After) byte offsets of the assistant line onto
// NoticeMessage, while file-tailed tailMessageBounds returns (0, 0) when text and a tool call
// share a single transcript line.
func TestMessageNoticeBounds(t *testing.T) {
	r := newRig(t, nil)
	var mu sync.Mutex
	var msgs []Notice
	r.m.Watch(func(n Notice) {
		if n.Kind == NoticeMessage {
			mu.Lock()
			msgs = append(msgs, n)
			mu.Unlock()
		}
	})
	id, err := r.m.Create(context.Background(), api.NewSession{Agent: api.AgentAgy, Cwd: r.cwd, Text: "hello"}, "网页")
	if err != nil {
		t.Fatal(err)
	}
	r.waitState(id, "reply", func(s *api.SessionState) bool {
		return s.Status == api.StatusIdle && s.Last != nil && s.Last.Text == "ok"
	})
	mu.Lock()
	got := append([]Notice(nil), msgs...)
	mu.Unlock()
	if len(got) == 0 {
		t.Fatal("no NoticeMessage observed")
	}
	m := got[len(got)-1]
	if m.Before < 0 || m.After <= m.Before {
		t.Fatalf("NoticeMessage bounds = [%d, %d), want valid range", m.Before, m.After)
	}
	raw, err := os.ReadFile(filepath.Join(r.cfg.StatePath(), "hold", id, transcript.OwnFile))
	if err != nil {
		t.Fatal(err)
	}
	if int(m.After) > len(raw) {
		t.Fatalf("After %d > record size %d", m.After, len(raw))
	}
	line := string(raw[m.Before:m.After])
	if !strings.Contains(line, `"kind":"assistant"`) || !strings.Contains(line, `"text":"ok"`) {
		t.Fatalf("record[%d:%d] = %q, want assistant line", m.Before, m.After, line)
	}

	// File-tailed transcript where assistant text and tool_use share one JSONL line must return (0, 0).
	p := filepath.Join(t.TempDir(), "claude.jsonl")
	sameLine := `{"type":"assistant","timestamp":"2026-12-30T00:00:00Z","message":{"role":"assistant","content":[{"type":"text","text":"Checking now."},{"type":"tool_use","id":"t1","name":"Read","input":{"file_path":"/tmp/a.png"}}]}}` + "\n"
	if err := os.WriteFile(p, []byte(sameLine), 0o600); err != nil {
		t.Fatal(err)
	}
	f := transcript.Open(p, nil)
	h := &Hosted{file: f}
	if b, a := h.tailMessageBounds("Checking now."); b != 0 || a != 0 {
		t.Fatalf("same-line text+tool bounds = [%d, %d), want (0, 0)", b, a)
	}

	// Identical assistant text in a later turn before it flushes must not match the earlier turn's block.
	p2 := filepath.Join(t.TempDir(), "claude-repeat.jsonl")
	u1 := `{"type":"user","timestamp":"2026-12-30T00:00:00Z","message":{"role":"user","content":"first"}}` + "\n"
	a1 := `{"type":"assistant","timestamp":"2026-12-30T00:00:01Z","message":{"role":"assistant","content":[{"type":"text","text":"Done."}]}}` + "\n"
	u2 := `{"type":"user","timestamp":"2026-12-30T00:00:02Z","message":{"role":"user","content":"second"}}` + "\n"
	a2 := `{"type":"assistant","timestamp":"2026-12-30T00:00:03Z","message":{"role":"assistant","content":[{"type":"text","text":"Done."}]}}` + "\n"
	if err := os.WriteFile(p2, []byte(u1+a1+u2), 0o600); err != nil {
		t.Fatal(err)
	}
	f2 := transcript.Open(p2, nil)
	h2 := &Hosted{file: f2}
	if b, a := h2.tailMessageBounds("Done."); b != 0 || a != 0 {
		t.Fatalf("unflushed second-turn identical text matched prior turn: [%d, %d), want (0, 0)", b, a)
	}
	// Even without an intervening user block, a recorded turn floor blocks matching the prior turn.
	p3 := filepath.Join(t.TempDir(), "claude-floor.jsonl")
	if err := os.WriteFile(p3, []byte(u1+a1), 0o600); err != nil {
		t.Fatal(err)
	}
	h3 := &Hosted{file: transcript.Open(p3, nil), hasTurnFloor: true, turnFloor: int64(len(u1 + a1))}
	if b, a := h3.tailMessageBounds("Done."); b != 0 || a != 0 {
		t.Fatalf("turnFloor failed to exclude prior turn: [%d, %d), want (0, 0)", b, a)
	}
	// Once turn 2's "Done." flushes, tailMessageBounds returns its exact new offsets.
	if err := os.WriteFile(p2, []byte(u1+a1+u2+a2), 0o600); err != nil {
		t.Fatal(err)
	}
	wantBefore, wantAfter := int64(len(u1+a1+u2)), int64(len(u1+a1+u2+a2))
	if b, a := h2.tailMessageBounds("Done."); b != wantBefore || a != wantAfter {
		t.Fatalf("flushed second-turn bounds = [%d, %d), want [%d, %d)", b, a, wantBefore, wantAfter)
	}
}

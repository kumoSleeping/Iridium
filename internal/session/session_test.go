package session

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/config"
	"github.com/kumoSleeping/iridium/internal/harness"
	hdsh "github.com/kumoSleeping/iridium/internal/harness/dsh"
	"github.com/kumoSleeping/iridium/internal/hold"
	"github.com/kumoSleeping/iridium/internal/hub"
	"github.com/kumoSleeping/iridium/internal/platform"
	"github.com/kumoSleeping/iridium/internal/remote"
	"github.com/kumoSleeping/iridium/internal/store"
	"github.com/kumoSleeping/iridium/internal/testagent"
)

// The test binary is also the holder and, through a link named claude, a fake Claude.
func TestMain(m *testing.M) {
	if code, ok := testagent.Main(); ok {
		os.Exit(code)
	}
	os.Exit(m.Run())
}

type rig struct {
	t     *testing.T
	m     *Manager
	hub   *hub.Hub
	store *store.Store
	cfg   config.Config
	l     *platform.Direct
	cwd   string
}

func newRig(t *testing.T, edit func(*config.Config, *Options)) *rig {
	t.Helper()
	root := t.TempDir()
	bin := filepath.Join(root, "bin")
	os.MkdirAll(bin, 0o700)
	cfg := config.Default()
	cfg.StateDir = filepath.Join(root, "state")
	cfg.ClaudeHome = filepath.Join(root, "claude")
	cfg.Programs = testagent.Programs(t, bin)
	cfg.StopGrace = config.Duration(time.Second)
	os.MkdirAll(cfg.StateDir, 0o700)
	st, err := store.Open(filepath.Join(cfg.StateDir, "iridium.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	r := &rig{t: t, store: st, cfg: cfg, l: &platform.Direct{}, cwd: filepath.Join(root, "work")}
	os.MkdirAll(r.cwd, 0o700)
	o := r.options()
	if edit != nil {
		edit(&o.Config, &o)
	}
	if o.Channels == nil {
		o.Channels = testChannels(t, o.Remote)
	}
	r.cfg = o.Config
	// Every agent this test started, once its managers closed (cleanups run last first).
	t.Cleanup(func() { testagent.KillAll(r.l, "iridium-test-") })
	r.start(o)
	return r
}

// options are a manager's on this rig's state: the test's units, quick polls.
func (r *rig) options() Options {
	return Options{Config: r.cfg, Store: r.store, Launcher: r.l, Exe: os.Args[0], UnitPrefix: "iridium-test-", Logf: r.t.Logf, Poll: 10 * time.Millisecond, ReadEvery: 20 * time.Millisecond}
}

func (r *rig) start(o Options) {
	r.hub = hub.New()
	o.Hub = r.hub
	m, err := New(o)
	if err != nil {
		r.t.Fatal(err)
	}
	if err := m.Start(); err != nil {
		r.t.Fatal(err)
	}
	r.m = m
	r.t.Cleanup(m.Close)
}

func (r *rig) waitState(id string, what string, ok func(*api.SessionState) bool) *api.SessionState {
	r.t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		s, err := r.m.State(id)
		if err != nil {
			r.t.Fatal(err)
		}
		if ok(s) {
			return s
		}
	}
	s, _ := r.m.State(id)
	r.t.Fatalf("timed out waiting for %s: %+v last %+v", what, s, s.Last)
	return nil
}

func (r *rig) messages(id string) []api.Block {
	r.t.Helper()
	p, err := r.m.Messages(id, -1, -1)
	if err != nil {
		r.t.Fatal(err)
	}
	return p.Blocks
}

func TestHostedTurn(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	sub := r.hub.Subscribe([]string{"list"})
	defer sub.Close()
	id, err := r.m.Create(context.Background(), api.NewSession{Agent: api.AgentClaude, Cwd: r.cwd, Text: "hello"}, "网页")
	if err != nil {
		t.Fatal(err)
	}
	s := r.waitState(id, "the reply", func(s *api.SessionState) bool {
		return s.Status == api.StatusIdle && s.Last != nil && s.Last.Text == "ok: hello"
	})
	if !s.Live || s.Model != "fake-model" || s.Mode != "auto" || s.Proc != 1 || s.Title != "hello" {
		t.Errorf("state: %+v", s)
	}
	b := r.messages(id)
	if len(b) != 2 || b[0].Kind != api.BlockKindUser || b[0].Text != "hello" || b[0].From != "网页" || b[1].Text != "ok: hello" {
		t.Fatalf("blocks: %+v", b)
	}
	// Each turn's share of the session's running totals.
	waitFor(t, "the usage row", func() bool { u, _ := r.store.UsageSince(0); return len(u) == 1 })
	u, _ := r.store.UsageSince(0)
	if u[0].Model != "fake-model" || u[0].Terminal != "网页" || u[0].CostUSD == nil || *u[0].CostUSD < 0.0099 || *u[0].CostUSD > 0.0101 {
		t.Errorf("usage: %+v", u[0])
	}
	waitFor(t, "context and quota", func() bool {
		return string(r.hub.Get("context:"+id)) != "null" && slices.ContainsFunc(r.m.Quota().Agents, func(a api.AgentQuota) bool { return len(a.Windows) > 0 && a.Windows[0].Percent == 10 })
	})
	// A second message, from another terminal: one more row, a cent again.
	if _, err := r.m.Send(context.Background(), id, "again", "本机"); err != nil {
		t.Fatal(err)
	}
	r.waitState(id, "the second reply", func(s *api.SessionState) bool { return s.Last != nil && s.Last.Text == "ok: again" })
	waitFor(t, "the second usage row", func() bool { u, _ := r.store.UsageSince(0); return len(u) == 2 })
	u, _ = r.store.UsageSince(0)
	if u[1].Terminal != "本机" || *u[1].CostUSD < 0.0099 || *u[1].CostUSD > 0.0101 {
		t.Errorf("second usage: %+v", u[1])
	}
	// The agent read the source before each message.
	inLog, _ := os.ReadFile(filepath.Join(r.cfg.StatePath(), "hold", id, hold.FileInLog))
	if !strings.Contains(string(inLog), `"text":"[网页] hello"`) || !strings.Contains(string(inLog), `"text":"[本机] again"`) {
		t.Errorf("in.log: %s", inLog)
	}
	list, _ := r.m.List(context.Background())
	if len(list) != 1 || list[0].ID != id || !list[0].Hosted {
		t.Errorf("list: %+v", list)
	}
}

// An ask answered ends the turn. Within the turn, waiting on the tool call, the context is read
// already, not only at the turn's end.
func TestAskAnswered(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	id, err := r.m.Create(context.Background(), api.NewSession{Cwd: r.cwd, Text: "please ASK"}, "网页")
	if err != nil {
		t.Fatal(err)
	}
	s := r.waitState(id, "the ask, with the context", func(s *api.SessionState) bool { return s.Status == api.StatusWaiting && s.Context != nil })
	if len(s.Asks) != 1 || s.Asks[0].Kind != "permission" || s.Asks[0].Tool != "Bash" {
		t.Fatalf("asks: %+v", s.Asks)
	}
	if s.Context.Used != 100 {
		t.Errorf("context in the turn: %+v", s.Context)
	}
	if err := r.m.Answer(context.Background(), id, api.Answer{RequestID: s.Asks[0].RequestID, Allow: true}); err != nil {
		t.Fatal(err)
	}
	s = r.waitState(id, "the reply", func(s *api.SessionState) bool { return s.Last != nil && s.Last.Text == "ok: please ASK" })
	if len(s.Asks) != 0 {
		t.Errorf("asks after the answer: %+v", s.Asks)
	}
}

// Stopped, the session stays; the next message starts the agent again, resuming the session.
func TestStopAndResume(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	id, _ := r.m.Create(context.Background(), api.NewSession{Cwd: r.cwd, Text: "one"}, "网页")
	r.waitState(id, "the reply", func(s *api.SessionState) bool {
		return s.Last != nil && s.Last.Text == "ok: one" && s.Status == api.StatusIdle
	})
	if err := r.m.Stop(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	s := r.waitState(id, "the stop", func(s *api.SessionState) bool { return !s.Live })
	if s.Status != api.StatusIdle || s.Error != "" {
		t.Fatalf("stopped: %+v", s)
	}
	spec, _ := os.ReadFile(filepath.Join(r.cfg.StatePath(), "hold", id, hold.FileSpec))
	if !strings.Contains(string(spec), "--session-id="+id) {
		t.Errorf("first spec: %s", spec)
	}
	if _, err := r.m.Send(context.Background(), id, "two", "网页"); err != nil {
		t.Fatal(err)
	}
	s = r.waitState(id, "the second reply", func(s *api.SessionState) bool { return s.Last != nil && s.Last.Text == "ok: two" })
	spec, _ = os.ReadFile(filepath.Join(r.cfg.StatePath(), "hold", id, hold.FileSpec))
	if s.Proc != 2 || !strings.Contains(string(spec), "--resume="+id) || !strings.Contains(string(spec), "IRIDIUM_SESSION="+id) {
		t.Errorf("proc %d, spec %s", s.Proc, spec)
	}
	if b := r.messages(id); len(b) != 4 {
		t.Errorf("blocks after resume: %+v", b)
	}
	// The resumed process counted on from its running totals: still a cent a turn.
	waitFor(t, "two usage rows", func() bool { u, _ := r.store.UsageSince(0); return len(u) == 2 })
	u, _ := r.store.UsageSince(0)
	if u[1].CostUSD == nil || *u[1].CostUSD > 0.0101 {
		t.Errorf("usage after resume: %+v", u[1])
	}
}

func TestCrash(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	id, _ := r.m.Create(context.Background(), api.NewSession{Cwd: r.cwd, Text: "crash"}, "网页")
	s := r.waitState(id, "the crash", func(s *api.SessionState) bool { return !s.Live && s.Status == api.StatusError })
	if !strings.Contains(s.Error, "agent exited 3") {
		t.Errorf("error: %q", s.Error)
	}
}

func TestIdleReap(t *testing.T) {
	t.Parallel()
	r := newRig(t, func(c *config.Config, o *Options) {
		c.IdleReap = config.Duration(200 * time.Millisecond)
		o.ReapEvery = 50 * time.Millisecond
	})
	id, _ := r.m.Create(context.Background(), api.NewSession{Cwd: r.cwd, Text: "hi"}, "网页")
	r.waitState(id, "the reply", func(s *api.SessionState) bool { return s.Last != nil && s.Last.Text == "ok: hi" })
	s := r.waitState(id, "the reap", func(s *api.SessionState) bool { return !s.Live })
	if s.Status != api.StatusIdle || s.Error != "" {
		t.Errorf("reaped: %+v", s)
	}
	// A session's own setting overrides: never.
	off := time.Duration(0)
	r.store.SetSettings(id, store.Settings{IdleReap: &off})
	r.m.Send(context.Background(), id, "again", "网页")
	r.waitState(id, "the reply", func(s *api.SessionState) bool { return s.Last != nil && s.Last.Text == "ok: again" })
	time.Sleep(400 * time.Millisecond) // two idle spans, a few looks
	if s, _ := r.m.State(id); !s.Live {
		t.Error("reaped a session set never to be")
	}
}

// A message given to an agent idle past its idle reap is activity: the reaper's next look does
// not stop it before it begins the turn (it did, the message lost with it; TestIdleReap under
// load, the first words given and reaped 200 ms after the start).
func TestGivenNotReaped(t *testing.T) {
	t.Parallel()
	r := newRig(t, func(c *config.Config, o *Options) {
		c.IdleReap = config.Duration(300 * time.Millisecond)
		o.ReapEvery = time.Hour // looked at by hand: reapOnce
	})
	id, _ := r.m.Create(context.Background(), api.NewSession{Cwd: r.cwd, Text: "hi"}, "网页")
	r.waitState(id, "the reply", func(s *api.SessionState) bool { return said(s, "ok: hi") && s.Status == api.StatusIdle })
	time.Sleep(400 * time.Millisecond) // past its idle reap
	if _, err := r.m.Send(context.Background(), id, "again HOLD", "网页"); err != nil {
		t.Fatal(err)
	}
	r.m.reapOnce() // a look as it was given, before its turn begins
	r.waitState(id, "the turn it was given", func(s *api.SessionState) bool { return s.Status == api.StatusRunning || !s.Live })
	if s, _ := r.m.State(id); !s.Live {
		t.Fatal("stopped as it was given a message")
	}
}

// A new daemon takes up a holder the last one started: its state comes back from out.log, the
// turns it saw are not counted twice, and it goes on taking messages.
func TestDaemonRestart(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	id, _ := r.m.Create(context.Background(), api.NewSession{Cwd: r.cwd, Text: "before"}, "网页")
	before := r.waitState(id, "the reply", func(s *api.SessionState) bool {
		return s.Last != nil && s.Last.Text == "ok: before" && s.Status == api.StatusIdle
	})
	waitFor(t, "the usage row", func() bool { u, _ := r.store.UsageSince(0); return len(u) == 1 })
	r.m.Close() // the daemon goes; the holder and the agent stay
	time.Sleep(300 * time.Millisecond)

	r.start(r.options())
	s := r.waitState(id, "the session taken up", func(s *api.SessionState) bool { return s.Live && s.Mode == "auto" })
	if s.Proc != 1 || s.Model != "fake-model" {
		t.Errorf("taken up: %+v", s)
	}
	// Taken up is not activity: the list's time stays when its turn was, not the restart's.
	time.Sleep(100 * time.Millisecond)
	if got, err := r.m.State(id); err != nil || got.UpdatedAt > before.UpdatedAt+150 {
		t.Errorf("updated at %d after the restart, %d before (%v)", got.UpdatedAt, before.UpdatedAt, err)
	}
	if _, err := r.m.Send(context.Background(), id, "after", "网页"); err != nil {
		t.Fatal(err)
	}
	r.waitState(id, "the reply after", func(s *api.SessionState) bool { return s.Last != nil && s.Last.Text == "ok: after" })
	waitFor(t, "the second usage row", func() bool { u, _ := r.store.UsageSince(0); return len(u) >= 2 })
	time.Sleep(100 * time.Millisecond)
	if u, _ := r.store.UsageSince(0); len(u) != 2 {
		t.Errorf("usage rows: %+v", u)
	}
}

// The same under macOS's launcher: a new daemon, with a launcher of its own, finds the holder
// the last one started by its files.
func TestDaemonRestartDetached(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	r := newRig(t, func(_ *config.Config, o *Options) { o.Launcher = &platform.Detached{Dir: dir} })
	t.Cleanup(func() {
		ctx := context.Background()
		d := &platform.Detached{Dir: dir}
		names, _ := d.List(ctx, "iridium-test-")
		for _, n := range names {
			_ = d.Kill(ctx, n, "KILL", false)
			_ = d.Kill(ctx, n, "KILL", true)
		}
		waitFor(t, "the units to go", func() bool { names, _ := d.List(ctx, "iridium-test-"); return len(names) == 0 })
	})
	id, _ := r.m.Create(context.Background(), api.NewSession{Cwd: r.cwd, Text: "before"}, "网页")
	r.waitState(id, "the reply", func(s *api.SessionState) bool {
		return s.Last != nil && s.Last.Text == "ok: before" && s.Status == api.StatusIdle
	})
	r.m.Close()
	time.Sleep(200 * time.Millisecond)
	o := r.options()
	o.Launcher = &platform.Detached{Dir: dir}
	r.start(o)
	r.waitState(id, "the session taken up", func(s *api.SessionState) bool { return s.Live && s.Proc == 1 })
	if _, err := r.m.Send(context.Background(), id, "after", "网页"); err != nil {
		t.Fatal(err)
	}
	r.waitState(id, "the reply after", func(s *api.SessionState) bool { return s.Last != nil && s.Last.Text == "ok: after" })
	if err := r.m.Stop(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	r.waitState(id, "the stop", func(s *api.SessionState) bool { return !s.Live })
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

// testChannels are the harnesses' channels as Iridium has them (cmd/iridium), on remote.
func testChannels(t *testing.T, remote *remote.Hub) harness.Set {
	c := hdsh.New(hdsh.Options{Remote: remote, Logf: t.Logf})
	t.Cleanup(c.Close)
	return harness.Set{api.AgentDsh: c}
}

// What the agent thinks goes to the pages as a draft of its own, a stretch a number, since when
// it began; and to who watches, as a notice.
func TestThinkingDrafts(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	var nmu sync.Mutex
	noticed := 0
	r.m.Watch(func(n Notice) {
		if n.Kind == NoticeThinking {
			nmu.Lock()
			noticed++
			nmu.Unlock()
		}
	})
	id, err := r.m.Create(context.Background(), api.NewSession{Agent: api.AgentClaude, Cwd: r.cwd, Text: "hello"}, "网页")
	if err != nil {
		t.Fatal(err)
	}
	r.waitState(id, "the first reply", func(s *api.SessionState) bool {
		return s.Status == api.StatusIdle && s.Last != nil && s.Last.Text == "ok: hello"
	})
	sub := r.hub.Subscribe([]string{"session:" + id})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	drafts := make(chan api.DraftEvent, 100)
	go sub.Run(ctx, func(event string, data []byte) error {
		var d api.DraftEvent
		if event == "draft" && json.Unmarshal(data, &d) == nil {
			drafts <- d
		}
		return nil
	}, func() error { return nil }, func() {})
	before := time.Now().UnixMilli()
	if _, err := r.m.Send(context.Background(), id, "again", "网页"); err != nil {
		t.Fatal(err)
	}
	for deadline := time.After(5 * time.Second); ; {
		select {
		case d := <-drafts:
			if !d.Thinking {
				t.Fatalf("words before the thought: %+v", d)
			}
			// The second turn's stretch: the second, begun as it was.
			if d.N != 2 || d.At < before || d.Text != "" {
				t.Fatalf("thought %+v (sent at %d)", d, before)
			}
			for end := time.Now().Add(time.Second); ; time.Sleep(5 * time.Millisecond) {
				nmu.Lock()
				n := noticed
				nmu.Unlock()
				if n == 2 {
					return
				}
				if time.Now().After(end) {
					t.Fatalf("noticed %d", n)
				}
			}
		case <-deadline:
			t.Fatal("no thought")
		}
	}
}

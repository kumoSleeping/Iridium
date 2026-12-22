package session

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/hold"
)

func TestPurgeExplicitArchive(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	ctx := t.Context()
	id, err := r.m.Create(ctx, api.NewSession{Cwd: r.cwd, Text: "one"}, "web")
	if err != nil {
		t.Fatal(err)
	}
	r.waitState(id, "reply", func(s *api.SessionState) bool { return s.Last != nil && s.Status == api.StatusIdle })
	h, _ := r.m.get(id)
	path, err := h.findTranscript()
	if err != nil || path == "" {
		t.Fatal("no transcript", err)
	}
	preview := func(n int) ArchiveSpace {
		t.Helper()
		l, err := r.m.ArchiveSpace(ctx, api.AgentClaude, time.Now().UnixMilli(), nil)
		if err != nil || l.Eligible.Count != n {
			t.Fatalf("eligible: %+v, %v", l, err)
		}
		return l
	}
	preview(0)
	if err := r.m.Stop(ctx, id); err != nil {
		t.Fatal(err)
	}
	r.waitState(id, "holder exit", func(s *api.SessionState) bool { return !s.Live })
	preview(0)
	archive := func(on bool) {
		if err := r.m.ArchiveBatch(ctx, []string{id}, on); err != nil {
			t.Fatal(err)
		}
	}
	archive(true)
	plan := preview(1)
	archive(false)
	if _, err := r.m.PurgeArchives(ctx, plan); err == nil {
		t.Fatal("stale preview deleted restored session")
	}
	archive(true)
	plan = preview(1)
	if err := r.store.Keep(HeldKeyOf(id, "other"), HeldOwn); err != nil {
		t.Fatal(err)
	}
	if _, err := r.m.PurgeArchives(ctx, plan); err == nil {
		t.Fatal("deleted a peer-held session")
	}
	if err := r.store.ForgetKept(HeldKeyOf(id, "other")); err != nil {
		t.Fatal(err)
	}
	if n, err := r.m.PurgeArchives(ctx, preview(1)); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	for _, p := range []string{path, h.dir} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatal("not deleted", p, err)
		}
	}
	if r.m.Known(id) {
		t.Fatal("ghost hosted session")
	}
	if _, ok, err := r.store.ShownRow("claude", id); ok || err != nil {
		t.Fatal("marker left", err)
	}
	if err := h.start(ctx); err != ErrNotFound {
		t.Fatal("stale handle restarted", err)
	}
}

func TestStoppedHoldLogAndOrphanCleanup(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	ctx := t.Context()

	// 1. Stopped UNARCHIVED (shown=true) native session drops both out.log and in.log on cold sweep.
	id, err := r.m.Create(ctx, api.NewSession{Cwd: r.cwd, Text: "one"}, "web")
	if err != nil {
		t.Fatal(err)
	}
	r.waitState(id, "reply", func(s *api.SessionState) bool { return s.Last != nil && s.Status == api.StatusIdle })
	if err := r.m.Stop(ctx, id); err != nil {
		t.Fatal(err)
	}
	r.waitState(id, "holder exit", func(s *api.SessionState) bool { return !s.Live })

	h, _ := r.m.get(id)
	waitFor(t, "holder lock released", func() bool { return !hold.Alive(h.dir) })
	staleTmp := filepath.Join(h.dir, hold.DirTmp, "leftover.tmp")
	if err := os.MkdirAll(filepath.Dir(staleTmp), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(staleTmp, []byte("tmp"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{hold.FileOutLog, hold.FileInLog} {
		if st, err := os.Stat(filepath.Join(h.dir, f)); err != nil || st.Size() == 0 {
			t.Fatalf("expected non-empty %s before trim: %v", f, err)
		}
	}

	r.m.TrimColdLogsAt(time.Now().Add(recordIdle + time.Minute))
	for _, gone := range []string{hold.FileOutLog, hold.FileInLog, hold.DirTmp} {
		if _, err := os.Lstat(filepath.Join(h.dir, gone)); !os.IsNotExist(err) {
			t.Fatalf("expected %s removed on stopped unarchived session: %v", gone, err)
		}
	}

	// 2. Orphan hold directory (unknown to Manager, no live holder) is queued and cleaned by CleanOutLogs.
	orphanDir := filepath.Join(r.m.holdRoot(), "orphan-dead-123")
	if err := os.MkdirAll(orphanDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(orphanDir, hold.FileInLog), []byte("99 payload\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	plan, err := r.m.ArchiveSpace(ctx, "", time.Now().UnixMilli(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if plan.OutLogs.Count < 1 {
		t.Fatalf("expected orphan hold dir in OutLogs, got %+v", plan.OutLogs)
	}
	if n, err := r.m.CleanOutLogs(ctx, plan); err != nil || n < 1 {
		t.Fatalf("CleanOutLogs = (%d, %v)", n, err)
	}
	if _, err := os.Lstat(orphanDir); !os.IsNotExist(err) {
		t.Fatalf("orphan hold dir still exists: %v", err)
	}
}

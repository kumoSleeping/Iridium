package session

import (
	"os"
	"testing"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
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

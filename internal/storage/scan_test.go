package storage

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
)

func TestCleanOnlyPreviewedCache(t *testing.T) {
	root := t.TempDir()
	put := func(name string, age time.Duration) string {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("data"), 0600); err != nil {
			t.Fatal(err)
		}
		at := time.Now().Add(-age)
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
		return path
	}
	newest := put("iridium.db.v21.bak", 0)
	oldest := put("iridium.db.v1.bak", time.Hour)
	other := put("iridium.db.own.bak", time.Hour)
	thumb := put("thumbs/12345678901234567890123456789012.png", time.Hour)
	cfg := put(".claude/settings.json", time.Hour)
	record := put("hold/one/out.log", time.Hour)
	link := put("links/abcdefghij/file", time.Hour)
	_ = put("links/abcdefghij.json", time.Hour)
	unlinked := func(id string) bool {
		_, err := os.Stat(filepath.Join(root, "links", id+".json"))
		return os.IsNotExist(err)
	}
	inv := Scan(t.Context(), root, root, filepath.Join(root, ".claude"), nil, 1, unlinked)
	if inv.Cache["backups"].Count != 1 || inv.Cache["thumbs"].Bytes != 4 {
		t.Fatal(inv.Cache)
	}
	for _, k := range []string{"thumbs", "backups", "links", "logs"} {
		if err := inv.Clean(t.Context(), k, unlinked); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{newest, other, cfg, record, link} {
		if _, err := os.Stat(path); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{oldest, thumb} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatal(path, err)
		}
	}
}

func TestScanWithRefsAndLegacyQueueItems(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	put := func(name string, age time.Duration) string {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("payload"), 0600); err != nil {
			t.Fatal(err)
		}
		at := time.Now().Add(-age)
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
		return path
	}
	legacy1 := put("iridium.db.greeted.bak", time.Hour)
	legacy2 := put("iridium.db.v57.bak.783473171", 3*time.Hour)
	freshTmpBak := put("iridium.db.v108.bak.inflight", 10*time.Minute)
	rehearsal := put("iridium.rehearsal.db", time.Hour)
	customBak := put("iridium.pre-fix.bak", time.Hour)
	rel := put("released/old-sess/proc.json", time.Hour)
	stack := put("stacks-20261213-060528.txt", time.Hour)
	rdsh := put("remote-dsh/peer1/session.json", time.Hour)

	// Referenced link must stay untouched; unreferenced link (>24h) is queued and cleaned.
	refPayload := put("links/aaaaaaaaaa/pic.png", 48*time.Hour)
	_ = put("links/aaaaaaaaaa.json", 48*time.Hour)
	unrefPayload := put("links/bbbbbbbbbb/old.png", 48*time.Hour)
	unrefMeta := put("links/bbbbbbbbbb.json", 48*time.Hour)
	_ = os.Chtimes(filepath.Join(root, "links", "bbbbbbbbbb"), time.Now().Add(-48*time.Hour), time.Now().Add(-48*time.Hour))

	unlinked := func(id string) bool {
		_, err := os.Stat(filepath.Join(root, "links", id+".json"))
		return os.IsNotExist(err)
	}
	oldThumb := put("thumbs/12345678901234567890123456789012.png", time.Hour)
	customThumb := put("custom/12345678901234567890123456789012.png", time.Hour)
	inv := ScanWithRefs(t.Context(), root, filepath.Join(root, "custom"), root, filepath.Join(root, ".claude"), nil, 3, unlinked, map[string]bool{"aaaaaaaaaa": true})
	if err := inv.Clean(t.Context(), "thumbs", unlinked); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(oldThumb); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(customThumb); !os.IsNotExist(err) {
		t.Fatal("custom thumbnail not removed", err)
	}
	if inv.Cache["legacy_backups"].Count != 4 || inv.Cache["released"].Count != 1 || inv.Cache["stacks"].Count != 1 || inv.Cache["remote_dsh"].Count != 1 || inv.Cache["unreferenced_links"].Count != 1 {
		t.Fatalf("unexpected cache inventory: %+v", inv.Cache)
	}
	for _, k := range []string{"legacy_backups", "released", "stacks", "remote_dsh", "unreferenced_links"} {
		if err := inv.Clean(t.Context(), k, unlinked); err != nil {
			t.Fatalf("clean %s: %v", k, err)
		}
	}
	for _, gone := range []string{legacy1, legacy2, rehearsal, customBak, rel, stack, rdsh, unrefPayload, unrefMeta} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Fatalf("expected removed: %s (%v)", gone, err)
		}
	}
	for _, kept := range []string{freshTmpBak, refPayload} {
		if _, err := os.Stat(kept); err != nil {
			t.Fatalf("expected kept: %s (%v)", kept, err)
		}
	}
}

func TestSymlinkBaseTmpOrphansAndAgyBrain(t *testing.T) {
	realVol, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	realState := filepath.Join(realVol, "real-state")
	realHome := filepath.Join(realVol, "real-home")
	realTmp := filepath.Join(realVol, "real-tmp")
	for _, d := range []string{realState, realHome, realTmp} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	linkParent := t.TempDir()
	symState := filepath.Join(linkParent, "sym-state")
	symHome := filepath.Join(linkParent, "sym-home")
	if err := os.Symlink(realState, symState); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realHome, symHome); err != nil {
		t.Fatal(err)
	}

	writeAged := func(path, data string, age time.Duration) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		at := time.Now().Add(-age)
		_ = os.Chtimes(path, at, at)
		_ = os.Chtimes(filepath.Dir(path), at, at)
	}

	// Agy records: conversations + brain; Agy log (>7d) and Codex .tmp (>24h).
	writeAged(filepath.Join(symHome, ".gemini/antigravity-cli/conversations/c1.pb"), "1234", time.Hour)
	writeAged(filepath.Join(symHome, ".gemini/antigravity-cli/brain/b1/plan.md"), "123456", time.Hour)
	agyOldLog := filepath.Join(symHome, ".gemini/antigravity-cli/log/daemon.log")
	writeAged(agyOldLog, "oldlog", 8*24*time.Hour)
	codexHome := filepath.Join(symHome, ".codex")
	codexTmp := filepath.Join(codexHome, ".tmp/chunk.tmp")
	writeAged(codexTmp, "tmpdata", 30*time.Hour)

	// Valid backup under symlinked state, plus an evil symlink inside state that MUST be rejected.
	validBak := filepath.Join(symState, "iridium.manual.bak")
	writeAged(validBak, "bak", time.Hour)
	outsideTarget := filepath.Join(realVol, "outside-secret.txt")
	writeAged(outsideTarget, "keep-me", time.Hour)
	if err := os.Symlink(outsideTarget, filepath.Join(symState, "iridium.evil.bak")); err != nil {
		t.Fatal(err)
	}
	if _, err := InspectUnder(t.Context(), symState, filepath.Join(symState, "iridium.evil.bak"), false); err == nil {
		t.Fatal("expected InspectUnder to reject symlink inside base")
	}

	// /tmp orphans: >6h go-build & Test, >24h ir-shadow; fresh <6h go-build kept.
	oldGoBuild := filepath.Join(realTmp, "go-build12345/b001/a.o")
	writeAged(oldGoBuild, "obj", 7*time.Hour)
	_ = os.Chtimes(filepath.Join(realTmp, "go-build12345"), time.Now().Add(-7*time.Hour), time.Now().Add(-7*time.Hour))
	freshGoBuild := filepath.Join(realTmp, "go-build99999/b001/a.o")
	writeAged(freshGoBuild, "fresh", 30*time.Minute)
	oldShadow := filepath.Join(realTmp, "ir-shadow/sesshash/filehash/base")
	writeAged(oldShadow, "sha", 26*time.Hour)
	_ = os.Chtimes(filepath.Join(realTmp, "ir-shadow/sesshash"), time.Now().Add(-26*time.Hour), time.Now().Add(-26*time.Hour))

	inv := ScanWithOptions(t.Context(), ScanOptions{
		State:     symState,
		ThumbsDir: filepath.Join(symState, "thumbs"),
		Home:      symHome,
		Claude:    filepath.Join(symHome, ".claude"),
		Keep:      2,
		TempDirs:  []string{realTmp},
	})
	if len(inv.Mounts) == 0 || inv.Mounts[0].TotalBytes <= 0 {
		t.Fatalf("expected non-empty Mounts: %+v", inv.Mounts)
	}
	if inv.Records[api.AgentAgy] != 10 {
		t.Fatalf("Records[agy] = %d, want 10 (conversations + brain)", inv.Records[api.AgentAgy])
	}
	if inv.Cache["legacy_backups"].Count != 1 {
		t.Fatalf("legacy_backups = %+v, want 1 (evil symlink excluded)", inv.Cache["legacy_backups"])
	}
	if inv.Cache["logs"].Count != 2 {
		t.Fatalf("logs = %+v, want 2 (agy log + codex .tmp)", inv.Cache["logs"])
	}
	if inv.Cache["tmp_orphans"].Count != 2 {
		t.Fatalf("tmp_orphans = %+v, want 2 (old go-build + old ir-shadow)", inv.Cache["tmp_orphans"])
	}
	for _, kind := range []string{"legacy_backups", "logs", "tmp_orphans"} {
		if err := inv.Clean(t.Context(), kind, nil); err != nil {
			t.Fatalf("clean %s: %v", kind, err)
		}
	}
	for _, gone := range []string{validBak, agyOldLog, codexTmp, filepath.Join(realTmp, "go-build12345"), filepath.Join(realTmp, "ir-shadow/sesshash")} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Fatalf("expected removed: %s (%v)", gone, err)
		}
	}
	for _, kept := range []string{outsideTarget, freshGoBuild} {
		if _, err := os.Stat(kept); err != nil {
			t.Fatalf("expected kept: %s (%v)", kept, err)
		}
	}
}

func TestMergedCleanWorktreeDetection(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	originDir := filepath.Join(base, "origin.git")
	mainDir := filepath.Join(base, "repo-main")
	wtMerged := filepath.Join(base, "wt-merged")
	wtDirty := filepath.Join(base, "wt-dirty")
	wtAhead := filepath.Join(base, "wt-ahead")
	wtActive := filepath.Join(base, "wt-active")

	gitRun := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	if err := os.MkdirAll(originDir, 0o700); err != nil {
		t.Fatal(err)
	}
	gitRun(originDir, "init", "--bare", "-b", "main")
	if out, err := exec.Command("git", "clone", originDir, mainDir).CombinedOutput(); err != nil {
		t.Fatalf("git clone: %v\n%s", err, out)
	}
	if err := os.WriteFile(filepath.Join(mainDir, "README.md"), []byte("v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitRun(mainDir, "add", "README.md")
	gitRun(mainDir, "commit", "-m", "initial")
	gitRun(mainDir, "push", "-u", "origin", "main")

	for _, pair := range [][2]string{
		{wtMerged, "feat/merged"},
		{wtDirty, "feat/dirty"},
		{wtAhead, "feat/ahead"},
		{wtActive, "feat/active"},
	} {
		gitRun(mainDir, "worktree", "add", "-b", pair[1], pair[0], "origin/main")
	}
	// Dirty worktree has an untracked file.
	if err := os.WriteFile(filepath.Join(wtDirty, "untracked.txt"), []byte("wip"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Ahead worktree has an unmerged commit.
	if err := os.WriteFile(filepath.Join(wtAhead, "ahead.txt"), []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitRun(wtAhead, "add", "ahead.txt")
	gitRun(wtAhead, "commit", "-m", "unmerged work")

	// Backdate all worktrees + their .git/worktrees metadata to 4 days ago.
	old := time.Now().Add(-4 * 24 * time.Hour)
	for _, p := range []string{wtMerged, wtDirty, wtAhead, wtActive} {
		_ = os.Chtimes(filepath.Join(p, ".git"), old, old)
		_ = os.Chtimes(p, old, old)
	}
	_ = filepath.WalkDir(filepath.Join(mainDir, ".git", "worktrees"), func(p string, _ os.DirEntry, err error) error {
		if err == nil {
			_ = os.Chtimes(p, old, old)
		}
		return nil
	})

	inv := ScanWithOptions(t.Context(), ScanOptions{
		State:         t.TempDir(),
		ThumbsDir:     t.TempDir(),
		Home:          t.TempDir(),
		Claude:        t.TempDir(),
		Keep:          1,
		WorktreeSeeds: []string{mainDir},
		ActiveCwds:    []string{wtActive},
	})
	if inv.Cache["worktrees_merged"].Count != 1 {
		t.Fatalf("worktrees_merged = %+v, want exactly 1 (wt-merged)", inv.Cache["worktrees_merged"])
	}
	if err := inv.Clean(t.Context(), "worktrees_merged", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(wtMerged); !os.IsNotExist(err) {
		t.Fatalf("expected wt-merged deleted: %v", err)
	}
	for _, kept := range []string{mainDir, wtDirty, wtAhead, wtActive} {
		if _, err := os.Stat(kept); err != nil {
			t.Fatalf("expected worktree kept: %s (%v)", kept, err)
		}
	}
}

func TestOpenCodeRecords(t *testing.T) {
	home := t.TempDir()
	for _, f := range []string{"opencode.db", "opencode.db-wal", "opencode.db-shm", "auth.json"} {
		if err := os.WriteFile(filepath.Join(home, f), []byte("test"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	got := Scan(t.Context(), t.TempDir(), home, t.TempDir(), []string{"OPENCODE_DATA_DIR=" + home}, 0, nil)
	if got.Records["opencode"] != 12 {
		t.Fatal(got.Records)
	}
}

func TestScanProtectsVisualizationsAndCleanSkipsChangedEntries(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	put := func(name, content string, age time.Duration) string {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		at := time.Now().Add(-age)
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
		return path
	}

	// Codex visualization snapshot (>24h old) referenced only by links/visualizations/<hash>.
	vizPayload := put("links/vvvvvvvvvv/chart.html", "<html>viz</html>", 48*time.Hour)
	vizMeta := put("links/vvvvvvvvvv.json", `{"id":"vvvvvvvvvv"}`, 48*time.Hour)
	_ = os.Chtimes(filepath.Join(root, "links", "vvvvvvvvvv"), time.Now().Add(-48*time.Hour), time.Now().Add(-48*time.Hour))
	_ = put("links/visualizations/refhash1", "vvvvvvvvvv", 48*time.Hour)

	// Two unreferenced links (>24h old): one stays unchanged (should be deleted), one mutates after scan (must be skipped together with its .json).
	unref1Payload := put("links/cccccccccc/old1.png", "old1", 48*time.Hour)
	unref1Meta := put("links/cccccccccc.json", `{"id":"cccccccccc"}`, 48*time.Hour)
	_ = os.Chtimes(filepath.Join(root, "links", "cccccccccc"), time.Now().Add(-48*time.Hour), time.Now().Add(-48*time.Hour))

	unref2Payload := put("links/dddddddddd/old2.png", "old2", 48*time.Hour)
	unref2Meta := put("links/dddddddddd.json", `{"id":"dddddddddd"}`, 48*time.Hour)
	_ = os.Chtimes(filepath.Join(root, "links", "dddddddddd"), time.Now().Add(-48*time.Hour), time.Now().Add(-48*time.Hour))

	// Two thumbnails: thumb1 mutates after scan (skipped), thumb2 unchanged (cleaned).
	thumb1 := put("thumbs/11111111111111111111111111111111.png", "t1", time.Hour)
	thumb2 := put("thumbs/22222222222222222222222222222222.png", "t2", time.Hour)

	unlinked := func(id string) bool {
		_, err := os.Stat(filepath.Join(root, "links", id+".json"))
		return os.IsNotExist(err)
	}

	inv := ScanWithRefs(t.Context(), root, filepath.Join(root, "thumbs"), root, filepath.Join(root, ".claude"), nil, 3, unlinked, map[string]bool{})
	if inv.Cache["unreferenced_links"].Count != 2 {
		t.Fatalf("expected 2 unreferenced_links (viz protected), got %+v", inv.Cache["unreferenced_links"])
	}

	// Mutate thumb1 and unref2Payload after scan so !x.Current(ctx) triggers mid-batch.
	if err := os.WriteFile(thumb1, []byte("t1-mutated"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(unref2Payload, []byte("old2-mutated-bigger"), 0600); err != nil {
		t.Fatal(err)
	}

	if err := inv.Clean(t.Context(), "thumbs", unlinked); err != nil {
		t.Fatalf("Clean(thumbs) should skip changed file without aborting, got: %v", err)
	}
	if _, err := os.Stat(thumb1); err != nil {
		t.Fatalf("changed thumb1 should be skipped and remain: %v", err)
	}
	if _, err := os.Stat(thumb2); !os.IsNotExist(err) {
		t.Fatalf("unchanged thumb2 should be cleaned, got: %v", err)
	}

	if err := inv.Clean(t.Context(), "unreferenced_links", unlinked); err != nil {
		t.Fatalf("Clean(unreferenced_links) should skip changed link without aborting, got: %v", err)
	}
	for _, gone := range []string{unref1Payload, unref1Meta} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Fatalf("unchanged unreferenced link should be removed: %s (%v)", gone, err)
		}
	}
	for _, kept := range []string{vizPayload, vizMeta, unref2Payload, unref2Meta} {
		if _, err := os.Stat(kept); err != nil {
			t.Fatalf("protected/changed link file should remain intact: %s (%v)", kept, err)
		}
	}
}

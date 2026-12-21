package storage

import (
	"os"
	"path/filepath"
	"testing"
	"time"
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
	legacy2 := put("iridium.db.v57.bak.783473171", time.Hour)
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
	if inv.Cache["legacy_backups"].Count != 2 || inv.Cache["released"].Count != 1 || inv.Cache["stacks"].Count != 1 || inv.Cache["remote_dsh"].Count != 1 || inv.Cache["unreferenced_links"].Count != 1 {
		t.Fatalf("unexpected cache inventory: %+v", inv.Cache)
	}
	for _, k := range []string{"legacy_backups", "released", "stacks", "remote_dsh", "unreferenced_links"} {
		if err := inv.Clean(t.Context(), k, unlinked); err != nil {
			t.Fatalf("clean %s: %v", k, err)
		}
	}
	for _, gone := range []string{legacy1, legacy2, rel, stack, rdsh, unrefPayload, unrefMeta} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Fatalf("expected removed: %s (%v)", gone, err)
		}
	}
	if _, err := os.Stat(refPayload); err != nil {
		t.Fatalf("referenced link should remain: %v", err)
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

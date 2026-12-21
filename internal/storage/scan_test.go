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

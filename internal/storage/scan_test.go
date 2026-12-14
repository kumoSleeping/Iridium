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

//go:build linux

package icu

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func writeProc(t *testing.T, root, pid string, env ...string) {
	t.Helper()
	dir := filepath.Join(root, pid)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	var b []byte
	for _, kv := range env {
		b = append(append(b, kv...), 0)
	}
	if err := os.WriteFile(filepath.Join(dir, "environ"), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// The desktop most of the account's desktop processes share wins; a bare
// display without a desktop (a test Xvfb) and a gone display do not count.
func TestFindDesktop(t *testing.T) {
	root := t.TempDir()
	run := t.TempDir()
	if err := os.WriteFile(filepath.Join(run, "wayland-1"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	writeProc(t, root, "10", "DISPLAY=:187", "XAUTHORITY=/x/test")
	writeProc(t, root, "11", "XDG_CURRENT_DESKTOP=XFCE", "DISPLAY=:4242424", "XAUTHORITY=/gone")
	writeProc(t, root, "12", "XDG_CURRENT_DESKTOP=sway", "WAYLAND_DISPLAY=wayland-1", "XDG_RUNTIME_DIR="+run, "SWAYSOCK=/s")
	writeProc(t, root, "13", "XDG_CURRENT_DESKTOP=sway", "WAYLAND_DISPLAY=wayland-1", "XDG_RUNTIME_DIR="+run)
	writeProc(t, root, "self", "XDG_CURRENT_DESKTOP=sway", "WAYLAND_DISPLAY=wayland-9")
	got := findDesktop(root, os.Getuid())
	if got["WAYLAND_DISPLAY"] != "wayland-1" || got["XDG_RUNTIME_DIR"] != run || got["DISPLAY"] != "" {
		t.Fatalf("desktop: %v", got)
	}
	if findDesktop(root, os.Getuid()+1) != nil {
		t.Fatal("another account's processes were read")
	}
}

func TestXauthCookie(t *testing.T) {
	var b []byte
	put := func(family uint16, fields ...string) {
		b = binary.BigEndian.AppendUint16(b, family)
		for _, f := range fields {
			b = binary.BigEndian.AppendUint16(b, uint16(len(f)))
			b = append(b, f...)
		}
	}
	put(256, "host", "1", "MIT-MAGIC-COOKIE-1", "\x01\x02")
	put(256, "host", "2", "MIT-MAGIC-COOKIE-1", "\xab\xcd")
	p := filepath.Join(t.TempDir(), "Xauthority")
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if c, err := xauthCookie(p, "2"); err != nil || c != "abcd" {
		t.Fatalf("cookie %q %v", c, err)
	}
	if _, err := xauthCookie(p, "3"); err == nil {
		t.Fatal("cookie for a display not in the file")
	}
	for in, want := range map[string]string{":2": "2", ":2.0": "2", "unix:7": "7"} {
		if n, ok := localDisplay(in); !ok || n != want {
			t.Fatalf("%s: %q", in, n)
		}
	}
	if _, ok := localDisplay("host:2"); ok {
		t.Fatal("remote display taken as local")
	}
}

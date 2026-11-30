package public

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/kumoSleeping/iridium/internal/platform"
)

// fakeLauncher keeps units in a map; Stop ends one at once.
type fakeLauncher struct {
	mu    sync.Mutex
	units map[string]platform.Unit
	log   []string
}

func (f *fakeLauncher) Start(_ context.Context, u platform.Unit) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.units[u.Name]; ok {
		return fmt.Errorf("unit %s exists", u.Name)
	}
	f.units[u.Name] = u
	f.log = append(f.log, "start "+strings.Join(u.Argv, " "))
	return nil
}

func (f *fakeLauncher) Stop(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.units, name)
	f.log = append(f.log, "stop "+name)
	return nil
}

func (f *fakeLauncher) Kill(context.Context, string, string, bool) error { return nil }

func (f *fakeLauncher) State(_ context.Context, name string) (platform.State, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.units[name]
	return platform.State{Exists: ok, Active: "active"}, nil
}

func (f *fakeLauncher) List(context.Context, string) ([]string, error) { return nil, nil }

func TestTunnelFollowsPublicJSON(t *testing.T) {
	dir := t.TempDir()
	l := &fakeLauncher{units: map[string]platform.Unit{}}
	var legacy []string
	tu := &Tunnel{Dir: dir, Launcher: l, Name: UnitName(dir), Self: "/opt/iridium",
		Legacy: func(_ context.Context, unit string) error { legacy = append(legacy, unit); return nil }}
	ctx := context.Background()

	// Nothing set up: nothing runs.
	if err := tu.Check(ctx); err != nil || len(l.log) != 0 {
		t.Fatalf("idle: %v %v", err, l.log)
	}
	// Set up by an older ir public: its system service named.
	os.WriteFile(filepath.Join(dir, "config.yml"), []byte("tunnel: x\n"), 0o600)
	writeJSON(filepath.Join(dir, "public.json"), State{Host: "ir.example.com", Tunnel: "t1", Unit: "iridium-cloudflared", Cloudflared: "/bin/cloudflared"})
	if err := tu.Check(ctx); err != nil {
		t.Fatal(err)
	}
	want := "start /opt/iridium tunnel /bin/cloudflared tunnel --no-autoupdate --config " + filepath.Join(dir, "config.yml") + " run"
	if len(l.log) != 1 || l.log[0] != want {
		t.Fatalf("started: %v", l.log)
	}
	if fmt.Sprint(legacy) != "[iridium-cloudflared]" {
		t.Fatalf("legacy: %v", legacy)
	}
	var st State
	readJSON(filepath.Join(dir, "public.json"), &st)
	if st.Unit != "" || st.Host != "ir.example.com" {
		t.Fatalf("public.json after: %+v", st)
	}
	// Running: left alone; the old service not asked again.
	if err := tu.Check(ctx); err != nil || len(l.log) != 1 || len(legacy) != 1 {
		t.Fatalf("again: %v %v %v", err, l.log, legacy)
	}
	// It ended (cloudflared exited): started again.
	l.Stop(ctx, tu.Name)
	tu.Check(ctx)
	if len(l.log) != 3 || l.log[2] != want {
		t.Fatalf("restarted: %v", l.log)
	}
	// public.json gone (ir public off): stopped.
	os.Remove(filepath.Join(dir, "public.json"))
	if err := tu.Check(ctx); err != nil {
		t.Fatal(err)
	}
	if us, _ := l.State(ctx, tu.Name); us.Exists {
		t.Fatalf("still running: %v", l.log)
	}
}

func TestUnitName(t *testing.T) {
	a, b := UnitName("/home/u/.local/state/iridium"), UnitName("/home/u/.local/state/iridium-test")
	if a == b || !strings.HasPrefix(a, "iridium-tunnel-") || strings.HasPrefix(a, "iridium-hold-") {
		t.Fatalf("%s %s", a, b)
	}
	if UnitName("/home/u/.local/state/iridium/") != a {
		t.Fatal("not cleaned")
	}
}

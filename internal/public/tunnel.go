package public

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/kumoSleeping/iridium/internal/platform"
)

// Tunnel keeps the tunnel that public.json in Dir describes running, as a unit of its own started
// the way the holders are (docs/public.md "隧道"): a restart or an update of the daemon leaves it
// running and the new daemon goes on minding it; one that ends is started again. No public.json,
// no tunnel. It replaces the system services (a LaunchAgent, a systemd user unit) ir public
// installed before 2026-11-30: one still named in public.json is taken down once the tunnel runs
// here (Legacy).
type Tunnel struct {
	Dir      string // Iridium's own cloudflared files (Options.Dir)
	Launcher platform.Launcher
	Name     string // the unit's name: UnitName
	Self     string // this binary, which runs cloudflared for the unit (RunCloudflared)
	// Legacy takes down the system service of that name, as Off once did.
	Legacy func(ctx context.Context, unit string) error
	Every  time.Duration // how often it looks; "" is 5 seconds
	Logf   func(string, ...any)
	// Changed is told when the unit started or went (the page shows whether it runs).
	Changed func()

	mu sync.Mutex // one Check at a time
}

// UnitName names the tunnel's unit for the Iridium whose state directory is state: two Iridiums
// of one account (a test instance) have two.
func UnitName(state string) string {
	h := sha256.Sum256([]byte(filepath.Clean(state)))
	return "iridium-tunnel-" + hex.EncodeToString(h[:4])
}

// Args are the unit's arguments after Self: cloudflared run on the config written by On.
func (t *Tunnel) Args(st State) []string {
	return []string{"tunnel", st.Cloudflared, "tunnel", "--no-autoupdate", "--config", filepath.Join(t.Dir, "config.yml"), "run"}
}

// Run checks now and every Every till ctx ends.
func (t *Tunnel) Run(ctx context.Context) {
	every := t.Every
	if every <= 0 {
		every = 5 * time.Second
	}
	for {
		if err := t.Check(ctx); err != nil && ctx.Err() == nil {
			t.logf("public: tunnel: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		}
	}
}

// Check makes the unit match public.json now: started when there is a tunnel and it is not
// running, stopped (and waited for) when there is none.
func (t *Tunnel) Check(ctx context.Context) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	var st State
	err := readJSON(filepath.Join(t.Dir, "public.json"), &st)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	on := err == nil && st.Tunnel != "" && st.Cloudflared != ""
	if on {
		if _, err := os.Stat(filepath.Join(t.Dir, "config.yml")); err != nil {
			on = false
		}
	}
	us, err := t.Launcher.State(ctx, t.Name)
	if err != nil {
		return err
	}
	if !on {
		if !us.Exists {
			return nil
		}
		t.logf("public: stopping the tunnel")
		if err := t.Launcher.Stop(ctx, t.Name); err != nil {
			return err
		}
		err := t.gone(ctx)
		t.changed()
		return err
	}
	if !us.Exists {
		t.logf("public: starting the tunnel to %s", st.Host)
		u := platform.Unit{Name: t.Name, Argv: append([]string{t.Self}, t.Args(st)...), StopTimeout: 10 * time.Second}
		if err := t.Launcher.Start(ctx, u); err != nil {
			return err
		}
		t.changed()
	}
	// The old system service: down once this one runs (both may serve the tunnel a moment, as
	// Cloudflare lets several connectors), and no longer named.
	if st.Unit != "" && t.Legacy != nil {
		if err := t.Legacy(ctx, st.Unit); err != nil {
			return err
		}
		t.logf("public: took the old service %s down; the tunnel runs as %s", st.Unit, t.Name)
		st.Unit = ""
		return writeJSON(filepath.Join(t.Dir, "public.json"), st)
	}
	return nil
}

// Running says whether the tunnel's unit runs.
func (t *Tunnel) Running(ctx context.Context) bool {
	us, err := t.Launcher.State(ctx, t.Name)
	return err == nil && us.Exists
}

// gone waits till the unit no longer exists (10 seconds at most).
func (t *Tunnel) gone(ctx context.Context) error {
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); {
		us, err := t.Launcher.State(ctx, t.Name)
		if err != nil {
			return err
		}
		if !us.Exists {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	return errors.New("the tunnel did not stop")
}

func (t *Tunnel) changed() {
	if t.Changed != nil {
		t.Changed()
	}
}

func (t *Tunnel) logf(format string, a ...any) {
	if t.Logf != nil {
		t.Logf(format, a...)
	}
}

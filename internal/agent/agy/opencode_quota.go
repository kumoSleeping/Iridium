package agy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"time"

	"github.com/kumoSleeping/iridium/internal/agent"
	"github.com/kumoSleeping/iridium/internal/api"
)

const goProvider = "opencode-go"

// RestoreQuotaCommand handles a daemon restart with ACP still running, where
// Spawn did not run and the configured executable need not be on PATH.
func (d *Driver) RestoreQuotaCommand(o agent.SpawnOptions) error {
	if !d.openCode {
		return nil
	}
	env := agent.ForeignEnv(o.Env)
	argv, err := o.Command(d.program(), env)
	d.mu.Lock()
	d.usage, d.usageEnv = argv, env
	d.mu.Unlock()
	return err
}

// OpenCodeQuota needs only the login, not an ACP server or session.
func OpenCodeQuota(ctx context.Context, o agent.SpawnOptions) (*agent.Usage, error) {
	env := agent.ForeignEnv(o.Env)
	argv, err := o.Command("opencode", env)
	if err != nil {
		return nil, err
	}
	return readGoQuota(ctx, argv, env)
}

func (d *Driver) openCodeQuota(ctx context.Context) (*agent.Usage, error) {
	d.mu.Lock()
	argv, env := d.usage, d.usageEnv
	d.mu.Unlock()
	return readGoQuota(ctx, argv, env)
}

func readGoQuota(ctx context.Context, argv, env []string) (*agent.Usage, error) {
	if len(argv) == 0 {
		return nil, agent.ErrUnsupported
	}
	// Ask only for Go, using the same CLI and profile as ACP. Never log the export.
	cmd := exec.CommandContext(ctx, argv[0], append(argv[1:len(argv):len(argv)], "auth", "export", goProvider)...)
	cmd.Dir, cmd.Env = os.TempDir(), env
	cmd.WaitDelay = 2 * time.Second
	noWindow(cmd)
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, errors.New("OpenCode Go credential lookup failed")
	}
	key := goKey(out)
	if key == "" {
		return nil, agent.ErrUnsupported
	}
	return fetchGoQuota(ctx, key, nil)
}

func goKey(out []byte) string {
	var entries []struct {
		IntegrationID string
		Active        bool
		Value         struct{ Type, Key string }
	}
	if json.Unmarshal(out, &entries) == nil {
		for _, entry := range entries {
			if entry.Active && entry.IntegrationID == goProvider && entry.Value.Type == "key" {
				return entry.Value.Key
			}
		}
	}
	return ""
}

// https://opencode.ai/docs/console/go/#usage
func fetchGoQuota(ctx context.Context, key string, transport http.RoundTripper) (*agent.Usage, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://opencode.ai/inference/go/v1/usage", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	client := http.Client{Transport: transport, Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("OpenCode Go usage: HTTP %d", res.StatusCode)
	}
	var data struct {
		Usage map[string]struct {
			Percent  *float64
			ResetsAt time.Time
		}
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&data); err != nil {
		return nil, errors.New("invalid OpenCode Go usage response")
	}
	u := &agent.Usage{QuotaProvider: goProvider, Plan: "Go"}
	for _, name := range []string{"rolling", "weekly", "monthly"} {
		w, ok := data.Usage[name]
		if !ok {
			continue
		}
		if w.Percent == nil || *w.Percent < 0 || *w.Percent > 100 {
			return nil, errors.New("invalid OpenCode Go usage window")
		}
		if name == "rolling" {
			name = "session"
		}
		window := api.QuotaWindow{Group: name, Percent: *w.Percent}
		if !w.ResetsAt.IsZero() {
			window.ResetsAt = w.ResetsAt.UnixMilli()
		}
		u.Windows = append(u.Windows, window)
	}
	if len(u.Windows) == 0 {
		return nil, errors.New("missing OpenCode Go usage windows")
	}
	u.Partial = len(u.Windows) < 3
	return u, nil
}

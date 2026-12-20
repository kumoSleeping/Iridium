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
func (d *Driver) RestoreQuotaCommand(o agent.SpawnOptions) {
	if !d.openCode {
		return
	}
	env := agent.ForeignEnv(o.Env)
	argv, _ := o.Command(d.program(), env)
	d.mu.Lock()
	d.usage, d.usageEnv = argv, env
	d.mu.Unlock()
}

func (d *Driver) openCodeQuota(ctx context.Context) (*agent.Usage, error) {
	d.mu.Lock()
	argv, env := d.usage, d.usageEnv
	d.mu.Unlock()
	if len(argv) == 0 {
		return nil, agent.ErrUnsupported
	}
	// Ask only for Go, using the same CLI and profile as ACP. Never log the export.
	cmd := exec.CommandContext(ctx, argv[0], append(argv[1:len(argv):len(argv)], "auth", "export", goProvider)...)
	cmd.Dir, cmd.Env = os.TempDir(), env
	noWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return nil, agent.ErrUnsupported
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
			Percent  *int
			ResetsAt time.Time
		}
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&data); err != nil {
		return nil, errors.New("invalid OpenCode Go usage response")
	}
	u := &agent.Usage{QuotaProvider: goProvider}
	for _, name := range []string{"rolling", "weekly", "monthly"} {
		w := data.Usage[name]
		if w.Percent == nil || *w.Percent < 0 || *w.Percent > 100 || w.ResetsAt.IsZero() {
			return nil, errors.New("invalid OpenCode Go usage window")
		}
		if name == "rolling" {
			name = "session"
		}
		u.Windows = append(u.Windows, api.QuotaWindow{Group: name, Percent: float64(*w.Percent), ResetsAt: w.ResetsAt.UnixMilli()})
	}
	return u, nil
}

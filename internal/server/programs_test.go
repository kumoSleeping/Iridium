package server

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/installer"
	"github.com/kumoSleeping/iridium/internal/session"
)

func TestProgramJobs(t *testing.T) {
	t.Parallel()
	l := start(t)
	e := installer.New(t.TempDir(), []string{"PATH="})
	e.Run = func(context.Context, string, ...string) (string, error) { return "1.2.3", nil }
	release := make(chan struct{})
	defer close(release)
	e.Fetch = func(ctx context.Context, _ string) (io.ReadCloser, error) {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-release:
			return io.NopCloser(strings.NewReader(`{"version":"2.0.0"}`)), nil
		}
	}
	l.s.programs.engine = e
	path := "/v1/internal/harness"
	req := programRequest{Agent: api.AgentClaude, Action: "check"}
	l.want(400, "web", "POST", path, programRequest{Agent: req.Agent, Action: "exec"}, nil)
	for _, bad := range []programRequest{
		{Agent: api.AgentClaude, Action: "addon-install", Addon: "usage"},
		{Agent: api.AgentPi, Action: "addon-install", Addon: "other"},
		{Agent: api.AgentDsh, Action: "addon-remove"},
		{Agent: api.AgentPi, Action: "uninstall", Addon: "usage"},
	} {
		l.want(400, "web", "POST", path, bad, nil)
	}
	l.want(202, "web", "POST", path, req, nil)
	l.want(409, "web", "POST", path, req, nil)
	// A foreground request must not wait on the registry.
	var rows []programState
	l.want(200, "web", "GET", path, nil, &rows)
	if len(rows) == 0 {
		t.Fatal("no program rows")
	}
	l.s.programs.mu.Lock()
	running := l.s.programs.rows[req.Agent].Running
	l.s.programs.mu.Unlock()
	if running != "check" {
		t.Fatal(running)
	}
	select {
	case release <- struct{}{}:
	case <-time.After(5 * time.Second):
		t.Fatal("check did not reach fake registry")
	}
}

func makeAgyArchive(t *testing.T, script string) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	data := []byte(script)
	if err := tw.WriteHeader(&tar.Header{
		Name:     "antigravity",
		Mode:     0o755,
		Size:     int64(len(data)),
		Typeflag: tar.TypeReg,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	raw := buf.Bytes()
	sum := sha512.Sum512(raw)
	return raw, hex.EncodeToString(sum[:])
}

func TestProgramUpgradeWarmsChoices(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fake agy CLI")
	}
	home := t.TempDir()
	bin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	agyPath := filepath.Join(bin, "agy")
	v1Script := `#!/bin/sh
if [ "$1" = "--version" ]; then echo "1.5.9"; exit 0; fi
cat <<'EOF'
{"conversation_id":"","status":"SUCCESS","command":{"name":"models","data":{"models":[
  {"id":"old-flash-low","label":"Old Flash (Low)"},
  {"id":"old-flash-high","label":"Old Flash (High)"}
]}}}
EOF
`
	if err := os.WriteFile(agyPath, []byte(v1Script), 0o755); err != nil {
		t.Fatal(err)
	}

	s, cfg, work := setupWith(t, func(o *session.Options) {
		delete(o.Config.Programs, "agy")
		o.Config.Path = bin + string(os.PathListSeparator) + os.Getenv("PATH")
	})
	l := serveLive(t, s, cfg, work, nil)

	// 1. Pre-upgrade: ?probe=1 populates choices:agy: and Manager's 10-min probe cache via DirectModels.
	var pre api.AgentChoices
	l.want(200, "web", "GET", "/v1/internal/agents/agy/choices?probe=1", nil, &pre)
	if len(pre.Models) != 1 || pre.Models[0].Value != "old-flash" {
		t.Fatalf("pre-upgrade choices = %+v, want [old-flash]", pre)
	}

	// 2. Upgrade agy via POST /v1/internal/harness to v2.0.0 with new models.
	v2Script := `#!/bin/sh
if [ "$1" = "--version" ]; then echo "2.0.0"; exit 0; fi
cat <<'EOF'
{"conversation_id":"","status":"SUCCESS","command":{"name":"models","data":{"models":[
  {"id":"gemini-4-neon-low","label":"Gemini Neon (Low)"},
  {"id":"gemini-4-neon-high","label":"Gemini Neon (High)"},
  {"id":"gemini-4-hydrogen-low","label":"Gemini Hydrogen (Low)"},
  {"id":"gemini-4-hydrogen-high","label":"Gemini Hydrogen (High)"}
]}}}
EOF
`
	archive, sha := makeAgyArchive(t, v2Script)
	archiveURL := "https://storage.googleapis.com/antigravity-public/antigravity-cli/2.0.0/agy.tar.gz"
	manifestJSON, _ := json.Marshal(map[string]string{
		"Version": "2.0.0",
		"URL":     archiveURL,
		"SHA512":  sha,
	})

	e := installer.New(home, []string{"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH")})
	e.Fetch = func(_ context.Context, url string) (io.ReadCloser, error) {
		if url == archiveURL {
			return io.NopCloser(bytes.NewReader(archive)), nil
		}
		return io.NopCloser(bytes.NewReader(manifestJSON)), nil
	}
	l.s.programs.engine = e

	l.want(202, "web", "POST", "/v1/internal/harness", programRequest{Agent: api.AgentAgy, Action: "upgrade"}, nil)

	// 3. Wait for upgrade job and background pre-warm to finish; non-probing GET /choices must
	// serve the new v2.0.0 models with gemini-4-hydrogen marked default (zero sessions started).
	deadline := time.Now().Add(10 * time.Second)
	var post api.AgentChoices
	for time.Now().Before(deadline) {
		l.want(200, "web", "GET", "/v1/internal/agents/agy/choices", nil, &post)
		if len(post.Models) == 2 && !post.Stale && !post.Refreshing {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if len(post.Models) != 2 || post.Models[0].Value != "gemini-4-neon" || post.Models[1].Value != "gemini-4-hydrogen" || !post.Models[1].Default {
		t.Fatalf("post-upgrade warmed choices = %+v, want [gemini-4-neon, gemini-4-hydrogen(default)]", post)
	}
}

package connectscript_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/kumoSleeping/iridium/internal/connectscript"
	"github.com/kumoSleeping/iridium/internal/remote"
)

// Run the real script under a temporary HOME with a fake user service manager.
// Old installations only speak run. New ones must work with the shell disabled.
func TestUnregisterLinux(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux services")
	}
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 unavailable")
	}
	for _, mode := range []string{"current", "legacy"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			state := filepath.Join(dir, ".local/share/iridium-connect")
			units := filepath.Join(dir, ".config/systemd/user")
			wants := filepath.Join(units, "default.target.wants")
			for _, d := range []string{state, wants} {
				if err := os.MkdirAll(d, 0700); err != nil {
					t.Fatal(err)
				}
			}
			write := func(path, data string) {
				t.Helper()
				if err := os.WriteFile(path, []byte(data), 0700); err != nil {
					t.Fatal(err)
				}
			}
			hub := &remote.Hub{}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hub.Serve(w, r, "pc", "pc") }))
			defer srv.Close()
			script, err := connectscript.Render("agent.py", srv.URL)
			if err != nil {
				t.Fatal(err)
			}
			agent := filepath.Join(state, "agent.py")
			cfg := filepath.Join(state, "123456abcdef.json")
			unit := filepath.Join(units, "iridium-connect-123456abcdef.service")
			other := filepath.Join(units, "iridium-connect-111111111111.service")
			link := filepath.Join(wants, filepath.Base(unit))
			legacy := mode == "legacy"
			data, _ := json.Marshal(map[string]any{"url": srv.URL, "token": "test", "shell": legacy})
			write(cfg, string(data))
			src := string(script)
			if legacy {
				src = strings.Replace(src, `"service.unregister", `, "", 1)
			}
			write(agent, src)
			write(other, "untouched")
			write(unit, "ExecStart=/bin/other\n")
			if err := os.Symlink(unit, link); err != nil {
				t.Fatal(err)
			}
			write(filepath.Join(dir, "systemctl"), `#!/bin/sh
set -eu
[ "$1" = "--user" ] || exit 1
case "$2" in
disable) [ "$3" = iridium-connect-123456abcdef.service ] && rm "$HOME/.config/systemd/user/default.target.wants/$3" ;;
daemon-reload) exit 0 ;;
*) exit 1 ;;
esac
`)
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, py, agent, "run", cfg)
			cmd.Env = append(os.Environ(), "HOME="+dir, "XDG_DATA_HOME=", "PATH="+dir+":"+os.Getenv("PATH"))
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() { cancel(); _ = cmd.Wait() }()
			mc := hub.Machine("pc")
			if _, ok := mc.Await(ctx, 10*time.Second); !ok {
				t.Fatal("no connection")
			}
			if err := mc.UnregisterService(ctx, legacy); err == nil {
				t.Fatal("removed a different job with the same name")
			}
			write(unit, "ExecStart="+py+" "+agent+" run "+cfg+"\n")
			if legacy && mc.UnregisterService(ctx, false) == nil {
				t.Fatal("legacy command ran without permission")
			}
			for range 2 {
				if err := mc.UnregisterService(ctx, legacy); err != nil {
					t.Fatal(err)
				}
			}
			for _, p := range []string{unit, link} {
				if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("still registered: %s (%v)", p, err)
				}
			}
			if b, err := os.ReadFile(other); err != nil || string(b) != "untouched" {
				t.Fatal("changed an unrelated service")
			}
		})
	}
}

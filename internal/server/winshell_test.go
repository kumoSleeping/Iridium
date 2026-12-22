//go:build linux || darwin

package server

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/config"
	"github.com/kumoSleeping/iridium/internal/remote"
	"github.com/kumoSleeping/iridium/internal/remote/executor"
	"github.com/kumoSleeping/iridium/internal/session"
)

// ir sh, ir cmd, ir ps (kumo, 2026-12-08): a Windows computer takes cmd or ps, any other sh; the
// other is refused, saying which to use. ps at a Windows computer from before ir ps is refused
// too (it would run the line by cmd.exe). The Windows computers here are played on this system:
// what they are asked to run cannot start, and says what it was.
func TestTermRunShells(t *testing.T) {
	quickTerms(t)
	hub := &remote.Hub{}
	s, cfg, work := setupWith(t, func(o *session.Options) { o.Remote = hub })
	l := serveLive(t, s, cfg, work, func(s *Server, _ config.Config, _ string) { s.Remote = hub; s.WatchMachines() })
	join := func(name string, o executor.Options) {
		t.Helper()
		tok := l.newApp(name)
		l.mine(tok.App.ID)
		o.URL, o.Token, o.State, o.Logf = "ws"+strings.TrimPrefix(l.base, "http")+"/v1/internal/exec", tok.Token, filepath.Join(t.TempDir(), "state"), t.Logf
		// Nothing of Windows on its PATH: no pwsh.
		o.Env = []string{"PATH=" + t.TempDir(), "HOME=" + t.TempDir()}
		exe, err := executor.New(o)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { _ = exe.Run(ctx); close(done) }()
		t.Cleanup(func() { cancel(); <-done; exe.Close() })
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			if _, ok := hub.Machine(tok.App.ID).Hello(); ok {
				return
			}
			if time.Now().After(deadline) {
				t.Fatal("no executor")
			}
		}
	}
	join("win", executor.Options{Shell: true, OS: "windows"})
	join("oldwin", executor.Options{Shell: true, OS: "windows", NoRunPS: true})
	join("pc", executor.Options{Shell: true})

	refused := func(req api.TermRun, status int, code, says string) {
		t.Helper()
		var e api.Error
		if st := l.do("socket", "POST", "/v1/internal/terms/run", req, &e); st != status || e.Code != code || !strings.Contains(e.Message, says) {
			t.Errorf("%+v: %d %+v", req, st, e)
		}
	}
	ran := func(req api.TermRun, says string) {
		t.Helper()
		var sc api.TermScreen
		l.want(200, "socket", "POST", "/v1/internal/terms/run", req, &sc)
		if sc.Running || sc.Term != "" || !strings.Contains(sc.Error, says) {
			t.Errorf("%+v: %+v", req, sc)
		}
	}

	// At Windows: no sh, a line or a shell.
	refused(api.TermRun{Computer: atRef("win"), Line: "dir"}, 422, "use_cmd_or_ps", "ir cmd "+atRef("win")+" -- <command line> runs it by cmd.exe, ir ps "+atRef("win")+" -- <command line> by PowerShell")
	refused(api.TermRun{Computer: atRef("win"), Line: "dir", With: "sh"}, 422, "use_cmd_or_ps", atRef("win")+" is Windows")
	refused(api.TermRun{Computer: atRef("win"), Shell: true}, 422, "use_cmd_or_ps", atRef("win")+" is Windows")
	// cmd and ps: run there by cmd.exe, by Windows PowerShell (no pwsh there).
	ran(api.TermRun{Computer: atRef("win"), Line: "dir", With: "cmd"}, `"cmd.exe"`)
	ran(api.TermRun{Computer: atRef("win"), Line: "Get-Date", With: "ps"}, `"powershell.exe"`)
	// Past Windows' limit on a command line: refused, said how long.
	refused(api.TermRun{Computer: atRef("win"), Line: strings.Repeat("x", 8192), With: "cmd"}, 422, "line_too_long", "the command line is 8192 characters: ir cmd takes at most 8191")
	refused(api.TermRun{Computer: atRef("win"), Line: strings.Repeat("x", 11801), With: "ps"}, 422, "line_too_long", "ir ps takes at most 11800")
	ran(api.TermRun{Computer: atRef("win"), Line: strings.Repeat("x", 11800), With: "ps"}, `"powershell.exe"`)
	// One from before ir ps: cmd as it always ran, ps refused.
	ran(api.TermRun{Computer: atRef("oldwin"), Line: "dir", With: "cmd"}, `"cmd.exe"`)
	refused(api.TermRun{Computer: atRef("oldwin"), Line: "Get-Date", With: "ps"}, 422, "ps_unsupported", "the Iridium at "+atRef("oldwin")+" is older")
	// Not Windows: no cmd, no ps; sh as ever.
	refused(api.TermRun{Computer: atRef("pc"), Line: "ls", With: "cmd"}, 422, "use_sh", atRef("pc")+" is not Windows (")
	refused(api.TermRun{Computer: atRef("pc"), Line: "ls", With: "ps"}, 422, "use_sh", "ir sh "+atRef("pc")+" -- <command line>")
	refused(api.TermRun{Computer: atRef(""), Line: "ls", With: "cmd"}, 422, "use_sh", "is not Windows")
	var sc api.TermScreen
	l.want(200, "socket", "POST", "/v1/internal/terms/run", api.TermRun{Computer: atRef("pc"), Line: "echo sh-$((1+1))", With: "sh"}, &sc)
	if sc.Text != "sh-2" || sc.Exit == nil || *sc.Exit != 0 {
		t.Errorf("sh at pc: %+v", sc)
	}
	// Noninteractive callers need the two output streams and a final exit.
	var pipes api.TermScreen
	l.want(200, "socket", "POST", "/v1/internal/terms/run?pipes=1", api.TermRun{
		Computer: atRef("pc"), Line: "echo out; echo err >&2; exit 7",
	}, &pipes)
	if pipes.Text != "out\n" || pipes.Stderr != "err\n" || pipes.Exit == nil || *pipes.Exit != 7 || pipes.Running {
		t.Errorf("pipes at pc: %+v", pipes)
	}
	// What is not a shell, and cmd or ps with nothing to run.
	refused(api.TermRun{Computer: atRef("win"), Line: "ls", With: "bash"}, 400, "bad_request", "with: sh, cmd or ps")
	refused(api.TermRun{Computer: atRef("win"), Shell: true, With: "cmd"}, 400, "bad_request", "no command")
	// The places named where one is not found say which are Windows.
	refused(api.TermRun{Computer: atRef("nowhere"), Line: "id"}, 422, "no_such_computer", atRef("win")+" (Windows: ir cmd, ir ps)")

	// This Iridium's own computer on Windows: no sh at host.
	was := hostOS
	hostOS = "windows"
	t.Cleanup(func() { hostOS = was })
	refused(api.TermRun{Computer: atRef(""), Line: "dir"}, 422, "use_cmd_or_ps", "is Windows")
	refused(api.TermRun{Computer: atRef("nowhere"), Line: "id"}, 422, "no_such_computer", "Yours to use: "+atRef("")+" (Windows: ir cmd, ir ps), ")
}

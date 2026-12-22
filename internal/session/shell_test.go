package session

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/cmdline"
	"github.com/kumoSleeping/iridium/internal/config"
	"github.com/kumoSleeping/iridium/internal/hold"
	"github.com/kumoSleeping/iridium/internal/platform"
	"github.com/kumoSleeping/iridium/internal/remote"
	"github.com/kumoSleeping/iridium/internal/remote/executor"
	"github.com/kumoSleeping/iridium/internal/remote/wire"
)

// shellAll reads run until it is done: all its output and its end.
func shellAll(t *testing.T, m *Manager, run string) (string, api.ShellOutput) {
	t.Helper()
	var b strings.Builder
	var from int64
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		out, err := m.ShellRead(run, from)
		if err != nil {
			t.Fatal(err)
		}
		b.WriteString(out.Data)
		from = out.Next
		if out.Done {
			return b.String(), out
		}
	}
	t.Fatalf("%s did not end: %q", run, b.String())
	return "", api.ShellOutput{}
}

// runAll reads run to its end: all it wrote, and how it ended.
func runAll(t *testing.T, run Run) (string, *wire.RunExit) {
	t.Helper()
	ctx, cancel := context.WithTimeout(bg, 10*time.Second)
	defer cancel()
	var b strings.Builder
	for {
		ev, err := run.Next(ctx)
		if err != nil {
			t.Fatalf("%s: %v (so far %q)", run.ID(), err, b.String())
		}
		b.WriteString(ev.Data)
		if ev.Gone {
			t.Fatalf("%s: its connection ended", run.ID())
		}
		if ev.Exit != nil {
			return b.String(), ev.Exit
		}
	}
}

// A command line at a computer: its $ waits for one just gone to come back (as ir sh and a
// terminal do); ir sh's run to its end reads the same here, at an executor that speaks run, and
// at one that does not (a holder there).
func TestShellAtAComputer(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("sh")
	}
	hub := &remote.Hub{Logf: t.Logf}
	far := t.TempDir()
	r := newRig(t, func(_ *config.Config, o *Options) {
		o.Remote = hub
	})
	r.m.SetChannels(nil, func(id string) (api.Session, bool) {
		if id == "far" {
			return api.Session{ID: "far", Channel: true, Computer: "m", Cwd: far}, true
		}
		return api.Session{}, false
	})
	join := func(id string, o executor.Options) *executor.Executor {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) { hub.Serve(w, req, id, id) }))
		t.Cleanup(srv.Close)
		o.URL, o.Token, o.State, o.Logf, o.Shell = "ws"+strings.TrimPrefix(srv.URL, "http"), "tok", t.TempDir(), t.Logf, true
		exe, err := executor.New(o)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(bg)
		done := make(chan struct{})
		go func() { _ = exe.Run(ctx); close(done) }()
		t.Cleanup(func() { cancel(); <-done; exe.Close() })
		waitFor(t, id+" connected", func() bool { _, ok := hub.Machine(id).Hello(); return ok })
		return exe
	}
	m := join("m", executor.Options{})
	join("old", executor.Options{NoRun: true})

	was, _ := hub.Machine("m").Conn()
	m.Drop()
	<-was.Done()
	waitFor(t, "m gone", func() bool { _, ok := hub.Machine("m").Hello(); return !ok })
	st, err := r.m.Shell(bg, "far", "echo back", "")
	if err != nil {
		t.Fatalf("$ at a computer coming back: %v", err)
	}
	if out, end := shellAll(t, r.m, st.Run); out != "back\n" || end.Code == nil || *end.Code != 0 {
		t.Errorf("$ there: %q %+v", out, end)
	}

	for _, at := range []string{"", "m", "old"} {
		run, err := r.m.RunLine(bg, at, "", "echo plain; exit 4", far)
		if err != nil {
			t.Fatalf("at %q: %v", at, err)
		}
		if _, held := run.(*heldRun); held != (at != "m") {
			t.Errorf("at %q: run %T", at, run)
		}
		if out, end := runAll(t, run); out != "plain\n" || end.Code == nil || *end.Code != 4 {
			t.Errorf("at %q: %q %+v", at, out, end)
		}
	}
}

// The argv of a command line run as a holder: sh with its stderr in its stdout; on Windows
// cmd.exe, or PowerShell for ir ps (Windows PowerShell at another computer, where no PATH is
// looked at from here).
func TestShellArgv(t *testing.T) {
	if got := shellArgv("linux", "", "echo hi", false); !slices.Equal(got, []string{"/bin/sh", "-c", "exec 2>&1\necho hi"}) {
		t.Errorf("linux: %q", got)
	}
	for _, with := range []string{"", cmdline.Cmd} {
		if got := shellArgv("windows", with, "dir", false); !slices.Equal(got, []string{"cmd.exe", "/d", "/s", "/c", "dir"}) {
			t.Errorf("windows %q: %q", with, got)
		}
	}
	got := shellArgv("windows", cmdline.PS, "Get-Date", false)
	if got[0] != "powershell.exe" || got[len(got)-2] != "-Command" {
		t.Fatalf("windows ps: %q", got)
	}
	if script, err := cmdline.Unwrap(got[len(got)-1]); err != nil || !strings.Contains(script, "\nGet-Date\n") {
		t.Errorf("windows ps runs %q %v", script, err)
	}
}

func TestShellNoStdinEOFAndOrphanSweep(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("sh")
	}
	r := newRig(t, nil)

	// 1. Bare `head -20` without stdin arguments must immediately see EOF instead of hanging forever.
	run, err := r.m.RunLine(bg, "", "", "head -20; echo done-eof", t.TempDir())
	if err != nil {
		t.Fatalf("RunLine(head): %v", err)
	}
	if out, end := runAll(t, run); out != "done-eof\n" || end.Code == nil || *end.Code != 0 {
		t.Fatalf("RunLine(head) = %q %+v", out, end)
	}

	// 2. An orphaned running sh-* holder left behind by a prior daemon must be stopped and cleaned up by sweepShellDirs.
	orphanRun := "sh-deadbeef0123"
	orphanUnit := r.m.o.UnitPrefix + orphanRun
	orphanDir := r.m.HoldDir(orphanUnit)
	if err := hold.Prepare(orphanDir, hold.Spec{
		Argv:        []string{"/bin/sh", "-c", "sleep 60"},
		Env:         os.Environ(),
		Cwd:         t.TempDir(),
		StopGraceMS: 500,
		NoStdin:     true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := r.m.o.Launcher.Start(bg, platform.Unit{
		Name:        orphanUnit,
		Argv:        []string{r.m.o.Exe, "hold", orphanDir},
		StopPost:    []string{r.m.o.Exe, "hold", "--stop-post", orphanDir},
		StopTimeout: 3 * time.Second,
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = r.m.o.Launcher.Kill(bg, orphanUnit, "KILL", false)
		_ = os.RemoveAll(orphanDir)
	})
	waitFor(t, "orphan holder alive", func() bool { return hold.Alive(orphanDir) })

	r.m.sweepShellDirs()
	waitFor(t, "orphan sh-* stopped and directory removed", func() bool {
		_, err := os.Stat(filepath.Join(orphanDir, hold.FileSpec))
		return os.IsNotExist(err) && !hold.Alive(orphanDir)
	})
}

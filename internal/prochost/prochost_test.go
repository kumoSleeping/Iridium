package prochost

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kumoSleeping/iridium/internal/hold"
	"github.com/kumoSleeping/iridium/internal/platform"
	"github.com/kumoSleeping/iridium/internal/procmon"
)

func TestMain(m *testing.M) {
	if len(os.Args) >= 2 && os.Args[1] == "hold" {
		os.Exit(hold.Main(os.Args[2:]))
	}
	if len(os.Args) >= 3 && os.Args[1] == "fake-proc" {
		runFakeProc(os.Args[2:])
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func runFakeProc(args []string) {
	mode := args[0]
	switch mode {
	case "stay":
		fmt.Println("ready stdout")
		fmt.Fprintln(os.Stderr, "ready stderr")
		if v := os.Getenv("TEST_CUSTOM_ENV"); v != "" {
			fmt.Println("env=" + v)
		}
		if v := os.Getenv("PORT"); v != "" {
			fmt.Println("port=" + v)
		}
		if v := os.Getenv("IRIDIUM_DAEMON_SECRET_LEAK_CHECK"); v != "" {
			fmt.Println("leaked=" + v)
		}
		// Never reads stdin (simulating a web server); exits only on SIGTERM/SIGKILL.
		time.Sleep(time.Hour)
	case "noisy":
		// Emit ~10 KB of numbered lines to trigger log rotation when MaxLogBytes is small.
		for i := 1; i <= 300; i++ {
			fmt.Printf("line-%04d-%s\n", i, strings.Repeat("x", 32))
		}
		time.Sleep(time.Hour)
	case "fail-once":
		marker := args[1]
		if _, err := os.Stat(marker); errors.Is(err, os.ErrNotExist) {
			_ = os.WriteFile(marker, []byte("1"), 0o600)
			fmt.Fprintln(os.Stderr, "boom first run")
			os.Exit(2)
		}
		fmt.Println("second run ok")
		time.Sleep(time.Hour)
	case "leaky":
		// Spawn a grandchild that inherits stdout/stderr and stays alive, then exit 3 immediately.
		pidFile := args[1]
		child := exec.Command(os.Args[0], "fake-proc", "sleep")
		child.Stdout = os.Stdout
		child.Stderr = os.Stderr
		if err := child.Start(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(4)
		}
		_ = os.WriteFile(pidFile, []byte(strconv.Itoa(child.Process.Pid)), 0o600)
		fmt.Println("parent exiting")
		os.Exit(3)
	case "sleep":
		time.Sleep(time.Hour)
	case "console":
		fmt.Println("console-ready")
		if v := os.Getenv("INJECTED_SECRET"); v != "" {
			fmt.Println("secret-len=" + strconv.Itoa(len(v)))
		}
		sc := bufio.NewScanner(os.Stdin)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			fmt.Println("echo:" + line)
			if line == "quit-now" {
				fmt.Println("graceful-bye")
				os.Exit(0)
			}
		}
		os.Exit(0)
	case "fail-fast":
		fmt.Fprintln(os.Stderr, "startup fatal error: missing config")
		os.Exit(7)
	case "health-recover":
		// First start stays alive without binding PORT (simulating a hung/deadlocked service).
		// Second start binds 127.0.0.1:$PORT and writes a fake cgroup directory path into $IRIDIUM_PROC_DIR/cid.
		marker := args[1]
		cgDir := args[2]
		if _, err := os.Stat(marker); errors.Is(err, os.ErrNotExist) {
			_ = os.WriteFile(marker, []byte("1"), 0o600)
			fmt.Println("hung-first-run")
			time.Sleep(time.Hour)
		}
		if pdir := os.Getenv("IRIDIUM_PROC_DIR"); pdir != "" && cgDir != "" {
			_ = os.WriteFile(filepath.Join(pdir, "cid"), []byte(cgDir+"\n"), 0o600)
		}
		ln, err := net.Listen("tcp", "127.0.0.1:"+os.Getenv("PORT"))
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(5)
		}
		defer ln.Close()
		fmt.Println("healthy-second-run")
		for {
			c, err := ln.Accept()
			if err != nil {
				time.Sleep(50 * time.Millisecond)
				continue
			}
			_ = c.Close()
		}
	}
}

func waitUntil(t *testing.T, desc string, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

func TestServiceLifecycleFastStopAndEnvIsolation(t *testing.T) {
	t.Setenv("IRIDIUM_DAEMON_SECRET_LEAK_CHECK", "must-not-leak")
	dir := t.TempDir()
	l := &platform.Direct{}
	m, err := New(Options{
		Dir:        filepath.Join(dir, "procs"),
		Launcher:   l,
		Exe:        os.Args[0],
		UnitPrefix: "iridium-test-proc-",
		Poll:       50 * time.Millisecond,
		Procmon:    procmon.Options{FastInterval: 100 * time.Millisecond, SlowInterval: 200 * time.Millisecond},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.Start(ctx)
	defer m.Close()

	e, err := m.UpsertService(ctx, ServiceSpec{
		ID:      "demo",
		Name:    "Demo Service",
		Argv:    []string{os.Args[0], "fake-proc", "stay"},
		Cwd:     dir,
		Env:     map[string]string{"TEST_CUSTOM_ENV": "hello42"},
		Port:    18080,
		Restart: RestartNo,
	})
	if err != nil {
		t.Fatalf("UpsertService: %v", err)
	}
	if e.State != "running" || e.PID <= 0 || e.Port != 18080 {
		t.Fatalf("expected running with PID and port, got %+v", e)
	}

	waitUntil(t, "stdout and stderr logs", func() bool {
		out, errLog, _, err := m.Logs("demo", 50, "all")
		return err == nil &&
			strings.Contains(out, "ready stdout") &&
			strings.Contains(out, "env=hello42") &&
			strings.Contains(out, "port=18080") &&
			strings.Contains(errLog, "ready stderr")
	})

	// Verify daemon secrets were NOT inherited into service env or spec.json.
	out, _, _, _ := m.Logs("demo", 50, "out")
	if strings.Contains(out, "must-not-leak") {
		t.Fatalf("daemon secret leaked into service environment: %q", out)
	}
	specRaw, _ := os.ReadFile(filepath.Join(dir, "procs", "demo", hold.FileSpec))
	if strings.Contains(string(specRaw), "must-not-leak") {
		t.Fatalf("daemon secret leaked into hold spec.json")
	}

	// Patching a runtime field (port) while running sets RestartRequired.
	newPort := 19090
	patched, err := m.PatchService(ctx, "demo", ServicePatch{Port: &newPort})
	if err != nil {
		t.Fatalf("PatchService: %v", err)
	}
	if !patched.RestartRequired || patched.Port != 19090 {
		t.Fatalf("expected RestartRequired=true after port patch, got %+v", patched)
	}

	// Upsert with Start=false on a running service preserves WantRunning and keeps RestartRequired.
	noStart := false
	up, err := m.UpsertService(ctx, ServiceSpec{
		ID:      "demo",
		Name:    "Demo Renamed",
		Argv:    []string{os.Args[0], "fake-proc", "stay"},
		Cwd:     dir,
		Env:     map[string]string{"TEST_CUSTOM_ENV": "after-restart"},
		Port:    19090,
		Restart: RestartOnFailure,
		Start:   &noStart,
	})
	if err != nil {
		t.Fatalf("UpsertService(start=false): %v", err)
	}
	if up.State != "running" || !up.RestartRequired {
		t.Fatalf("expected running + RestartRequired on start=false upsert, got %+v", up)
	}

	// Stopping a non-stdin-reading service must be fast (DirectTerm: immediate SIGTERM, << 5s).
	t0 := time.Now()
	stopped, err := m.StopService(ctx, "demo")
	elapsed := time.Since(t0)
	if err != nil {
		t.Fatalf("StopService: %v", err)
	}
	if stopped.State != "stopped" || stopped.RestartRequired {
		t.Fatalf("expected stopped + !RestartRequired, got %+v", stopped)
	}
	if elapsed > 2500*time.Millisecond {
		t.Fatalf("DirectTerm stop took too long (%v); expected immediate SIGTERM", elapsed)
	}

	// Restart brings it back with new env and clears RestartRequired.
	restarted, err := m.RestartService(ctx, "demo")
	if err != nil {
		t.Fatalf("RestartService: %v", err)
	}
	if restarted.State != "running" || restarted.PID <= 0 || restarted.RestartRequired {
		t.Fatalf("expected clean running after restart, got %+v", restarted)
	}
	waitUntil(t, "restarted service picked up updated env", func() bool {
		out, _, _, err := m.Logs("demo", 50, "out")
		return err == nil && strings.Contains(out, "env=after-restart") && strings.Contains(out, "port=19090")
	})

	if err := m.DeleteService(ctx, "demo"); err != nil {
		t.Fatalf("DeleteService: %v", err)
	}
	if _, err := m.Get(ctx, "demo", false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound after delete, got %v", err)
	}
}

func TestLogRotationCapsDiskUsage(t *testing.T) {
	dir := t.TempDir()
	l := &platform.Direct{}
	m, err := New(Options{
		Dir:         filepath.Join(dir, "procs"),
		Launcher:    l,
		Exe:         os.Args[0],
		UnitPrefix:  "iridium-test-proc-",
		MaxLogBytes: 2048,
		Poll:        50 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.Start(ctx)
	defer m.Close()

	_, err = m.UpsertService(ctx, ServiceSpec{
		ID:   "noisy",
		Name: "Noisy",
		Argv: []string{os.Args[0], "fake-proc", "noisy"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = m.DeleteService(ctx, "noisy") }()

	waitUntil(t, "last line written and rotated", func() bool {
		out, _, _, err := m.Logs("noisy", 300, "out")
		return err == nil && strings.Contains(out, "line-0300-")
	})

	outPath := filepath.Join(dir, "procs", "noisy", hold.FileOutLog)
	stCur, err := os.Stat(outPath)
	if err != nil {
		t.Fatal(err)
	}
	stPrev, err := os.Stat(outPath + ".1")
	if err != nil {
		t.Fatalf("expected rotated .1 file: %v", err)
	}
	if stCur.Size() > 2500 || stPrev.Size() > 2500 {
		t.Fatalf("log files exceeded cap: cur=%d prev=%d", stCur.Size(), stPrev.Size())
	}
}

func TestRestartOnFailure(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "failed-once")
	l := &platform.Direct{}
	m, err := New(Options{
		Dir:        filepath.Join(dir, "procs"),
		Launcher:   l,
		Exe:        os.Args[0],
		UnitPrefix: "iridium-test-proc-",
		Poll:       50 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.Start(ctx)
	defer m.Close()

	_, err = m.UpsertService(ctx, ServiceSpec{
		ID:      "flaky",
		Name:    "Flaky",
		Argv:    []string{os.Args[0], "fake-proc", "fail-once", marker},
		Restart: RestartOnFailure,
	})
	if err != nil {
		t.Fatalf("UpsertService: %v", err)
	}
	defer func() { _ = m.DeleteService(ctx, "flaky") }()

	waitUntil(t, "auto-restart succeeded on second run", func() bool {
		out, _, _, err := m.Logs("flaky", 50, "out")
		if err != nil || !strings.Contains(out, "second run ok") {
			return false
		}
		got, err := m.Get(ctx, "flaky", false)
		return err == nil && got.State == "running" && got.PID > 0
	})
}

func TestSourcePullAndReload(t *testing.T) {
	dir := t.TempDir()
	l := &platform.Direct{}
	procsDir := filepath.Join(dir, "procs")
	m, err := New(Options{
		Dir:        procsDir,
		Launcher:   l,
		Exe:        os.Args[0],
		UnitPrefix: "iridium-test-proc-",
		Poll:       50 * time.Millisecond,
		Procmon:    procmon.Options{FastInterval: 100 * time.Millisecond, SlowInterval: 200 * time.Millisecond},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.Start(ctx)

	_, err = m.UpsertService(ctx, ServiceSpec{
		ID:   "keepalive",
		Name: "Keep Alive",
		Argv: []string{os.Args[0], "fake-proc", "stay"},
	})
	if err != nil {
		t.Fatal(err)
	}

	m.AddSource("agents", SourceFunc(func() []External {
		return []External{{
			ID:      "agent:sess-1",
			Name:    "Makiko",
			Kind:    KindAgent,
			Unit:    "iridium-test-sess-1",
			Dir:     dir,
			Session: "sess-1",
			Agent:   "claude",
			PIDs:    func() []int { return []int{os.Getpid()} },
			StateFn: func() string { return "running" },
		}}
	}))

	if _, err := m.StopService(ctx, "agent:sess-1"); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("expected ErrReadOnly on external StopService, got %v", err)
	}

	waitUntil(t, "procmon samples external agent pid", func() bool {
		snap := m.Snapshot(ctx, true)
		for _, p := range snap.Procs {
			if p.ID == "agent:sess-1" && p.Latest.Procs > 0 {
				return true
			}
		}
		return false
	})

	// Close first manager (leaves service running) and reload a second manager on same dir/launcher.
	m.Close()

	m2, err := New(Options{
		Dir:        procsDir,
		Launcher:   l,
		Exe:        os.Args[0],
		UnitPrefix: "iridium-test-proc-",
		Poll:       50 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	m2.Start(ctx)
	defer func() {
		_ = m2.DeleteService(ctx, "keepalive")
		m2.Close()
	}()

	got, err := m2.Get(ctx, "keepalive", false)
	if err != nil {
		t.Fatalf("reloaded Get: %v", err)
	}
	if got.State != "running" || got.PID <= 0 {
		t.Fatalf("expected surviving running service after reload, got %+v", got)
	}
}

func TestMainExitsWithLeakyGrandchild(t *testing.T) {
	dir := t.TempDir()
	grandPIDFile := filepath.Join(dir, "grand.pid")
	l := &platform.Direct{}
	m, err := New(Options{
		Dir:         filepath.Join(dir, "procs"),
		Launcher:    l,
		Exe:         os.Args[0],
		UnitPrefix:  "iridium-test-proc-",
		MaxLogBytes: 4096,
		Poll:        50 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.Start(ctx)
	defer m.Close()

	t.Cleanup(func() {
		if b, err := os.ReadFile(grandPIDFile); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && pid > 0 {
				if p, err := os.FindProcess(pid); err == nil {
					_ = p.Kill()
				}
			}
		}
	})

	_, err = m.UpsertService(ctx, ServiceSpec{
		ID:      "leaky",
		Name:    "Leaky Parent",
		Argv:    []string{os.Args[0], "fake-proc", "leaky", grandPIDFile},
		Restart: RestartNo,
	})
	if err != nil {
		t.Fatalf("UpsertService: %v", err)
	}
	defer func() { _ = m.DeleteService(ctx, "leaky") }()

	// Even though the grandchild holds stdout/stderr open, WaitDelay ensures the holder
	// finishes Wait(), writes exit code 3, and prochost marks the service failed promptly.
	waitUntil(t, "leaky parent exit detected despite open grandchild stdout", func() bool {
		got, err := m.Get(ctx, "leaky", false)
		return err == nil && got.State == "failed" && got.ExitCode != nil && *got.ExitCode == 3
	})
}

func TestConsoleStdinGracefulStopSecretsAndFollow(t *testing.T) {
	dir := t.TempDir()
	l := &platform.Direct{}
	m, err := New(Options{
		Dir:        filepath.Join(dir, "procs"),
		Launcher:   l,
		Exe:        os.Args[0],
		UnitPrefix: "iridium-test-proc-",
		Poll:       50 * time.Millisecond,
		ResolveSecret: func(name string) (string, bool) {
			if name == "INJECTED_SECRET" {
				return "super-secret-value", true
			}
			return "", false
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.Start(ctx)
	defer m.Close()

	e, err := m.UpsertService(ctx, ServiceSpec{
		ID:      "mc-console",
		Name:    "Console Server",
		Mode:    "console",
		Argv:    []string{os.Args[0], "fake-proc", "console"},
		Cwd:     dir,
		StopCmd: "quit-now",
		Secrets: []string{"INJECTED_SECRET"},
		Restart: RestartNo,
	})
	if err != nil {
		t.Fatalf("UpsertService: %v", err)
	}
	if e.State != "running" || e.Mode != "console" {
		t.Fatalf("expected running console service, got %+v", e)
	}
	defer func() { _ = m.DeleteService(ctx, "mc-console") }()

	// Secret value must NEVER be stored in meta.json, only the reference name.
	metaRaw, err := os.ReadFile(filepath.Join(dir, "procs", "mc-console", metaFile))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(metaRaw), "super-secret-value") {
		t.Fatalf("secret plaintext leaked into meta.json: %s", string(metaRaw))
	}

	waitUntil(t, "console ready and secret injected", func() bool {
		out, _, _, err := m.Logs("mc-console", 50, "out")
		return err == nil && strings.Contains(out, "console-ready") && strings.Contains(out, "secret-len=18")
	})

	// FollowLogs receives live lines emitted after SendStdin.
	followCtx, followCancel := context.WithCancel(ctx)
	defer followCancel()
	gotEcho := make(chan string, 8)
	go func() {
		_ = m.FollowLogs(followCtx, "mc-console", 50, func(ch LogChunk) bool {
			if strings.Contains(ch.Text, "echo:hello-mc") {
				select {
				case gotEcho <- ch.Text:
				default:
				}
			}
			return true
		})
	}()

	if err := m.SendStdin(ctx, "mc-console", "hello-mc"); err != nil {
		t.Fatalf("SendStdin: %v", err)
	}
	select {
	case <-gotEcho:
	case <-time.After(4 * time.Second):
		out, _, _, _ := m.Logs("mc-console", 50, "out")
		t.Fatalf("FollowLogs did not receive echo:hello-mc; logs=%q", out)
	}
	followCancel()

	// StopService writes StopCmd ("quit-now") to stdin so the process exits cleanly with code 0.
	stopped, err := m.StopService(ctx, "mc-console")
	if err != nil {
		t.Fatalf("StopService: %v", err)
	}
	if stopped.State != "stopped" {
		t.Fatalf("expected stopped, got %+v", stopped)
	}
	out, _, _, _ := m.Logs("mc-console", 50, "out")
	if !strings.Contains(out, "graceful-bye") {
		t.Fatalf("expected graceful-bye from StopCmd, got logs=%q", out)
	}
}

func TestWaitReadyEarlyCrashReturnsLogs(t *testing.T) {
	dir := t.TempDir()
	l := &platform.Direct{}
	m, err := New(Options{
		Dir:        filepath.Join(dir, "procs"),
		Launcher:   l,
		Exe:        os.Args[0],
		UnitPrefix: "iridium-test-proc-",
		Poll:       50 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.Start(ctx)
	defer m.Close()

	_, err = m.UpsertService(ctx, ServiceSpec{
		ID:      "fastfail",
		Name:    "Fast Fail",
		Argv:    []string{os.Args[0], "fake-proc", "fail-fast"},
		Restart: RestartNo,
	})
	if err != nil {
		t.Fatalf("UpsertService: %v", err)
	}
	defer func() { _ = m.DeleteService(ctx, "fastfail") }()

	ready, logs, err := m.WaitReady(ctx, "fastfail", 4*time.Second)
	if err != nil {
		t.Fatalf("WaitReady err: %v", err)
	}
	if ready {
		t.Fatalf("expected ready=false for crashed service")
	}
	if !strings.Contains(logs, "startup fatal error") {
		t.Fatalf("expected stderr excerpt in WaitReady logs, got %q", logs)
	}
}

func TestDetectProject(t *testing.T) {
	dir := t.TempDir()
	pkg := `{"name":"demo-app","scripts":{"dev":"vite --port 5173","start":"node server.js"}}`
	if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(pkg), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/demo\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "paper-1.21.4.jar"), []byte("fakejar"), 0o600); err != nil {
		t.Fatal(err)
	}

	cands, err := Detect(dir)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	var gotDev, gotGo, gotMC bool
	for _, c := range cands {
		if c.Label == "npm dev" && c.Port == 5173 && c.Mode == "service" {
			gotDev = true
		}
		if c.Source == "go.mod" && c.Mode == "service" {
			gotGo = true
		}
		if c.Source == "paper-1.21.4.jar" && c.Mode == "console" && c.StopCmd == "stop" && c.Port == 25565 {
			gotMC = true
		}
	}
	if !gotDev || !gotGo || !gotMC {
		t.Fatalf("missing expected candidates: gotDev=%v gotGo=%v gotMC=%v all=%+v", gotDev, gotGo, gotMC, cands)
	}
}

func TestStopCmdDoesNotHangWhenChildIgnoresStdin(t *testing.T) {
	dir := t.TempDir()
	l := &platform.Direct{}
	m, err := New(Options{
		Dir:        filepath.Join(dir, "procs"),
		Launcher:   l,
		Exe:        os.Args[0],
		UnitPrefix: "iridium-test-proc-",
		Poll:       50 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.Start(ctx)
	defer m.Close()

	// fake-proc stay never reads stdin; even with a large StopCmd, stop escalates cleanly to SIGTERM.
	_, err = m.UpsertService(ctx, ServiceSpec{
		ID:      "ignore-stdin",
		Name:    "Ignore Stdin",
		Mode:    "console",
		Argv:    []string{os.Args[0], "fake-proc", "stay"},
		StopCmd: strings.Repeat("stop ", 30000), // > 64KB pipe buffer to ensure synchronous write would block
		Restart: RestartNo,
	})
	if err != nil {
		t.Fatalf("UpsertService: %v", err)
	}
	defer func() { _ = m.DeleteService(ctx, "ignore-stdin") }()

	stopped, err := m.StopService(ctx, "ignore-stdin")
	if err != nil {
		t.Fatalf("StopService with full unread stdin StopCmd failed: %v", err)
	}
	if stopped.State != "stopped" {
		t.Fatalf("expected stopped, got %+v", stopped)
	}
}

func TestLogRingTailAndFollow(t *testing.T) {
	r := NewLogRing(64)
	_, _ = r.Write([]byte("line-1\nline-2\nline-3\n"))
	if got := r.Tail(2); !strings.Contains(got, "line-2") || !strings.Contains(got, "line-3") || strings.Contains(got, "line-1") {
		t.Fatalf("unexpected Tail(2): %q", got)
	}
	// Overflow ring to verify bounded retention.
	for i := 0; i < 20; i++ {
		_, _ = r.Write([]byte(fmt.Sprintf("overflow-%02d\n", i)))
	}
	if len(r.Tail(100)) > 64 {
		t.Fatalf("LogRing exceeded maxBytes cap: len=%d", len(r.Tail(100)))
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	gotLive := make(chan string, 4)
	go func() {
		_ = r.Follow(ctx, 5, func(ch LogChunk) bool {
			if strings.Contains(ch.Text, "live-entry") {
				gotLive <- ch.Text
				return false
			}
			return true
		})
	}()
	time.Sleep(20 * time.Millisecond)
	_, _ = r.Write([]byte("live-entry\n"))
	select {
	case <-gotLive:
	case <-time.After(2 * time.Second):
		t.Fatalf("LogRing.Follow did not deliver live-entry")
	}
}

func TestIdleHealthProbeAutoRestartAndCgroupCID(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "hung-once")
	cgDir := filepath.Join(dir, "fake-cgroup")
	if err := os.MkdirAll(cgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	const wantCgMem = 128 << 20
	if err := os.WriteFile(filepath.Join(cgDir, "memory.current"), []byte(strconv.FormatUint(wantCgMem, 10)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cgDir, "pids.current"), []byte("12\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Pick a free ephemeral loopback port.
	probeLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := probeLn.Addr().(*net.TCPAddr).Port
	_ = probeLn.Close()

	l := &platform.Direct{}
	m, err := New(Options{
		Dir:                filepath.Join(dir, "procs"),
		Launcher:           l,
		Exe:                os.Args[0],
		UnitPrefix:         "iridium-test-proc-",
		Poll:               40 * time.Millisecond,
		IdleHealthInterval: 40 * time.Millisecond,
		HealthGrace:        10 * time.Millisecond,
		MaxHealthFails:     2,
		Procmon:            procmon.Options{FastInterval: 60 * time.Millisecond, SlowInterval: 60 * time.Millisecond},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.Start(ctx)
	defer m.Close()

	// Note: we deliberately NEVER call m.TouchActive(...), proving background idle health probes
	// detect the deadlocked service, auto-restart it, and transition healthState to "healthy".
	_, err = m.UpsertService(ctx, ServiceSpec{
		ID:      "selfheal",
		Name:    "Self Heal Container",
		Argv:    []string{os.Args[0], "fake-proc", "health-recover", marker, cgDir},
		Port:    port,
		Health:  "port",
		Restart: RestartOnFailure,
	})
	if err != nil {
		t.Fatalf("UpsertService: %v", err)
	}
	defer func() { _ = m.DeleteService(ctx, "selfheal") }()

	waitUntil(t, "idle health probe auto-restarts hung service and attributes cgroup memory", func() bool {
		got, err := m.Get(ctx, "selfheal", false)
		return err == nil &&
			got.State == "running" &&
			got.HealthState == "healthy" &&
			got.Latest.MemBytes >= wantCgMem &&
			got.Latest.Procs >= 14 // child + holder + 12 cgroup procs
	})
}

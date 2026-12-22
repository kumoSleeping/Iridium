//go:build !windows

package desktop

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDarwinRelaunchHelperWaitsForOldPIDAndKillsWedged(t *testing.T) {
	dir := t.TempDir()
	outFile := filepath.Join(dir, "opened.txt")
	fakeOpen := filepath.Join(dir, "fake-open")
	// Record any arguments passed to open and check that OLD_PID is already dead when open runs.
	script := fmt.Sprintf("#!/bin/sh\nif kill -0 \"$OLD_CHECK_PID\" 2>/dev/null; then\n  echo \"ALIVE $*\" > %q\nelse\n  echo \"EXITED $*\" > %q\nfi\n", outFile, outFile)
	if err := os.WriteFile(fakeOpen, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	// Case 1: old PID exits gracefully after 120ms -> fake-open runs without -n only after old PID is gone.
	oldPid, _ := sleeper(t)
	t.Setenv("OLD_CHECK_PID", fmt.Sprint(oldPid))
	bundle := "/Applications/Iridium Test.app"
	if err := spawnDarwinRelaunchHelper(oldPid, bundle, "app", 40, 50, "0.05", fakeOpen); err != nil {
		t.Fatal(err)
	}
	time.Sleep(120 * time.Millisecond)
	if p, err := os.FindProcess(oldPid); err == nil {
		_ = p.Kill()
	}
	wait(t, func() bool {
		b, err := os.ReadFile(outFile)
		return err == nil && len(b) > 0
	})
	if got := strings.TrimSpace(string(mustRead(t, outFile))); got != "EXITED "+bundle {
		t.Fatalf("graceful relaunch output = %q, want %q", got, "EXITED "+bundle)
	}

	// Case 2: wedged old PID refuses to exit -> helper force-kills at killAt and still launches bundle cleanly.
	_ = os.Remove(outFile)
	wedgedPid, wedgedEnded := sleeper(t)
	t.Setenv("OLD_CHECK_PID", fmt.Sprint(wedgedPid))
	if err := spawnDarwinRelaunchHelper(wedgedPid, bundle, "app", 3, 8, "0.05", fakeOpen); err != nil {
		t.Fatal(err)
	}
	select {
	case <-wedgedEnded:
	case <-time.After(3 * time.Second):
		t.Fatal("wedged process was not force-killed by relaunch helper")
	}
	wait(t, func() bool {
		b, err := os.ReadFile(outFile)
		return err == nil && len(b) > 0
	})
	if got := strings.TrimSpace(string(mustRead(t, outFile))); got != "EXITED "+bundle {
		t.Fatalf("wedged relaunch output = %q, want %q", got, "EXITED "+bundle)
	}
}

func mustRead(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

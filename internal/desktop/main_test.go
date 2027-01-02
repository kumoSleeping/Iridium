package desktop

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/kumoSleeping/iridium/internal/config"
	"github.com/kumoSleeping/iridium/internal/daemon"
	"github.com/kumoSleeping/iridium/internal/platform"
)

// This test binary run again stands for what runs here as processes of their own: with
// IR_TEST_DAEMON a server, its value how far it goes; with IR_TEST_RUNTIME another runtime.
func TestMain(m *testing.M) {
	switch {
	case os.Getenv("IR_TEST_DAEMON") != "":
		os.Exit(testDaemon(os.Getenv("IR_TEST_DAEMON")))
	case os.Getenv("IR_TEST_RUNTIME") != "":
		os.Exit(testRuntime(os.Getenv("IR_TEST_RUNTIME")))
	}
	if len(os.Args) == 3 && os.Args[1] == "test-wrapper" {
		os.Exit(testWrapper(os.Args[2]))
	}
	os.Exit(m.Run())
}

// testDaemon holds the state directory and answers, as iridium serve does, till it is ended. It
// says it is managed unless it is "foreground".
func testDaemon(phase string) int {
	cfg, err := config.Load(os.Getenv("IRIDIUM_CONFIG"))
	if err != nil {
		return 1
	}
	_ = os.MkdirAll(cfg.StatePath(), 0o700)
	note(cfg.StatePath(), "starts")
	if _, err := platform.TryLock(daemon.LockFile(cfg.StatePath())); errors.Is(err, platform.ErrLocked) {
		return ExitLocked
	} else if err != nil {
		return 1
	}
	daemon.DumpOnAsk(cfg.StatePath())
	_ = os.Remove(cfg.SocketPath())
	l, err := net.Listen("unix", cfg.SocketPath())
	if err != nil {
		return 1
	}
	own := daemon.Enter(cfg.StatePath(), "test", phase != "foreground")
	own.Phase(phase)
	_ = http.Serve(l, http.NotFoundHandler()) // any answer is one
	return 1
}

// note adds a byte to a file: how often.
func note(dir, name string) {
	if f, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
		_, _ = f.Write([]byte{'.'})
		_ = f.Close()
	}
}

// testRuntime is the runtime here till another asks for its place; a "stubborn" one stays.
func testRuntime(how string) int {
	if _, err := onlyRuntime(context.Background(), func(string, ...any) {}); err != nil {
		return 1
	}
	(&Record{Kind: "runtime"}).save(nil)
	for how == "stubborn" || nextRuntime() == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	return exitYielded
}

// testBinary is this test binary.
var testBinary, _ = os.Executable()

// again is this test binary run again with env.
func again(env ...string) *exec.Cmd {
	c := exec.Command(testBinary)
	c.Env = append(os.Environ(), env...)
	c.Stderr = os.Stderr
	return c
}

// until waits for ok.
func until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(30 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("never: %s", what)
		}
	}
}

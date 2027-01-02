package desktop

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/kumoSleeping/iridium/internal/platform"
)

// One runtime here (docs/app.md "保活"): it has run/runtime.lock for as long as it runs. One
// started while another has it asks for it (run/runtime.next, its pid): the other one goes, its
// server left for this one; one that does not is ended. Three ran at once on one computer, each with
// servers of its own that ended on the first one's lock (2027-01-02).

// exitYielded is the runtime's exit code when another took its place: not to be started again.
const exitYielded = 76

// giveWay is how long a runtime has to go once another asks for its place. Tests change it.
var giveWay = 10 * time.Second

func nextRuntimeFile() (string, error) {
	d, err := runDir()
	return filepath.Join(d, "runtime.next"), err
}

// nextRuntime is the runtime that asks for this one's place (0: none).
func nextRuntime() int {
	p, err := nextRuntimeFile()
	if err != nil {
		return 0
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return 0
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid == os.Getpid() || !alive(pid) {
		return 0
	}
	return pid
}

// onlyRuntime makes this process the one runtime here, till unlock.
func onlyRuntime(ctx context.Context, logf func(string, ...any)) (unlock func(), err error) {
	d, err := runDir()
	if err == nil {
		err = os.MkdirAll(d, 0o700)
	}
	if err != nil {
		return nil, err
	}
	lock := filepath.Join(d, "runtime.lock")
	if unlock, err = platform.TryLock(lock); !errors.Is(err, platform.ErrLocked) {
		return unlock, err
	}
	logf("runtime: another one runs here: asked for its place")
	next, _ := nextRuntimeFile()
	if err := os.WriteFile(next, []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
		logf("runtime: %v", err)
	}
	defer os.Remove(next)
	if unlock, err = waitLock(ctx, lock, giveWay); !errors.Is(err, platform.ErrLocked) {
		return unlock, err
	}
	for _, r := range Running() {
		if r.Kind != "runtime" || r.JoinsOnly || r.PID == os.Getpid() {
			continue
		}
		if at, err := platform.ProcessStart(r.PID); err != nil || at != r.Process {
			continue // its number given to another process since
		}
		logf("runtime: the other one (%d) has not gone: ended", r.PID)
		if p, err := os.FindProcess(r.PID); err == nil {
			_ = p.Kill()
		}
	}
	if unlock, err = waitLock(ctx, lock, giveWay); err != nil {
		return nil, fmt.Errorf("another runtime here: %w", err)
	}
	return unlock, nil
}

// waitLock takes the lock once it is let go, within wait.
func waitLock(ctx context.Context, lock string, wait time.Duration) (unlock func(), err error) {
	for end := time.Now().Add(wait); ; {
		unlock, err = platform.TryLock(lock)
		if !errors.Is(err, platform.ErrLocked) || time.Now().After(end) {
			return unlock, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

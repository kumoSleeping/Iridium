//go:build windows

package desktop

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"time"

	"golang.org/x/sys/windows"

	"github.com/kumoSleeping/iridium/internal/platform"
	"github.com/kumoSleeping/iridium/internal/update"
)

// The wrapper (docs/app.md "保活"). Windows has no exec and its task scheduler starts a task again
// only a minute after it failed: a runtime that started itself again on a new binary was a process the
// task knew nothing of, and no one started it again once it ended. So what the task runs is this: a
// process that starts the runtime, and again each time it ends, and does nothing else. An update is
// taken by the runtime ending; the wrapper goes on as it is, on the binary it was started from, till
// the next logon.

// wrappedEnv: this runtime has a wrapper.
const wrappedEnv = "IRIDIUM_RUNTIME_WRAPPED"

var procGetConsoleWindow = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetConsoleWindow")

// RunRuntime is iridium run: the wrapper, or the runtime it started.
func RunRuntime(ctx context.Context, o RuntimeOptions) int {
	if os.Getenv(wrappedEnv) != "" {
		_ = os.Unsetenv(wrappedEnv) // not its children's
		return Runtime(ctx, o)
	}
	self, err := update.OwnExe()
	if err != nil {
		o.Logf("runtime: %v", err)
		return 1
	}
	return wrap(ctx, func() *exec.Cmd { return exec.Command(self, os.Args[1:]...) }, 2*time.Second, o.Logf)
}

// wrap runs cmd again and again till ctx ends or it says another runtime took its place; after
// pause when it did not end by itself.
func wrap(ctx context.Context, cmd func() *exec.Cmd, pause time.Duration, logf func(string, ...any)) int {
	// The runtime ends with its wrapper (schtasks /End ends the task's own process alone), what the
	// runtime started does not: the server goes on, taken over by the next runtime.
	job, err := platform.NewWrapperJob()
	if err != nil {
		logf("runtime: wrapper: %v", err)
	}
	for {
		c := cmd()
		c.Env = append(os.Environ(), wrappedEnv+"=1")
		c.Stdout, c.Stderr = os.Stdout, os.Stderr
		if w, _, _ := procGetConsoleWindow.Call(); w == 0 {
			quiet(c) // a console with no window of its own, which its children share
		}
		err := c.Start()
		if err == nil {
			if job != nil {
				if err := job.Add(c.Process.Pid); err != nil {
					logf("runtime: wrapper: %v", err)
				}
			}
			err = c.Wait()
		}
		_ = os.Unsetenv(serverEnv) // the server handed to the first one only
		var ended *exec.ExitError
		if errors.As(err, &ended) && ended.ExitCode() == exitYielded {
			return 0
		}
		// Ctrl+C at their console reaches both: this one's own ctx says so a moment later.
		wait := 200 * time.Millisecond
		if err != nil {
			logf("runtime: ended (%v): starting it again", err)
			wait = pause
		}
		select {
		case <-ctx.Done():
			return 0
		case <-time.After(wait):
		}
	}
}

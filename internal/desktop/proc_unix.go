//go:build !windows

package desktop

import (
	"os"
	"os/exec"
	"syscall"
	"time"
)

// terminate asks p to end (SIGTERM): this computer's Iridium closes and its holders keep running.
func terminate(p *os.Process) { _ = p.Signal(syscall.SIGTERM) }

// reexecKeeping runs self in place of this process, with the same arguments, env its environment
// (its server, still its child, taken over by the new one); it returns only if it could not.
func reexecKeeping(self string, env []string) { _ = syscall.Exec(self, os.Args, env) }

// reexec runs self in place of this process, with the same arguments.
func reexec(self string) {
	_ = syscall.Exec(self, os.Args, os.Environ())
}

// startServer starts the server; it gives the command started.
func startServer(cmd *exec.Cmd) (*exec.Cmd, error) { return cmd, cmd.Start() }

// runtimeProcess: never here. A runtime started again on a new binary keeps its process (exec),
// the one its service (systemd, launchd) runs: no second is started beside it.
var runtimeProcess = func(pid int, since time.Time) bool { return false }

//go:build windows

package desktop

import (
	"os"
	"os/exec"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

// terminate ends p: Windows has no polite stop for another process's console; the holders run
// apart and keep running.
func terminate(p *os.Process) { _ = p.Kill() }

// reexecKeeping starts self again apart, with the same arguments, env its environment (naming its
// server, to be taken over: no child of its, Windows waits for it all the same), and ends this
// process; it returns only if it could not start it.
func reexecKeeping(self string, env []string) {
	cmd := exec.Command(self, os.Args[1:]...)
	cmd.Env = env
	detach(cmd)
	if cmd.Start() == nil {
		os.Exit(0)
	}
}

// startServer starts the server out of the runtime's job if it may (as the server's own restart
// starts the next one): the logon task's job closed with the runtime starting again would end
// it. It gives the command started.
func startServer(cmd *exec.Cmd) (*exec.Cmd, error) {
	again := func() *exec.Cmd {
		c := exec.Command(cmd.Path, cmd.Args[1:]...)
		c.Env, c.Stdout, c.Stderr = cmd.Env, cmd.Stdout, cmd.Stderr
		c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
		return c
	}
	out := again()
	out.SysProcAttr.CreationFlags |= windows.CREATE_BREAKAWAY_FROM_JOB
	if err := out.Start(); err == nil {
		return out, nil
	}
	out = again()
	return out, out.Start()
}

// reexec starts self again apart, with the same arguments, and ends this process (Windows has no
// exec): the logon task sees it end; the new one runs on.
func reexec(self string) {
	cmd := exec.Command(self, os.Args[1:]...)
	detach(cmd)
	if cmd.Start() == nil {
		os.Exit(0)
	}
}

// runtimeProcess: is pid the runtime whose record says since, alive (not another process given its
// number since)? Started by then.
var runtimeProcess = func(pid int, since time.Time) bool {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var code uint32
	if windows.GetExitCodeProcess(h, &code) != nil || code != 259 { // STILL_ACTIVE
		return false
	}
	var created, exited, kernel, user windows.Filetime
	if windows.GetProcessTimes(h, &created, &exited, &kernel, &user) != nil {
		return false
	}
	return !since.IsZero() && !time.Unix(0, created.Nanoseconds()).After(since.Add(time.Second))
}

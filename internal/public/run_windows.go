//go:build windows

package public

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"

	"github.com/kumoSleeping/iridium/internal/platform"
)

// RunCloudflared is `iridium tunnel <cloudflared> <args>…`, the tunnel's unit: cloudflared as its
// child in a job that ends with it, ended when the unit is asked to stop (platform.AskStop).
func RunCloudflared(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage: iridium tunnel <cloudflared> <args>…")
		return 2
	}
	job, err := platform.NewJob("", true)
	if err != nil {
		fmt.Fprintf(os.Stderr, "iridium tunnel: %v\n", err)
		return 1
	}
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
	if err := cmd.Start(); err != nil {
		fmt.Fprintf(os.Stderr, "iridium tunnel: %v\n", err)
		return 1
	}
	if err := job.Add(cmd.Process.Pid); err != nil {
		fmt.Fprintf(os.Stderr, "iridium tunnel: job: %v\n", err)
	}
	stop := make(chan os.Signal, 1)
	platform.NotifyStop(stop)
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err = <-done:
	case <-stop:
		_ = cmd.Process.Kill()
		err = <-done
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	if err != nil {
		return 1
	}
	return 0
}

package cmdline

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// Background keeps a non-interactive command from opening a console when its parent
// has none. Preserve any process group and command line the caller already set.
func Background(cmd *exec.Cmd) *exec.Cmd {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_NO_WINDOW
	cmd.SysProcAttr.HideWindow = true
	return cmd
}

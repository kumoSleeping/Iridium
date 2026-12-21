//go:build !windows

package cmdline

import "os/exec"

// Background leaves the command unchanged outside Windows.
func Background(cmd *exec.Cmd) *exec.Cmd { return cmd }

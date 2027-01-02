//go:build !windows

package platform

import (
	"os"
	"os/signal"
	"syscall"
)

// NotifyStacks sends on c each time this process is asked where it stands: SIGUSR1 (AskStacks).
func NotifyStacks(c chan<- os.Signal) { signal.Notify(c, syscall.SIGUSR1) }

// AskStacks asks process pid where it stands (internal/daemon).
func AskStacks(pid int) error { return syscall.Kill(pid, syscall.SIGUSR1) }

//go:build !windows

package desktop

import (
	"syscall"
	"testing"
)

// freeze stops process pid where it stands: there, and doing nothing.
func freeze(t *testing.T, pid int) {
	t.Helper()
	if err := syscall.Kill(pid, syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
}

func testWrapper(string) int { return 1 } // Windows only

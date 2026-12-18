//go:build !darwin && !linux && !windows

package icu

import (
	"context"
	"fmt"
	"runtime"
)

// RunVirtualDisplayDaemon is unsupported on this OS.
func RunVirtualDisplayDaemon(_ context.Context, _, _ int, _, _ bool, _ string) error {
	return fmt.Errorf("virtual display is unsupported on %s", runtime.GOOS)
}

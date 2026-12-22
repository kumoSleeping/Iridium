//go:build !linux && !darwin && !windows

package platform

import "time"

// Supervise runs Detached units' supervisors, which only Linux and macOS have.
func Supervise(args []string) (code int, ok bool) { return 0, false }

// CleanUnitLogs is a no-op on platforms without Detached units.
func CleanUnitLogs(_ string, _ time.Duration) int { return 0 }

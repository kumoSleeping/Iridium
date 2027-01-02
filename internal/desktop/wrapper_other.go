//go:build !windows

package desktop

import "context"

// RunRuntime is iridium run: systemd and launchd start it again themselves when it fails; one whose
// place another took has not.
func RunRuntime(ctx context.Context, o RuntimeOptions) int {
	code := Runtime(ctx, o)
	if code == exitYielded {
		return 0
	}
	return code
}

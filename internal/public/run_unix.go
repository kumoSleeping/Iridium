//go:build !windows

package public

import (
	"fmt"
	"os"
	"syscall"
)

// RunCloudflared is `iridium tunnel <cloudflared> <args>…`, the tunnel's unit: cloudflared in its
// place, so that a stop's SIGTERM reaches it.
func RunCloudflared(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage: iridium tunnel <cloudflared> <args>…")
		return 2
	}
	err := syscall.Exec(args[0], args, os.Environ())
	fmt.Fprintf(os.Stderr, "iridium tunnel: %v\n", err)
	return 1
}

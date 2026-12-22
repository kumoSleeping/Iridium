package hold

import "github.com/kumoSleeping/iridium/internal/platform"

// BoundedWriter appends to path and rotates path -> path+".1" once size exceeds
// maxBytes, keeping total disk usage per stream bounded to at most 2*maxBytes.
type BoundedWriter = platform.BoundedWriter

// NewBoundedWriter opens path for bounded append-and-rotate logging capped at 2*maxBytes on disk.
func NewBoundedWriter(path string, maxBytes int64) (*BoundedWriter, error) {
	return platform.NewBoundedWriter(path, maxBytes)
}

func newBoundedWriter(path string, maxBytes int64) (*platform.BoundedWriter, error) {
	return platform.NewBoundedWriter(path, maxBytes)
}

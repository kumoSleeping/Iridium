//go:build !windows

package desktop

import "os"

func readShared(path string) ([]byte, error) { return os.ReadFile(path) }

func renameOver(from, to string) error { return os.Rename(from, to) }

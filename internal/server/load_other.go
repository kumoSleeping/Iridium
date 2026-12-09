//go:build !linux

package server

// openFiles is not counted here: -1.
func openFiles() int { return -1 }

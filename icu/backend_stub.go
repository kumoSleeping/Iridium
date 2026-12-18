//go:build !darwin && !linux && !windows

package icu

import (
	"fmt"
	"runtime"
)

// NewNativeBackend returns an error on platforms whose native backend is not wired yet.
func NewNativeBackend() (Backend, error) {
	return nil, fmt.Errorf("native cu requires macOS, Windows or Linux with X11 (current OS: %s)", runtime.GOOS)
}

// RunPointer is used only by the macOS input backend.
func RunPointer() {}

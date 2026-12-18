package main

import (
	"testing"
)

// -h is a runtime command's help, never one of its arguments (kumo #76): ir stop -h stops nothing.
func TestRuntimeHelp(t *testing.T) {
	for _, c := range []string{"app", "start", "stop", "server", "status", "serve"} {
		if code, ok := runtimeCmd([]string{c, "-h"}); !ok || code != 0 {
			t.Errorf("ir %s -h: %d %v", c, code, ok)
		}
	}
}

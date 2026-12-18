//go:build !linux

package icu

import "os"

func hostEnv(key string) string { return os.Getenv(key) }

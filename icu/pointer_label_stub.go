//go:build !darwin && !windows && !linux

package icu

func labelFontFiles(rune) []string { return nil }

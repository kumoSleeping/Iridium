//go:build windows

package icu

import (
	"os"
	"path/filepath"
)

func labelFontFiles(rune) (files []string) {
	dir := filepath.Join(os.Getenv("SystemRoot"), "Fonts")
	for _, f := range []string{"seguisb.ttf", "segoeui.ttf", "msyh.ttc", "simsun.ttc", "YuGothM.ttc", "malgun.ttf"} {
		files = append(files, filepath.Join(dir, f))
	}
	return files
}

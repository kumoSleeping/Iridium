//go:build linux

package icu

import (
	"fmt"
	"os/exec"
)

func labelFontFiles(r rune) []string {
	out, err := exec.Command("fc-match", "-f", "%{file}", fmt.Sprintf("sans:semibold:charset=%x", r)).Output()
	if err != nil {
		return nil
	}
	return []string{string(out)}
}

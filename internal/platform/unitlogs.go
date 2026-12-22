//go:build linux || darwin || windows

package platform

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// MaxUnitLogBytes caps each detached unit's stderr log (and rotated .1 file) at 4 MiB per file.
const MaxUnitLogBytes = 4 << 20

// CleanUnitLogs removes exited detached unit log files (*.log and *.log.1) in dir whose mtime is
// at least maxAge old. Active units holding their lock are never touched.
func CleanUnitLogs(dir string, maxAge time.Duration) int {
	if dir == "" {
		return 0
	}
	ds, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	det := &Detached{Dir: dir}
	ctx := context.Background()
	removed := 0
	now := time.Now()
	for _, entry := range ds {
		if !entry.Type().IsRegular() {
			continue
		}
		name := entry.Name()
		unit := ""
		switch {
		case strings.HasSuffix(name, ".log.1"):
			unit = strings.TrimSuffix(name, ".log.1")
		case strings.HasSuffix(name, ".log"):
			unit = strings.TrimSuffix(name, ".log")
		default:
			continue
		}
		if validName(unit) != nil {
			continue
		}
		info, err := entry.Info()
		if err != nil || now.Sub(info.ModTime()) < maxAge {
			continue
		}
		st, err := det.State(ctx, unit)
		if err != nil || st.Exists {
			continue
		}
		if err := os.Remove(filepath.Join(dir, name)); err == nil {
			removed++
		}
	}
	return removed
}

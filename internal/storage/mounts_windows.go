//go:build windows

package storage

import (
	"io/fs"
	"path/filepath"

	"golang.org/x/sys/windows"
)

func mountStat(path string) (MountStat, error) {
	cur := existingAncestor(path)
	real, err := filepath.EvalSymlinks(cur)
	if err == nil && filepath.IsAbs(real) {
		cur = real
	}
	ptr, err := windows.UTF16PtrFromString(cur)
	if err != nil {
		return MountStat{}, err
	}
	var avail, total, totalFree uint64
	if err := windows.GetDiskFreeSpaceEx(ptr, &avail, &total, &totalFree); err != nil {
		return MountStat{}, err
	}
	vol := filepath.VolumeName(cur)
	mount := cur
	if vol != "" {
		mount = vol + `\`
	}
	used := int64(0)
	if total >= totalFree {
		used = int64(total - totalFree)
	}
	pct := 0
	if total > 0 {
		pct = int((uint64(used)*100 + total - 1) / total)
		if pct > 100 {
			pct = 100
		}
	}
	return MountStat{
		Mount:      mount,
		TotalBytes: int64(total),
		FreeBytes:  int64(avail),
		UsedBytes:  used,
		UsedPct:    pct,
	}, nil
}

func ownedByCurrentUser(info fs.FileInfo) bool {
	return info != nil
}

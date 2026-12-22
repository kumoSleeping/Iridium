//go:build !windows

package storage

import (
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

func mountStat(path string) (MountStat, error) {
	cur := existingAncestor(path)
	real, err := filepath.EvalSymlinks(cur)
	if err == nil && filepath.IsAbs(real) {
		cur = real
	}
	var fsst unix.Statfs_t
	if err := unix.Statfs(cur, &fsst); err != nil {
		return MountStat{}, err
	}
	mount := findMountPoint(cur)
	bsize := int64(fsst.Bsize)
	if bsize <= 0 {
		bsize = 4096
	}
	total := int64(fsst.Blocks) * bsize
	avail := max(int64(fsst.Bavail)*bsize, 0)
	freeAll := max(int64(fsst.Bfree)*bsize, 0)
	used := max(total-freeAll, 0)
	pct := 0
	if denom := used + avail; denom > 0 {
		pct = int((used*100 + denom - 1) / denom)
		if pct > 100 {
			pct = 100
		}
	}
	return MountStat{
		Mount:      mount,
		TotalBytes: total,
		FreeBytes:  avail,
		UsedBytes:  used,
		UsedPct:    pct,
	}, nil
}

func findMountPoint(path string) string {
	cur := filepath.Clean(path)
	st, err := os.Stat(cur)
	if err != nil {
		return cur
	}
	raw, ok := st.Sys().(*syscall.Stat_t)
	if !ok {
		return cur
	}
	dev := raw.Dev
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return cur
		}
		pst, err := os.Stat(parent)
		if err != nil {
			return cur
		}
		praw, ok := pst.Sys().(*syscall.Stat_t)
		if !ok || praw.Dev != dev {
			return cur
		}
		cur = parent
	}
}

func ownedByCurrentUser(info fs.FileInfo) bool {
	if info == nil {
		return false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return false
	}
	return st.Uid == uint32(os.Getuid())
}

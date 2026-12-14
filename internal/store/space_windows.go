package store

import (
	"golang.org/x/sys/windows"
	"path/filepath"
)

func freeSpace(path string) (uint64, error) {
	dir, err := windows.UTF16PtrFromString(filepath.Dir(path))
	if err != nil {
		return 0, err
	}
	var n uint64
	err = windows.GetDiskFreeSpaceEx(dir, &n, nil, nil)
	return n, err
}

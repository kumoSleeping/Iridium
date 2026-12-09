package server

import "os"

// openFiles is how many files, sockets and pipes this process holds open.
func openFiles() int {
	fs, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		return -1
	}
	return len(fs)
}

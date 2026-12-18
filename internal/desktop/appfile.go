package desktop

import (
	"errors"
	"io/fs"
	"os"
	"runtime"
	"syscall"
	"time"
)

// The app's files (app.json, the runtime's records) are replaced in place, a sibling written
// and renamed over, and read often by two processes, the window and the runtime. Windows
// refuses to replace a file another handle holds open without sharing its deletion (as
// os.ReadFile opens it, and antivirus software as it scans a new file), and can fail to open a
// name for a moment while a rename replaces it. The day or night chosen in the window was lost
// so (Daiyousei, 2026-12-18: light again on every start): updateConfig's rename refused, its
// error dropped. As mygo does for its own files (its appfile.go): reads share the file's
// deletion, renames replace with POSIX semantics, and both retry while Windows says it is in use.

// readAppFile reads a file of the app.
func readAppFile(path string) (data []byte, err error) {
	read := func() error {
		data, err = readShared(path)
		return err
	}
	for i := 1; ; i++ {
		err = retryInUse(read)
		// Missing on Windows while its sibling is there: being replaced, there again in a moment.
		if i == 5 || runtime.GOOS != "windows" || !errors.Is(err, fs.ErrNotExist) || !exists(path+".tmp") {
			return data, err
		}
		time.Sleep(time.Duration(i) * 10 * time.Millisecond)
	}
}

// replaceAppFile renames from over to, its sibling.
func replaceAppFile(from, to string) error {
	return retryInUse(func() error { return renameOver(from, to) })
}

// retryInUse runs f again, for a few seconds, while Windows says the file is in use.
func retryInUse(f func() error) error {
	for i := 1; ; i++ {
		err := f()
		if err == nil || i == 10 || runtime.GOOS != "windows" ||
			// ERROR_SHARING_VIOLATION, or ERROR_ACCESS_DENIED for a file being replaced.
			!errors.Is(err, syscall.Errno(32)) && !errors.Is(err, syscall.Errno(5)) {
			return err
		}
		time.Sleep(time.Duration(i) * 50 * time.Millisecond)
	}
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

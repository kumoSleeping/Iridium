//go:build !windows

package handoff

import (
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"

	"golang.org/x/sys/unix"
)

var once sync.Once

// The descriptors Exec left are not close-on-exec: taken at once, before anything this process
// starts (a holder) could inherit them and keep the socket open past it.
func init() { inherit() }

// inherit takes the sockets Exec left this process (Env), once; the variable is cleared so that
// children do not see it, and the descriptors given up once each is a listener of its own.
func inherit() {
	once.Do(func() {
		v := os.Getenv(Env)
		if v == "" {
			return
		}
		os.Unsetenv(Env)
		for _, part := range strings.Split(v, ",") {
			name, num, ok := strings.Cut(part, "=")
			n, err := strconv.Atoi(num)
			if !ok || err != nil || n < 3 {
				continue
			}
			f := os.NewFile(uintptr(n), name)
			l, err := net.FileListener(f) // a duplicate, close-on-exec
			f.Close()
			if err != nil {
				continue
			}
			if u, ok := l.(*net.UnixListener); ok {
				u.SetUnlinkOnClose(true) // its file goes with it, as a listener of its own would
			}
			put(name, l)
		}
	})
}

// Exec replaces this process with argv[0] (the binary on disk, after an update), the sockets
// kept open for it. It returns only on failure.
func Exec(socks []Socket, argv, env []string) error {
	fs, err := files(socks)
	if err != nil {
		return err
	}
	var names []string
	for i, f := range fs {
		fd := int(f.Fd())
		if _, err := unix.FcntlInt(uintptr(fd), unix.F_SETFD, 0); err != nil {
			closeAll(fs)
			return err
		}
		names = append(names, socks[i].Name+"="+strconv.Itoa(fd))
	}
	env = append(without(env, Env), Env+"="+strings.Join(names, ","))
	err = syscall.Exec(argv[0], argv, env)
	closeAll(fs)
	return err
}

// without is env less name's entries.
func without(env []string, name string) []string {
	out := env[:0:0]
	for _, e := range env {
		if !strings.HasPrefix(e, name+"=") {
			out = append(out, e)
		}
	}
	return out
}

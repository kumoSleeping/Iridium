//go:build windows

package handoff

import (
	"bufio"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Windows (tried on Windows 11, 2026-11-29): a socket is duplicated into another process with
// WSADuplicateSocket, which needs that process's id, so the new one is started first and the
// sockets' protocol information sent on its stdin, a line each. Before that the socket comes off
// this process's completion port (File, then Fd: File puts the duplicate back on it), or the new
// one cannot use it ("The parameter is incorrect"); and this process keeps its own till the new
// one says it has them (an event), or the socket would be gone with it.

// WaitEnv names the process a restarted daemon waits for (it holds the daemon's lock till it
// ends); the new one sets the event named after it once it has the sockets.
const WaitEnv = "IRIDIUM_WAIT_PID"

func ackEvent(pid int) *uint16 {
	p, _ := windows.UTF16PtrFromString(fmt.Sprintf(`Local\iridium-handoff-%d`, pid))
	return p
}

var once sync.Once

// inherit is a no-op here: Adopt takes the sockets, from init, before anything else.
func inherit() {}

// Adopt takes the sockets the previous process sends on stdin (Env names them), then tells it so.
// Call it first thing, before waiting for that process to end.
func Adopt() {
	once.Do(func() {
		v := os.Getenv(Env)
		if v == "" {
			return
		}
		os.Unsetenv(Env)
		defer ack()
		rd := bufio.NewReader(os.Stdin)
		for range strings.Split(v, ",") {
			line, err := rd.ReadString('\n')
			if err != nil && line == "" {
				return
			}
			name, data, _ := strings.Cut(strings.TrimSpace(line), " ")
			b, err := hex.DecodeString(data)
			var info windows.WSAProtocolInfo
			if err != nil || len(b) != int(unsafe.Sizeof(info)) {
				continue
			}
			copy(unsafe.Slice((*byte)(unsafe.Pointer(&info)), len(b)), b)
			h, err := windows.WSASocket(-1, -1, -1, &info, 0, windows.WSA_FLAG_OVERLAPPED|windows.WSA_FLAG_NO_HANDLE_INHERIT)
			if err != nil {
				continue
			}
			f := os.NewFile(uintptr(h), name)
			l, err := net.FileListener(f)
			f.Close()
			if err != nil {
				continue
			}
			put(name, l)
		}
	})
}

// ack tells the previous process the sockets are taken.
func ack() {
	pid, _ := strconv.Atoi(os.Getenv(WaitEnv))
	if pid <= 0 {
		return
	}
	if ev, err := windows.OpenEvent(windows.EVENT_MODIFY_STATE, false, ackEvent(pid)); err == nil {
		windows.SetEvent(ev)
		windows.CloseHandle(ev)
	}
}

// Spawn starts cmd (the new binary; its Stdin is taken here) with the sockets, and waits till it
// has them. started: it runs (this process should end, whatever err says: the new one listens
// anew if it got nothing); not started, the sockets are still this process's.
func Spawn(cmd *exec.Cmd, socks []Socket) (started bool, err error) {
	fs, err := files(socks)
	if err != nil {
		return false, err
	}
	defer closeAll(fs)
	var names []string
	raw := make([]windows.Handle, len(fs))
	for i, f := range fs {
		names = append(names, socks[i].Name)
		raw[i] = windows.Handle(f.Fd()) // off the completion port File put it back on
	}
	ev, err := windows.CreateEvent(nil, 1, 0, ackEvent(os.Getpid()))
	if err != nil {
		return false, err
	}
	defer windows.CloseHandle(ev)
	if cmd.Env == nil {
		cmd.Env = os.Environ()
	}
	cmd.Env = append(without(without(cmd.Env, Env), WaitEnv), Env+"="+strings.Join(names, ","), WaitEnv+"="+strconv.Itoa(os.Getpid()))
	in, err := cmd.StdinPipe()
	if err != nil {
		return false, err
	}
	if err := cmd.Start(); err != nil {
		return false, err
	}
	err = send(in, cmd.Process.Pid, names, raw)
	in.Close()
	if err != nil {
		return true, err // it listens anew, after this one has gone
	}
	if r, _ := windows.WaitForSingleObject(ev, uint32((15 * time.Second).Milliseconds())); r != windows.WAIT_OBJECT_0 {
		return true, errors.New("handoff: the new process did not say it has the sockets")
	}
	return true, nil
}

func send(w io.Writer, pid int, names []string, raw []windows.Handle) error {
	for i, h := range raw {
		var info windows.WSAProtocolInfo
		if err := windows.WSADuplicateSocket(h, uint32(pid), &info); err != nil {
			return fmt.Errorf("handoff: %s: %w", names[i], err)
		}
		b := unsafe.Slice((*byte)(unsafe.Pointer(&info)), unsafe.Sizeof(info))
		if _, err := io.WriteString(w, names[i]+" "+hex.EncodeToString(b)+"\n"); err != nil {
			return err
		}
	}
	return nil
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

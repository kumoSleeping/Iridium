package desktop

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// freeze stops process pid where it stands: there, and doing nothing.
func freeze(t *testing.T, pid int) {
	t.Helper()
	h, err := windows.OpenProcess(windows.PROCESS_SUSPEND_RESUME, false, uint32(pid))
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	if r, _, _ := windows.NewLazySystemDLL("ntdll.dll").NewProc("NtSuspendProcess").Call(uintptr(h)); r != 0 {
		t.Fatalf("NtSuspendProcess: %#x", r)
	}
}

// The wrapper starts the runtime again however it ended, till another one took its place.
func TestWrapperStartsItAgain(t *testing.T) {
	codes := []int{0, 1, 3, exitYielded}
	n := 0
	cmd := func() *exec.Cmd {
		c := exec.Command("cmd", "/c", "exit", strconv.Itoa(codes[n]))
		n++
		return c
	}
	if got := wrap(context.Background(), cmd, time.Millisecond, t.Logf); got != 0 || n != len(codes) {
		t.Errorf("%d started, exit %d", n, got)
	}
}

// The wrapper ended: the runtime ends with it, the server it started does not.
func TestRuntimeEndsWithItsWrapper(t *testing.T) {
	dir := t.TempDir()
	w := exec.Command(testBinary, "test-wrapper", dir)
	if err := w.Start(); err != nil {
		t.Fatal(err)
	}
	wrapperEnds(t, dir, func() { _ = w.Process.Kill(); _ = w.Wait() })
}

// The same as the task scheduler has it, in a job of its own, ended by schtasks /End. It makes a
// task: only on a computer that is thrown away after.
func TestRuntimeEndsWithItsTask(t *testing.T) {
	if os.Getenv("CI") == "" {
		t.Skip("makes a scheduled task: in CI only")
	}
	dir, name := t.TempDir(), "iridium-test-"+strconv.Itoa(os.Getpid())
	schtasks := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("schtasks", args...).CombinedOutput(); err != nil {
			t.Fatalf("schtasks %v: %v %s", args, err, out)
		}
	}
	schtasks("/Create", "/TN", name, "/SC", "ONCE", "/ST", "00:00", "/F", "/TR", `"`+testBinary+`" test-wrapper "`+dir+`"`)
	defer schtasks("/Delete", "/TN", name, "/F")
	schtasks("/Run", "/TN", name)
	wrapperEnds(t, dir, func() { schtasks("/End", "/TN", name) })
}

func wrapperEnds(t *testing.T, dir string, end func()) {
	t.Helper()
	pid := func(name string) (n int) {
		b, _ := os.ReadFile(filepath.Join(dir, name))
		n, _ = strconv.Atoi(string(b))
		return n
	}
	until(t, "the server", func() bool { return pid("server") != 0 })
	runtime, server := pid("runtime"), pid("server")
	defer func() {
		if p, err := os.FindProcess(server); err == nil {
			_ = p.Kill()
		}
	}()
	end()
	until(t, "the runtime's end", func() bool { return !alive(runtime) })
	if !alive(server) {
		t.Error("the server ended too")
	}
}

// testWrapper is, one starting the next: the wrapper, the runtime, the server.
func testWrapper(dir string) int {
	self := func(as string) *exec.Cmd {
		c := exec.Command(testBinary, "test-wrapper", dir)
		c.Env = append(os.Environ(), "IR_TEST_WRAPPED="+as)
		return c
	}
	say := func(name string) {
		p := filepath.Join(dir, name)
		_ = os.WriteFile(p+".tmp", []byte(strconv.Itoa(os.Getpid())), 0o600)
		_ = os.Rename(p+".tmp", p)
	}
	switch os.Getenv("IR_TEST_WRAPPED") {
	case "":
		return wrap(context.Background(), func() *exec.Cmd {
			os.Setenv("IR_TEST_WRAPPED", "runtime")
			return exec.Command(testBinary, "test-wrapper", dir)
		}, time.Second, func(string, ...any) {})
	case "runtime":
		say("runtime")
		if _, err := startServer(self("server")); err != nil {
			return 1
		}
	case "server":
		say("server")
	}
	time.Sleep(time.Minute)
	return 0
}

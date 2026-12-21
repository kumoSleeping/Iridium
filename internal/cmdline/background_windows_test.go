package cmdline

import (
	"os"
	"os/exec"
	"syscall"
	"testing"

	"golang.org/x/sys/windows"
)

func TestBackgroundConsole(t *testing.T) {
	if os.Getenv("IR_TEST_BACKGROUND_CHILD") == "1" {
		hwnd, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetConsoleWindow").Call()
		if hwnd != 0 {
			t.Fatal("child got a console window")
		}
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestBackgroundConsole$")
	cmd.Env = append(os.Environ(), "IR_TEST_BACKGROUND_CHILD=1")
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP}
	Background(cmd)
	if cmd.SysProcAttr.CreationFlags&windows.CREATE_NEW_PROCESS_GROUP == 0 {
		t.Fatal("lost process group")
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}

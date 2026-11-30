package main

import (
	"log"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/kumoSleeping/iridium/internal/handoff"
	"github.com/kumoSleeping/iridium/internal/platform"
)

func init() {
	// A restarted daemon takes the sockets the old one hands it first (it waits for this), then
	// waits for it to end: it holds the daemon's lock till then.
	handoff.Adopt()
	if s := os.Getenv(handoff.WaitEnv); s != "" {
		os.Unsetenv(handoff.WaitEnv)
		if pid, err := strconv.Atoi(s); err == nil {
			for end := time.Now().Add(15 * time.Second); platform.Alive(pid) && time.Now().Before(end); {
				time.Sleep(50 * time.Millisecond)
			}
		}
	}
	hideConsole()
}

// handover runs the binary on disk (the new one, after an update) with this daemon's arguments,
// on its own, its sockets duplicated into it (docs/public.md "更新不断连"); this one ends once
// it has them, and the new one starts serving once this one has gone. The holders run on their
// own and keep running.
func handover(socks []handoff.Socket) int {
	exe, err := os.Executable()
	if err != nil {
		log.Printf("update: %v", err)
		return 1
	}
	newCmd := func(flags uint32) *exec.Cmd {
		cmd := exec.Command(exe, os.Args[1:]...)
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: flags, HideWindow: true}
		return cmd
	}
	const noWindow = 0x08000000 // CREATE_NO_WINDOW
	started, err := handoff.Spawn(newCmd(noWindow|windows.CREATE_BREAKAWAY_FROM_JOB), socks)
	if !started {
		started, err = handoff.Spawn(newCmd(noWindow), socks)
	}
	if err != nil {
		log.Printf("update: hand the sockets over: %v", err)
	}
	if started {
		return 0
	}
	// Not started at all: on its own sockets, the old way.
	for _, s := range socks {
		s.L.Release()
	}
	cmd := newCmd(noWindow)
	cmd.Env = append(os.Environ(), handoff.WaitEnv+"="+strconv.Itoa(os.Getpid()))
	if err := cmd.Start(); err != nil {
		log.Printf("update: start the new binary: %v", err)
		return 1
	}
	return 0
}

var (
	kernel32                  = windows.NewLazySystemDLL("kernel32.dll")
	procGetConsoleProcessList = kernel32.NewProc("GetConsoleProcessList")
	procFreeConsole           = kernel32.NewProc("FreeConsole")
)

// hideConsole: the daemon started by the logon task gets a console window of its own; it lets
// it go (the window closes) when no one else is at that console. In a terminal it stays.
func hideConsole() {
	if len(os.Args) < 2 || os.Args[1] != "serve" {
		return
	}
	var pids [2]uint32
	n, _, _ := procGetConsoleProcessList.Call(uintptr(unsafe.Pointer(&pids[0])), 2)
	if n == 1 {
		_, _, _ = procFreeConsole.Call()
	}
}

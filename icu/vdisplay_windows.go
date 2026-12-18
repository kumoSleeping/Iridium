//go:build windows

package icu

import (
	"context"
	"fmt"
	"hash/fnv"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	procCreateDesktopW = user32.NewProc("CreateDesktopW")
	procCloseDesktop   = user32.NewProc("CloseDesktop")
)

const (
	desktopGenericAll = 0x10000000
)

func winIsolatedDesktopName(seed string) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(seed))
	return fmt.Sprintf("ir-cu-%08x", h.Sum32())
}

// RunVirtualDisplayDaemon creates and holds an isolated Win32 desktop object
// (CreateDesktopW) inside WinSta0 until ctx is cancelled. Processes launched
// with STARTUPINFO.lpDesktop set to the desktop name run completely isolated
// from the user's Default desktop without stealing focus or cursor.
func RunVirtualDisplayDaemon(ctx context.Context, width, height int, _, _ bool, metaPath string) error {
	if width <= 0 {
		width = 1600
	}
	if height <= 0 {
		height = 1000
	}
	name := winIsolatedDesktopName(metaPath)
	uName, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return err
	}
	hdesk, _, callErr := procCreateDesktopW.Call(uintptr(unsafe.Pointer(uName)), 0, 0, 0, desktopGenericAll, 0)
	if hdesk == 0 {
		return fmt.Errorf("CreateDesktopW(%q): %v", name, callErr)
	}
	defer procCloseDesktop.Call(hdesk)

	info := VirtualDisplayInfo{
		Active:      true,
		Backend:     "win32-desktop",
		DesktopName: name,
		PID:         os.Getpid(),
		Display: &Display{
			Index: 0, ID: 1,
			LogicalW: float64(width), LogicalH: float64(height),
			PixelW: width, PixelH: height, Scale: 1,
		},
	}
	_ = SaveVirtualDisplayMeta(filepath.Dir(metaPath), &info)

	<-ctx.Done()
	return nil
}

// LaunchOnIsolatedDesktop starts exe with args inside the named Win32 desktop
// created by StartVirtualDisplay (STARTUPINFO.lpDesktop), isolated from the
// user's Default interactive desktop.
func LaunchOnIsolatedDesktop(desktopName, exe string, args ...string) (int, error) {
	deskPtr, err := windows.UTF16PtrFromString(desktopName)
	if err != nil {
		return 0, err
	}
	cmdLine := windows.ComposeCommandLine(append([]string{exe}, args...))
	cmdPtr, err := windows.UTF16PtrFromString(cmdLine)
	if err != nil {
		return 0, err
	}
	var si windows.StartupInfo
	si.Cb = uint32(unsafe.Sizeof(si))
	si.Desktop = deskPtr
	var pi windows.ProcessInformation
	if err := windows.CreateProcess(nil, cmdPtr, nil, nil, false, 0, nil, nil, &si, &pi); err != nil {
		return 0, fmt.Errorf("CreateProcess on desktop %q: %w", desktopName, err)
	}
	_ = windows.CloseHandle(pi.Thread)
	_ = windows.CloseHandle(pi.Process)
	return int(pi.ProcessId), nil
}

func (b *winBackend) StartVirtualDisplay(sessionDir string, width, height int, hiDPI, pip bool) (VirtualDisplayInfo, error) {
	if info, err := b.VirtualDisplayStatus(sessionDir); err == nil && info.Active {
		return info, nil
	}
	if width <= 0 {
		width = 1600
	}
	if height <= 0 {
		height = 1000
	}
	exe, err := os.Executable()
	if err != nil {
		return VirtualDisplayInfo{}, err
	}
	metaPath := vdisplayMetaPath(sessionDir)
	args := []string{"_vdisplay", "--width", strconv.Itoa(width), "--height", strconv.Itoa(height), "--meta", metaPath}
	if hiDPI {
		args = append(args, "--hidpi")
	}
	if !pip {
		args = append(args, "--no-pip")
	}
	base := strings.TrimSuffix(strings.ToLower(filepath.Base(exe)), ".exe")
	if base == "iridium" || base == "ir" {
		args = append([]string{"cu"}, args...)
	}
	cmd := exec.Command(exe, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS}
	if err := cmd.Start(); err != nil {
		return VirtualDisplayInfo{}, fmt.Errorf("start isolated desktop daemon: %w", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if info, err := b.VirtualDisplayStatus(sessionDir); err == nil && info.Active {
			return info, nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	_ = cmd.Process.Kill()
	return VirtualDisplayInfo{}, fmt.Errorf("isolated Windows desktop did not become ready")
}

func (b *winBackend) VirtualDisplayStatus(sessionDir string) (VirtualDisplayInfo, error) {
	meta, err := LoadVirtualDisplayMeta(sessionDir)
	if err != nil || meta == nil || !meta.Active {
		return VirtualDisplayInfo{Active: false}, nil
	}
	if meta.PID <= 0 {
		return VirtualDisplayInfo{Active: false}, nil
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(meta.PID))
	if err != nil {
		_ = os.Remove(vdisplayMetaPath(sessionDir))
		return VirtualDisplayInfo{Active: false}, nil
	}
	defer windows.CloseHandle(h)
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil || code != 259 /* STILL_ACTIVE */ {
		_ = os.Remove(vdisplayMetaPath(sessionDir))
		return VirtualDisplayInfo{Active: false}, nil
	}
	return *meta, nil
}

func (b *winBackend) StopVirtualDisplay(sessionDir string) error {
	meta, err := LoadVirtualDisplayMeta(sessionDir)
	if err != nil || meta == nil {
		return nil
	}
	if meta.PID > 0 {
		if p, err := os.FindProcess(meta.PID); err == nil {
			_ = p.Kill()
		}
	}
	_ = os.Remove(vdisplayMetaPath(sessionDir))
	return nil
}

func (b *winBackend) MoveWindow(_ Window, _, _, _, _ float64) error {
	return fmt.Errorf("Win32 desktops isolate processes at launch time; start apps inside the isolated desktop (`desktop_name` from `display status`) or use an RDP loopback PiP session")
}

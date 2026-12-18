//go:build linux

package icu

import (
	"context"
	"fmt"
	"hash/fnv"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"time"
)

// RunVirtualDisplayDaemon runs an isolated Linux headless/nested display server
// (preferring gamescope, labwc headless, weston headless, Xvfb, or xpra) until
// ctx is cancelled.
func RunVirtualDisplayDaemon(ctx context.Context, width, height int, _, _ bool, metaPath string) error {
	if width <= 0 {
		width = 1600
	}
	if height <= 0 {
		height = 1000
	}
	name, cmd, envOut, err := buildLinuxVirtualDisplayCmd(ctx, width, height, metaPath)
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start %s: %w", name, err)
	}
	defer func() {
		if cmd.Process != nil {
			_ = cmd.Process.Signal(syscall.SIGTERM)
			done := make(chan struct{})
			go func() {
				_ = cmd.Wait()
				close(done)
			}()
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				_ = cmd.Process.Kill()
			}
		}
	}()

	<-ctx.Done()
	_ = envOut
	return nil
}

func pickLinuxVDisplaySlot(seed string) int {
	h := fnv.New32a()
	_, _ = h.Write([]byte(seed))
	return 50 + int(h.Sum32()%40)
}

func buildLinuxVirtualDisplayCmd(ctx context.Context, width, height int, seed string) (string, *exec.Cmd, map[string]string, error) {
	slot := pickLinuxVDisplaySlot(seed)
	disp := fmt.Sprintf(":%d", slot)
	wlSock := fmt.Sprintf("ir-cu-%d", slot)

	if p, err := exec.LookPath("gamescope"); err == nil {
		cmd := exec.CommandContext(ctx, p, "--backend", "headless", "-W", strconv.Itoa(width), "-H", strconv.Itoa(height), "--xwayland-count", "1", "--", "sleep", "infinity")
		return "gamescope", cmd, map[string]string{"WAYLAND_DISPLAY": wlSock}, nil
	}
	if p, err := exec.LookPath("labwc"); err == nil {
		cmd := exec.CommandContext(ctx, p)
		cmd.Env = append(os.Environ(), "WLR_BACKENDS=headless", "WLR_LIBINPUT_NO_DEVICES=1", "WAYLAND_DISPLAY="+wlSock)
		return "labwc-headless", cmd, map[string]string{"WAYLAND_DISPLAY": wlSock}, nil
	}
	if p, err := exec.LookPath("weston"); err == nil {
		cmd := exec.CommandContext(ctx, p, "--backend=headless-backend.so", "--width="+strconv.Itoa(width), "--height="+strconv.Itoa(height), "--socket="+wlSock)
		return "weston-headless", cmd, map[string]string{"WAYLAND_DISPLAY": wlSock}, nil
	}
	if p, err := exec.LookPath("Xvfb"); err == nil {
		cmd := exec.CommandContext(ctx, p, disp, "-screen", "0", fmt.Sprintf("%dx%dx24", width, height), "-nolisten", "tcp")
		return "Xvfb", cmd, map[string]string{"DISPLAY": disp}, nil
	}
	if p, err := exec.LookPath("xpra"); err == nil {
		cmd := exec.CommandContext(ctx, p, "start", disp, "--daemon=no", "--exit-with-children=no", "--xvfb=Xvfb +extension Composite -screen 0 "+fmt.Sprintf("%dx%dx24", width, height))
		return "xpra", cmd, map[string]string{"DISPLAY": disp}, nil
	}
	return "", nil, nil, fmt.Errorf("no Linux virtual display server found (install one of: gamescope, labwc, weston, Xvfb, or xpra)")
}

func startLinuxVirtualDisplay(sessionDir string, width, height int) (VirtualDisplayInfo, error) {
	if info, err := linuxVirtualDisplayStatus(sessionDir); err == nil && info.Active {
		return info, nil
	}
	if width <= 0 {
		width = 1600
	}
	if height <= 0 {
		height = 1000
	}
	name, cmd, envOut, err := buildLinuxVirtualDisplayCmd(context.Background(), width, height, sessionDir)
	if err != nil {
		return VirtualDisplayInfo{}, err
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return VirtualDisplayInfo{}, fmt.Errorf("start %s: %w", name, err)
	}
	time.Sleep(400 * time.Millisecond)
	info := VirtualDisplayInfo{
		Active:  true,
		Backend: name,
		Env:     envOut,
		PID:     cmd.Process.Pid,
		Display: &Display{
			Index: 0, ID: uint32(pickLinuxVDisplaySlot(sessionDir)),
			LogicalW: float64(width), LogicalH: float64(height),
			PixelW: width, PixelH: height, Scale: 1,
		},
	}
	if err := SaveVirtualDisplayMeta(sessionDir, &info); err != nil {
		_ = cmd.Process.Kill()
		return VirtualDisplayInfo{}, err
	}
	return info, nil
}

func linuxVirtualDisplayStatus(sessionDir string) (VirtualDisplayInfo, error) {
	meta, err := LoadVirtualDisplayMeta(sessionDir)
	if err != nil || meta == nil || !meta.Active {
		return VirtualDisplayInfo{Active: false}, nil
	}
	if meta.PID <= 0 || syscall.Kill(meta.PID, 0) != nil {
		_ = os.Remove(vdisplayMetaPath(sessionDir))
		return VirtualDisplayInfo{Active: false}, nil
	}
	return *meta, nil
}

func stopLinuxVirtualDisplay(sessionDir string) error {
	meta, err := LoadVirtualDisplayMeta(sessionDir)
	if err != nil || meta == nil {
		return nil
	}
	if meta.PID > 0 {
		_ = syscall.Kill(meta.PID, syscall.SIGTERM)
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if syscall.Kill(meta.PID, 0) != nil {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		if syscall.Kill(meta.PID, 0) == nil {
			_ = syscall.Kill(meta.PID, syscall.SIGKILL)
		}
	}
	_ = os.Remove(vdisplayMetaPath(sessionDir))
	return nil
}

func (b *xDesktop) StartVirtualDisplay(sessionDir string, width, height int, _, _ bool) (VirtualDisplayInfo, error) {
	return startLinuxVirtualDisplay(sessionDir, width, height)
}
func (b *xDesktop) VirtualDisplayStatus(sessionDir string) (VirtualDisplayInfo, error) {
	return linuxVirtualDisplayStatus(sessionDir)
}
func (b *xDesktop) StopVirtualDisplay(sessionDir string) error {
	return stopLinuxVirtualDisplay(sessionDir)
}
func (b *xDesktop) MoveWindow(_ Window, _, _, _, _ float64) error {
	return fmt.Errorf("launch apps inside the Linux virtual display using its DISPLAY/WAYLAND_DISPLAY env (shown by `display status`)")
}

func (b *waylandBackend) StartVirtualDisplay(sessionDir string, width, height int, _, _ bool) (VirtualDisplayInfo, error) {
	return startLinuxVirtualDisplay(sessionDir, width, height)
}
func (b *waylandBackend) VirtualDisplayStatus(sessionDir string) (VirtualDisplayInfo, error) {
	return linuxVirtualDisplayStatus(sessionDir)
}
func (b *waylandBackend) StopVirtualDisplay(sessionDir string) error {
	return stopLinuxVirtualDisplay(sessionDir)
}
func (b *waylandBackend) MoveWindow(_ Window, _, _, _, _ float64) error {
	return fmt.Errorf("launch apps inside the Linux virtual display using its DISPLAY/WAYLAND_DISPLAY env (shown by `display status`)")
}

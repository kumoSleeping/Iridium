//go:build windows

package icu

import (
	"runtime"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The patch shows its covered window at the tip, and goes when the mouse leaves.
func TestWinPatchShowsCoveredWindow(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if procSetThreadDpiAwarenessContext.Find() == nil {
		old, _, _ := procSetThreadDpiAwarenessContext.Call(dpiPerMonitorAware)
		defer procSetThreadDpiAwarenessContext.Call(old)
	}
	class, _ := windows.UTF16PtrFromString("IridiumICUPatchTest")
	brush, _, _ := windows.NewLazySystemDLL("gdi32.dll").NewProc("CreateSolidBrush").Call(0x0000ff00) // green
	wc := struct {
		Size, Style                uint32
		WndProc                    uintptr
		ClsExtra, WndExtra         int32
		Instance, Icon, Cursor, Bg uintptr
		MenuName, ClassName        *uint16
		IconSm                     uintptr
	}{Bg: brush, ClassName: class, WndProc: windows.NewCallback(func(h, msg, w, l uintptr) uintptr {
		r, _, _ := procDefWindowProcW.Call(h, msg, w, l)
		return r
	})}
	wc.Size = uint32(unsafe.Sizeof(wc))
	procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	destroy := user32.NewProc("DestroyWindow")
	window := func(x, y, w, h uintptr) uintptr {
		// NOACTIVATE, TOOLWINDOW; POPUP
		hwnd, _, _ := procCreateWindowExW.Call(wsExNoActivate|wsExToolWindow, uintptr(unsafe.Pointer(class)), 0, 0x80000000, x, y, w, h, 0, 0, 0, 0)
		procShowWindow.Call(hwnd, 4) // SW_SHOWNOACTIVATE
		return hwnd
	}
	target := window(100, 100, 600, 500)
	cover := window(80, 80, 640, 540)
	if target == 0 || cover == 0 {
		t.Skip("no desktop to make windows on")
	}
	defer destroy.Call(target)
	defer destroy.Call(cover)
	if _, ok := onScreen(target); !ok {
		t.Skip("windows are not shown on this desktop")
	}
	if !winCovered(target) {
		t.Fatal("the target is not covered")
	}

	p := newWinPatch(class, 1)
	if p == nil {
		t.Fatal("no patch")
	}
	defer destroy.Call(p.hwnd)
	defer close(p.shoot)
	screen, _, _ := procGetDC.Call(0)
	mem, _, _ := procCreateCompatibleDC.Call(screen)
	var msg [48]byte
	run := func(on bool, what string, ok func() bool) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); !ok(); time.Sleep(16 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("not %s: %+v", what, p.opacity)
			}
			for {
				if r, _, _ := procPeekMessageW.Call(uintptr(unsafe.Pointer(&msg[0])), 0, 0, 0, 1); r == 0 {
					break
				}
				procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg[0])))
			}
			p.step(on, target, [2]int32{400, 350}, time.Now(), screen, mem)
		}
	}
	visible := func() bool {
		r, _, _ := procIsWindowVisible.Call(p.hwnd)
		return r != 0
	}
	tip := func() [4]byte {
		i := (int(p.n)/2*int(p.n) + int(p.n)/2) * 4
		return [4]byte(p.bits[i:])
	}
	// A window just made is black until the compositor has its first frame.
	run(true, "shown, solid green at the tip", func() bool {
		return p.opacity.v == 1 && visible() && tip() == [4]byte{0, 255, 0, 255}
	})
	run(false, "gone", func() bool { return p.opacity.v == 0 && !visible() })
}

// Each session's cursor has a window of its own, as wide as its name needs.
func TestWinPointerForEachSession(t *testing.T) {
	count := func() (n int) {
		cb := windows.NewCallback(func(h, _ uintptr) uintptr {
			if v, _, _ := procIsWindowVisible.Call(h); v != 0 && winClassName(windows.HWND(h)) == winPointerClsName {
				n++
			}
			return 1
		})
		user32.NewProc("EnumWindows").Call(cb, 0)
		return n
	}
	until := func(want int) {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); count() != want; time.Sleep(50 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("%d cursors shown, want %d", count(), want)
			}
		}
	}
	a, b := Cursor{ID: "a", Name: "Hideki", Color: 0xEC7C0E}, Cursor{ID: "b", Name: "Eito", Color: 0x33AC5A}
	showPointer(a, FloatPoint{X: 200, Y: 200}, true, 0)
	until(1)
	showPointer(b, FloatPoint{X: 300, Y: 300}, false, 0)
	until(2)
	showPointer(a, FloatPoint{X: 220, Y: 200}, false, 0)
	a.Name = "Hideki 2" // takes the place of the one before
	showPointer(a, FloatPoint{X: 240, Y: 200}, false, 0)
	time.Sleep(200 * time.Millisecond)
	until(2)
	if w := pointerArt(a, 1, 1).Rect.Dx(); w <= pointerSizePt {
		t.Errorf("no name beside the cursor: %d wide", w)
	}
}

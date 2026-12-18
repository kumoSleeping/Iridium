//go:build windows

package icu

import (
	"math"
	"runtime"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	procRegisterClassExW         = user32.NewProc("RegisterClassExW")
	procCreateWindowExW          = user32.NewProc("CreateWindowExW")
	procDefWindowProcW           = user32.NewProc("DefWindowProcW")
	procUpdateLayeredWindow      = user32.NewProc("UpdateLayeredWindow")
	procSetWindowPos             = user32.NewProc("SetWindowPos")
	procShowWindow               = user32.NewProc("ShowWindow")
	procPeekMessageW             = user32.NewProc("PeekMessageW")
	procTranslateMessage         = user32.NewProc("TranslateMessage")
	procDispatchMessageW         = user32.NewProc("DispatchMessageW")
	procSetWindowDisplayAffinity = user32.NewProc("SetWindowDisplayAffinity")
	procGetDpiForSystem          = user32.NewProc("GetDpiForSystem")
)

// How long the pointer stays after its last move: through the pause while a
// model looks at the result.
const (
	pointerStay     = 15 * time.Second
	pointerFade     = 250 * time.Millisecond
	pointerPressMin = 140 * time.Millisecond
	pointerPressed  = 0.82
)

type pointerMove struct {
	p       FloatPoint
	pressed bool
}

var pointerWin struct {
	once  sync.Once
	moves chan pointerMove
}

// showPointer moves the virtual pointer. It never blocks an action.
func showPointer(p FloatPoint, pressed bool) {
	w := &pointerWin
	w.once.Do(func() {
		w.moves = make(chan pointerMove, 64)
		go runPointerWindow(w.moves)
	})
	select {
	case w.moves <- pointerMove{p, pressed}:
	default:
	}
}

// runPointerWindow owns one layered window above every other window: it
// takes no click, no focus, no taskbar button, and stays out of screenshots.
func runPointerWindow(moves <-chan pointerMove) {
	runtime.LockOSThread()
	if procSetThreadDpiAwarenessContext.Find() == nil {
		procSetThreadDpiAwarenessContext.Call(dpiPerMonitorAware)
	}
	scale := 1.0
	if procGetDpiForSystem.Find() == nil {
		if d, _, _ := procGetDpiForSystem.Call(); d > 0 {
			scale = float64(d) / 96
		}
	}
	n := int(math.Round(pointerSizePt * scale))
	normal, pressed := pointerBitmap(n, 1), pointerBitmap(n, pointerPressed)
	if normal == 0 || pressed == 0 {
		return
	}
	class, _ := windows.UTF16PtrFromString("IridiumICUPointer")
	wc := struct {
		Size, Style                uint32
		WndProc                    uintptr
		ClsExtra, WndExtra         int32
		Instance, Icon, Cursor, Bg uintptr
		MenuName, ClassName        *uint16
		IconSm                     uintptr
	}{WndProc: windows.NewCallback(func(h, msg, w, l uintptr) uintptr {
		r, _, _ := procDefWindowProcW.Call(h, msg, w, l)
		return r
	}), ClassName: class}
	wc.Size = uint32(unsafe.Sizeof(wc))
	procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	const ex = 0x00080000 | 0x00000020 | 0x00000008 | 0x00000080 | 0x08000000 // LAYERED, TRANSPARENT, TOPMOST, TOOLWINDOW, NOACTIVATE
	hwnd, _, _ := procCreateWindowExW.Call(ex, uintptr(unsafe.Pointer(class)), 0, 0x80000000, 0, 0, uintptr(n), uintptr(n), 0, 0, 0, 0)
	if hwnd == 0 {
		return
	}
	procSetWindowDisplayAffinity.Call(hwnd, 0x11) // WDA_EXCLUDEFROMCAPTURE
	screen, _, _ := procGetDC.Call(0)
	mem, _, _ := procCreateCompatibleDC.Call(screen)
	hotX, hotY := int32(math.Round(pointerHotX*scale)), int32(math.Round(pointerHotY*scale))
	var at [2]int32
	var visible, down bool
	var downAt, last time.Time
	alpha := byte(255)
	paint := func() {
		bmp := normal
		if down || time.Since(downAt) < pointerPressMin {
			bmp = pressed
		}
		old, _, _ := procSelectObject.Call(mem, bmp)
		size := [2]int32{int32(n), int32(n)}
		src := [2]int32{}
		blend := uint32(0) | uint32(alpha)<<16 | 1<<24 // AC_SRC_OVER, alpha, AC_SRC_ALPHA
		procUpdateLayeredWindow.Call(hwnd, screen, uintptr(unsafe.Pointer(&at)), uintptr(unsafe.Pointer(&size)), mem, uintptr(unsafe.Pointer(&src)), 0, uintptr(unsafe.Pointer(&blend)), 2)
		procSelectObject.Call(mem, old)
	}
	var msg [48]byte
	tick := time.NewTicker(16 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case m := <-moves:
			at = [2]int32{int32(math.Round(m.p.X)) - hotX, int32(math.Round(m.p.Y)) - hotY}
			if m.pressed && !down {
				downAt = time.Now()
			}
			down, alpha, last = m.pressed, 255, time.Now()
			paint()
			if !visible {
				procSetWindowPos.Call(hwnd, ^uintptr(0), 0, 0, 0, 0, 0x0001|0x0002|0x0010|0x0040) // HWND_TOPMOST; NOSIZE, NOMOVE, NOACTIVATE, SHOWWINDOW
				visible = true
			}
		case <-tick.C:
			for {
				if r, _, _ := procPeekMessageW.Call(uintptr(unsafe.Pointer(&msg[0])), 0, 0, 0, 1); r == 0 {
					break
				}
				procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg[0])))
				procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg[0])))
			}
			if !visible {
				continue
			}
			age := time.Since(last)
			switch {
			case age >= pointerStay+pointerFade:
				procShowWindow.Call(hwnd, 0)
				visible = false
			case age > pointerStay:
				alpha = byte(255 * (1 - float64(age-pointerStay)/float64(pointerFade)))
				paint()
			case !down && time.Since(downAt) < pointerPressMin+20*time.Millisecond:
				paint()
			}
		}
	}
}

// pointerBitmap is the pointer art at k of n x n pixels, its tip kept in
// place, as a premultiplied 32-bit DIB for UpdateLayeredWindow.
func pointerBitmap(n int, k float64) uintptr {
	art := renderPointerImage(int(math.Round(float64(n) * k)))
	ox := int(math.Round(pointerHotX * float64(n) / pointerSizePt * (1 - k)))
	oy := int(math.Round(pointerHotY * float64(n) / pointerSizePt * (1 - k)))
	bmi := bitmapInfo{Size: 40, Width: int32(n), Height: -int32(n), Planes: 1, BitCount: 32}
	var bits unsafe.Pointer
	bmp, _, _ := procCreateDIBSection.Call(0, uintptr(unsafe.Pointer(&bmi)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if bmp == 0 || bits == nil {
		return 0
	}
	dst := unsafe.Slice((*byte)(bits), n*n*4)
	b := art.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			dx, dy := x+ox, y+oy
			if dx < 0 || dy < 0 || dx >= n || dy >= n {
				continue
			}
			// The art keeps straight color; the window wants it premultiplied.
			c := art.RGBAAt(x, y)
			i := (dy*n + dx) * 4
			a := uint32(c.A)
			dst[i], dst[i+1], dst[i+2], dst[i+3] = byte(uint32(c.B)*a/255), byte(uint32(c.G)*a/255), byte(uint32(c.R)*a/255), c.A
		}
	}
	return bmp
}

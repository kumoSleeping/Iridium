//go:build windows

package icu

import (
	"context"
	"fmt"
	"image"
	"path/filepath"
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	gdi32    = windows.NewLazySystemDLL("gdi32.dll")
	dwmapi   = windows.NewLazySystemDLL("dwmapi.dll")
	shcore   = windows.NewLazySystemDLL("shcore.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")

	procSetThreadDpiAwarenessContext = user32.NewProc("SetThreadDpiAwarenessContext")
	procEnumDisplayMonitors          = user32.NewProc("EnumDisplayMonitors")
	procGetMonitorInfoW              = user32.NewProc("GetMonitorInfoW")
	procMonitorFromWindow            = user32.NewProc("MonitorFromWindow")
	procEnumWindows                  = user32.NewProc("EnumWindows")
	procIsWindowVisible              = user32.NewProc("IsWindowVisible")
	procIsWindow                     = user32.NewProc("IsWindow")
	procIsIconic                     = user32.NewProc("IsIconic")
	procGetWindow                    = user32.NewProc("GetWindow")
	procGetWindowLongPtrW            = user32.NewProc("GetWindowLongPtrW")
	procGetWindowTextW               = user32.NewProc("GetWindowTextW")
	procGetWindowRect                = user32.NewProc("GetWindowRect")
	procGetWindowThreadProcessId     = user32.NewProc("GetWindowThreadProcessId")
	procGetAncestor                  = user32.NewProc("GetAncestor")
	procGetDC                        = user32.NewProc("GetDC")
	procReleaseDC                    = user32.NewProc("ReleaseDC")
	procPrintWindow                  = user32.NewProc("PrintWindow")
	procGetDpiForWindow              = user32.NewProc("GetDpiForWindow")
	procGetDpiForMonitor             = shcore.NewProc("GetDpiForMonitor")
	procDwmGetWindowAttribute        = dwmapi.NewProc("DwmGetWindowAttribute")
	procCreateCompatibleDC           = gdi32.NewProc("CreateCompatibleDC")
	procCreateDIBSection             = gdi32.NewProc("CreateDIBSection")
	procSelectObject                 = gdi32.NewProc("SelectObject")
	procDeleteObject                 = gdi32.NewProc("DeleteObject")
	procDeleteDC                     = gdi32.NewProc("DeleteDC")
	procBitBlt                       = gdi32.NewProc("BitBlt")
	procQueryFullProcessImageNameW   = kernel32.NewProc("QueryFullProcessImageNameW")
)

const (
	gwOwner            = 4
	gaRoot             = 2
	gwlExStyle         = ^uintptr(20 - 1) // -20
	wsExToolWindow     = 0x80
	wsExAppWindow      = 0x40000
	wsExNoActivate     = 0x08000000
	dwmCloaked         = 14
	dwmFrameBounds     = 9
	pwRenderFull       = 2
	srcCopy            = 0x00CC0020
	captureBlt         = 0x40000000
	monitorNearest     = 2
	dpiPerMonitorAware = ^uintptr(4 - 1) // DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 (-4)
)

type winRect struct{ Left, Top, Right, Bottom int32 }

func (r winRect) w() int32 { return r.Right - r.Left }
func (r winRect) h() int32 { return r.Bottom - r.Top }

// physical runs f on one OS thread that reads and writes physical pixels:
// every coordinate this backend hands out or takes is a screen pixel, the
// same space as its screenshots, whatever DPI awareness the process has.
func physical(f func()) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if procSetThreadDpiAwarenessContext.Find() == nil {
		old, _, _ := procSetThreadDpiAwarenessContext.Call(dpiPerMonitorAware)
		if old != 0 {
			defer procSetThreadDpiAwarenessContext.Call(old)
		}
	}
	f()
}

type winBackend struct{}

// NewNativeBackend creates the Windows backend: GDI capture and input posted
// to one window, never to the person's own mouse and keyboard.
func NewNativeBackend() (Backend, error) { return &winBackend{}, nil }

// RunPointer is used only by the macOS input backend.
func RunPointer() {}

func (b *winBackend) Permissions() Permissions {
	return Permissions{ScreenRecording: true, Accessibility: true}
}

type monitorInfo struct {
	Size    uint32
	Monitor winRect
	Work    winRect
	Flags   uint32
}

func (b *winBackend) Displays() ([]Display, error) {
	var out []Display
	physical(func() {
		cb := windows.NewCallback(func(h, _ uintptr, _ *winRect, _ uintptr) uintptr {
			mi := monitorInfo{Size: uint32(unsafe.Sizeof(monitorInfo{}))}
			if r, _, _ := procGetMonitorInfoW.Call(h, uintptr(unsafe.Pointer(&mi))); r != 0 {
				m := mi.Monitor
				out = append(out, Display{
					Index: len(out), ID: uint32(h), Main: mi.Flags&1 != 0,
					OriginX: float64(m.Left), OriginY: float64(m.Top),
					LogicalW: float64(m.w()), LogicalH: float64(m.h()),
					PixelW: int(m.w()), PixelH: int(m.h()), Scale: 1,
				})
			}
			return 1
		})
		procEnumDisplayMonitors.Call(0, 0, cb, 0)
	})
	if len(out) == 0 {
		return nil, fmt.Errorf("no display found")
	}
	return out, nil
}

func (b *winBackend) Capture(ctx context.Context, d Display) (image.Image, error) {
	var img *image.RGBA
	var err error
	physical(func() {
		screen, _, _ := procGetDC.Call(0)
		if screen == 0 {
			err = fmt.Errorf("GetDC failed")
			return
		}
		defer procReleaseDC.Call(0, screen)
		img, err = blit(d.PixelW, d.PixelH, func(dc uintptr) bool {
			r, _, _ := procBitBlt.Call(dc, 0, 0, uintptr(d.PixelW), uintptr(d.PixelH), screen, uintptr(int32(d.OriginX)), uintptr(int32(d.OriginY)), srcCopy|captureBlt)
			return r != 0
		})
	})
	return img, err
}

// blit draws into a top-down 32-bit DIB of w x h and returns it as RGBA.
func blit(w, h int, draw func(dc uintptr) bool) (*image.RGBA, error) {
	if w < 1 || h < 1 || w*h > 64<<20 {
		return nil, fmt.Errorf("invalid capture size %dx%d", w, h)
	}
	dc, _, _ := procCreateCompatibleDC.Call(0)
	if dc == 0 {
		return nil, fmt.Errorf("CreateCompatibleDC failed")
	}
	defer procDeleteDC.Call(dc)
	bmi := bitmapInfo{Size: 40, Width: int32(w), Height: -int32(h), Planes: 1, BitCount: 32}
	var bits unsafe.Pointer
	bmp, _, _ := procCreateDIBSection.Call(dc, uintptr(unsafe.Pointer(&bmi)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if bmp == 0 || bits == nil {
		return nil, fmt.Errorf("CreateDIBSection failed")
	}
	defer procDeleteObject.Call(bmp)
	old, _, _ := procSelectObject.Call(dc, bmp)
	defer procSelectObject.Call(dc, old)
	if !draw(dc) {
		return nil, fmt.Errorf("capture failed")
	}
	src := unsafe.Slice((*byte)(bits), w*h*4)
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < len(src); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = src[i+2], src[i+1], src[i], 255
	}
	return img, nil
}

type bitmapInfo struct {
	Size          uint32
	Width, Height int32
	Planes        uint16
	BitCount      uint16
	Compression   uint32
	SizeImage     uint32
	XPels, YPels  int32
	ClrUsed       uint32
	ClrImportant  uint32
	Colors        [1]uint32
}

func (b *winBackend) Windows() ([]Window, error)    { return b.list(false) }
func (b *winBackend) AllWindows() ([]Window, error) { return b.list(true) }

// list walks top-level windows front to back, as the taskbar shows them.
func (b *winBackend) list(all bool) ([]Window, error) {
	var out []Window
	physical(func() {
		cb := windows.NewCallback(func(h, _ uintptr) uintptr {
			if w, ok := describe(windows.HWND(h)); ok && (all || !w.Offscreen) {
				out = append(out, w)
			}
			return 1
		})
		procEnumWindows.Call(cb, 0)
	})
	return out, nil
}

// describe reads one top-level window. Call within physical.
func describe(h windows.HWND) (Window, bool) {
	if v, _, _ := procIsWindowVisible.Call(uintptr(h)); v == 0 {
		return Window{}, false
	}
	ex, _, _ := procGetWindowLongPtrW.Call(uintptr(h), gwlExStyle)
	owner, _, _ := procGetWindow.Call(uintptr(h), gwOwner)
	if ex&wsExAppWindow == 0 && (ex&wsExToolWindow != 0 || owner != 0) {
		return Window{}, false
	}
	var buf [512]uint16
	n, _, _ := procGetWindowTextW.Call(uintptr(h), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	title := windows.UTF16ToString(buf[:n])
	r, ok := frame(h)
	if !ok || r.w() < 80 || r.h() < 60 {
		return Window{}, false
	}
	var cloaked uint32
	procDwmGetWindowAttribute.Call(uintptr(h), dwmCloaked, uintptr(unsafe.Pointer(&cloaked)), 4)
	iconic, _, _ := procIsIconic.Call(uintptr(h))
	var pid uint32
	procGetWindowThreadProcessId.Call(uintptr(h), uintptr(unsafe.Pointer(&pid)))
	return Window{
		Offscreen: cloaked != 0 || iconic != 0,
		ID:        uint32(h), PID: int32(pid), App: processName(pid), Title: title,
		OriginX: float64(r.Left), OriginY: float64(r.Top),
		LogicalW: float64(r.w()), LogicalH: float64(r.h()),
		PixelW: int(r.w()), PixelH: int(r.h()), Scale: 1,
	}, true
}

// frame is the window's visible bounds, without the invisible resize border.
func frame(h windows.HWND) (winRect, bool) {
	var r winRect
	if hr, _, _ := procDwmGetWindowAttribute.Call(uintptr(h), dwmFrameBounds, uintptr(unsafe.Pointer(&r)), unsafe.Sizeof(r)); hr == 0 && r.w() > 0 {
		return r, true
	}
	ok, _, _ := procGetWindowRect.Call(uintptr(h), uintptr(unsafe.Pointer(&r)))
	return r, ok != 0
}

func processName(pid uint32) string {
	p, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(p)
	var buf [windows.MAX_PATH]uint16
	n := uint32(len(buf))
	if r, _, _ := procQueryFullProcessImageNameW.Call(uintptr(p), 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n))); r == 0 {
		return ""
	}
	return strings.TrimSuffix(filepath.Base(windows.UTF16ToString(buf[:n])), ".exe")
}

// CaptureWindow renders one window without raising it. Prefers Windows.Graphics.Capture
// (DWM composition) for non-minimized windows so occluded GPU/Chromium windows render
// cleanly, falling back to PrintWindow(PW_RENDERFULLCONTENT) when WGC is unavailable.
func (b *winBackend) CaptureWindow(ctx context.Context, w Window) (image.Image, error) {
	var img *image.RGBA
	var err error
	physical(func() {
		h := windows.HWND(uintptr(w.ID))
		if iconic, _, _ := procIsIconic.Call(uintptr(h)); iconic != 0 {
			err = fmt.Errorf("window %d is minimized; restore it before capture", w.ID)
			return
		}
		var full winRect
		procGetWindowRect.Call(uintptr(h), uintptr(unsafe.Pointer(&full)))
		vis, _ := frame(h)
		if wgcImg, werr := captureWindowWGC(h); werr == nil && wgcImg != nil {
			img = wgcImg
		} else {
			img, err = blit(int(full.w()), int(full.h()), func(dc uintptr) bool {
				r, _, _ := procPrintWindow.Call(uintptr(h), dc, pwRenderFull)
				return r != 0
			})
			if err != nil {
				return
			}
		}
		crop := image.Rect(int(vis.Left-full.Left), int(vis.Top-full.Top), int(vis.Right-full.Left), int(vis.Bottom-full.Top)).Intersect(img.Bounds())
		if !crop.Empty() && crop != img.Bounds() {
			img = img.SubImage(crop).(*image.RGBA)
		}
	})
	return img, err
}

// windowScale converts screen pixels to what the window's own coordinates
// are: 1 for a per-monitor aware window, less for one Windows scales up.
func windowScale(h windows.HWND) float64 {
	wdpi, _, _ := procGetDpiForWindow.Call(uintptr(h))
	mon, _, _ := procMonitorFromWindow.Call(uintptr(h), monitorNearest)
	var mx, my uint32
	if hr, _, _ := procGetDpiForMonitor.Call(mon, 0, uintptr(unsafe.Pointer(&mx)), uintptr(unsafe.Pointer(&my))); hr != 0 || mx == 0 || wdpi == 0 {
		return 1
	}
	return float64(wdpi) / float64(mx)
}

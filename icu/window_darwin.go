//go:build darwin

package icu

import (
	"context"
	"fmt"
	"image"
	_ "image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"golang.org/x/image/bmp"
)

const (
	cgWindowListOptionOnScreenOnly     = 1 << 0
	cgWindowListExcludeDesktopElements = 1 << 4
	cfStringEncodingUTF8               = 0x08000100
	cfNumberSInt32Type                 = 3
	cfNumberSInt64Type                 = 4
)

type darwinWinAPI struct {
	windowListCopyInfo     func(option uint32, relativeToWindow uint32) uintptr
	rectMakeWithDict       func(dict uintptr, rect *cgRect) bool
	cfBooleanGetValue      func(boolean uintptr) bool
	cfArrayGetCount        func(arr uintptr) int64
	cfArrayGetValueAtIndex func(arr uintptr, idx int64) uintptr
	cfDictGetValue         func(dict uintptr, key uintptr) uintptr
	cfStringCreateUTF8     func(alloc uintptr, cstr *byte, encoding uint32) uintptr
	cfStringGetCString     func(str uintptr, buf *byte, bufSize int64, encoding uint32) bool
	cfNumberGetValue       func(num uintptr, theType int64, valuePtr unsafe.Pointer) bool
}

var (
	winOnce sync.Once
	winAPI  *darwinWinAPI
	winErr  error
)

func loadWinAPI() (*darwinWinAPI, error) {
	winOnce.Do(func() {
		cg, err := purego.Dlopen("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics", purego.RTLD_LAZY|purego.RTLD_LOCAL)
		if err != nil {
			winErr = err
			return
		}
		cf, err := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_LAZY|purego.RTLD_LOCAL)
		if err != nil {
			winErr = err
			return
		}
		api := &darwinWinAPI{}
		purego.RegisterLibFunc(&api.windowListCopyInfo, cg, "CGWindowListCopyWindowInfo")
		purego.RegisterLibFunc(&api.rectMakeWithDict, cg, "CGRectMakeWithDictionaryRepresentation")
		purego.RegisterLibFunc(&api.cfBooleanGetValue, cf, "CFBooleanGetValue")
		purego.RegisterLibFunc(&api.cfArrayGetCount, cf, "CFArrayGetCount")
		purego.RegisterLibFunc(&api.cfArrayGetValueAtIndex, cf, "CFArrayGetValueAtIndex")
		purego.RegisterLibFunc(&api.cfDictGetValue, cf, "CFDictionaryGetValue")
		purego.RegisterLibFunc(&api.cfStringCreateUTF8, cf, "CFStringCreateWithCString")
		purego.RegisterLibFunc(&api.cfStringGetCString, cf, "CFStringGetCString")
		purego.RegisterLibFunc(&api.cfNumberGetValue, cf, "CFNumberGetValue")
		winAPI = api
	})
	return winAPI, winErr
}

func (b *darwinBackend) cfStr(api *darwinWinAPI, s string) uintptr {
	buf := append([]byte(s), 0)
	return api.cfStringCreateUTF8(0, &buf[0], cfStringEncodingUTF8)
}

func (b *darwinBackend) goStr(api *darwinWinAPI, cf uintptr) string {
	if cf == 0 {
		return ""
	}
	var buf [1024]byte
	if !api.cfStringGetCString(cf, &buf[0], int64(len(buf)), cfStringEncodingUTF8) {
		return ""
	}
	n := 0
	for n < len(buf) && buf[n] != 0 {
		n++
	}
	return string(buf[:n])
}

func (b *darwinBackend) cfInt64(api *darwinWinAPI, cf uintptr) (int64, bool) {
	if cf == 0 {
		return 0, false
	}
	var v int64
	if api.cfNumberGetValue(cf, cfNumberSInt64Type, unsafe.Pointer(&v)) {
		return v, true
	}
	var v32 int32
	if api.cfNumberGetValue(cf, cfNumberSInt32Type, unsafe.Pointer(&v32)) {
		return int64(v32), true
	}
	return 0, false
}

// Windows lists visible layer-0 application windows in z-order via CoreGraphics.
func (b *darwinBackend) Windows() ([]Window, error) {
	return b.listWindows(cgWindowListOptionOnScreenOnly)
}

func (b *darwinBackend) AllWindows() ([]Window, error) { return b.listWindows(0) }

func (b *darwinBackend) listWindows(options uint32) ([]Window, error) {
	api, err := loadWinAPI()
	if err != nil {
		return nil, err
	}
	arr := api.windowListCopyInfo(options|cgWindowListExcludeDesktopElements, 0)
	if arr == 0 {
		return nil, fmt.Errorf("CGWindowListCopyWindowInfo returned null")
	}
	defer b.cg.cfRelease(arr)

	kOnscreen := b.cfStr(api, "kCGWindowIsOnscreen")
	kNumber := b.cfStr(api, "kCGWindowNumber")
	kPID := b.cfStr(api, "kCGWindowOwnerPID")
	kOwner := b.cfStr(api, "kCGWindowOwnerName")
	kName := b.cfStr(api, "kCGWindowName")
	kLayer := b.cfStr(api, "kCGWindowLayer")
	kBounds := b.cfStr(api, "kCGWindowBounds")
	defer func() {
		for _, k := range []uintptr{kOnscreen, kNumber, kPID, kOwner, kName, kLayer, kBounds} {
			if k != 0 {
				b.cg.cfRelease(k)
			}
		}
	}()

	n := api.cfArrayGetCount(arr)
	var out []Window
	for i := int64(0); i < n; i++ {
		dict := api.cfArrayGetValueAtIndex(arr, i)
		if dict == 0 {
			continue
		}
		layer, _ := b.cfInt64(api, api.cfDictGetValue(dict, kLayer))
		if layer != 0 {
			continue
		}
		id, ok := b.cfInt64(api, api.cfDictGetValue(dict, kNumber))
		if !ok || id <= 0 {
			continue
		}
		pid, _ := b.cfInt64(api, api.cfDictGetValue(dict, kPID))
		app := b.goStr(api, api.cfDictGetValue(dict, kOwner))
		title := b.goStr(api, api.cfDictGetValue(dict, kName))
		var r cgRect
		if bDict := api.cfDictGetValue(dict, kBounds); bDict == 0 || !api.rectMakeWithDict(bDict, &r) {
			continue
		}
		if r.W < 80 || r.H < 60 {
			continue
		}
		on := api.cfDictGetValue(dict, kOnscreen)
		out = append(out, Window{
			Offscreen: options == 0 && (on == 0 || !api.cfBooleanGetValue(on)),
			ID:        uint32(id),
			PID:       int32(pid),
			App:       app,
			Title:     title,
			Layer:     int(layer),
			OriginX:   r.X,
			OriginY:   r.Y,
			LogicalW:  r.W,
			LogicalH:  r.H,
		})
	}
	return out, nil
}

// CaptureWindow captures a single window by CGWindowID without raising it to the foreground.
func (b *darwinBackend) CaptureWindow(ctx context.Context, win Window) (image.Image, error) {
	base := filepath.Join(os.TempDir(), fmt.Sprintf("ir-cu-win-%d-%d", os.Getpid(), time.Now().UnixNano()))
	wid := fmt.Sprintf("%d", win.ID)

	bmpPath := base + ".bmp"
	defer os.Remove(bmpPath)
	cmd := exec.CommandContext(ctx, "/usr/sbin/screencapture", "-x", "-o", "-l", wid, "-t", "bmp", bmpPath)
	if out, err := cmd.CombinedOutput(); err == nil {
		if f, err := os.Open(bmpPath); err == nil {
			img, decErr := bmp.Decode(f)
			f.Close()
			if decErr == nil {
				return img, nil
			}
		}
	} else if !b.cg.preflightScreenCapture() {
		return nil, fmt.Errorf("screencapture denied (Screen Recording permission missing): %s", strings.TrimSpace(string(out)))
	}

	pngPath := base + ".png"
	defer os.Remove(pngPath)
	cmd = exec.CommandContext(ctx, "/usr/sbin/screencapture", "-x", "-o", "-l", wid, "-t", "png", pngPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("screencapture window %d failed: %w (%s)", win.ID, err, strings.TrimSpace(string(out)))
	}
	f, err := os.Open(pngPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	img, _, err := image.Decode(f)
	if err != nil {
		return nil, fmt.Errorf("decode window png: %w", err)
	}
	return img, nil
}

//go:build darwin

package icu

import (
	"bytes"
	"context"
	"fmt"
	"image"
	_ "image/png"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"

	"github.com/ebitengine/purego"
	"golang.org/x/image/bmp"
)

type cgPoint struct {
	X, Y float64
}

// Flat layout matches Apple's 64-bit CGRect (4 float64s in d0..d3 on arm64).
type cgRect struct {
	X, Y, W, H float64
}

const (
	cgEventLeftMouseDown     = 1
	cgEventLeftMouseUp       = 2
	cgEventRightMouseDown    = 3
	cgEventRightMouseUp      = 4
	cgEventMouseMoved        = 5
	cgEventLeftMouseDragged  = 6
	cgEventRightMouseDragged = 7
	cgEventOtherMouseDown    = 25
	cgEventOtherMouseUp      = 26
	cgEventOtherMouseDragged = 27

	cgMouseButtonLeft   = 0
	cgMouseButtonRight  = 1
	cgMouseButtonCenter = 2

	cgMouseEventClickState = 1
	cgScrollEventUnitLine  = 1

	cgFlagMaskShift     uint64 = 0x00020000
	cgFlagMaskControl   uint64 = 0x00040000
	cgFlagMaskAlternate uint64 = 0x00080000
	cgFlagMaskCommand   uint64 = 0x00100000
)

type darwinCG struct {
	mainDisplayID            func() uint32
	getActiveDisplayList     func(maxDisplays uint32, activeDisplays *uint32, displayCount *uint32) int32
	displayBounds            func(display uint32) cgRect
	displayCopyMode          func(display uint32) uintptr
	displayModePixelW        func(mode uintptr) uintptr
	displayModePixelH        func(mode uintptr) uintptr
	displayModeRelease       func(mode uintptr)
	preflightScreenCapture   func() bool
	axIsProcessTrusted       func() bool
	windowLocal              bool
	setWindowLocation        func(event uintptr, x, y float64)
	eventSetLocation         func(event uintptr, pt cgPoint)
	eventCreateMouseEvent    func(source uintptr, mouseType uint32, pt cgPoint, mouseButton uint32) uintptr
	eventSetIntField         func(event uintptr, field uint32, value int64)
	eventCreateScrollWheel2  func(source uintptr, units uint32, wheelCount uint32, wheel1, wheel2, wheel3 int32) uintptr
	eventCreateKeyboardEvent func(source uintptr, virtualKey uint16, keyDown bool) uintptr
	eventSetFlags            func(event uintptr, flags uint64)
	eventSetUnicodeString    func(event uintptr, stringLength uintptr, unicodeString *uint16)
	eventPostToPID           func(pid int32, event uintptr)
	cfRelease                func(cf uintptr)
}

var (
	cgOnce sync.Once
	cgAPI  *darwinCG
	cgErr  error
)

func loadCG() (*darwinCG, error) {
	cgOnce.Do(func() {
		cg, err := purego.Dlopen("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics", purego.RTLD_LAZY|purego.RTLD_LOCAL)
		if err != nil {
			cgErr = fmt.Errorf("dlopen CoreGraphics: %w", err)
			return
		}
		cf, err := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_LAZY|purego.RTLD_LOCAL)
		if err != nil {
			cgErr = fmt.Errorf("dlopen CoreFoundation: %w", err)
			return
		}
		as, err := purego.Dlopen("/System/Library/Frameworks/ApplicationServices.framework/ApplicationServices", purego.RTLD_LAZY|purego.RTLD_LOCAL)
		if err != nil {
			cgErr = fmt.Errorf("dlopen ApplicationServices: %w", err)
			return
		}

		api := &darwinCG{}
		purego.RegisterLibFunc(&api.mainDisplayID, cg, "CGMainDisplayID")
		purego.RegisterLibFunc(&api.getActiveDisplayList, cg, "CGGetActiveDisplayList")
		purego.RegisterLibFunc(&api.displayBounds, cg, "CGDisplayBounds")
		purego.RegisterLibFunc(&api.displayCopyMode, cg, "CGDisplayCopyDisplayMode")
		purego.RegisterLibFunc(&api.displayModePixelW, cg, "CGDisplayModeGetPixelWidth")
		purego.RegisterLibFunc(&api.displayModePixelH, cg, "CGDisplayModeGetPixelHeight")
		purego.RegisterLibFunc(&api.displayModeRelease, cg, "CGDisplayModeRelease")
		purego.RegisterLibFunc(&api.preflightScreenCapture, cg, "CGPreflightScreenCaptureAccess")
		purego.RegisterLibFunc(&api.axIsProcessTrusted, as, "AXIsProcessTrusted")
		version, _ := syscall.Sysctl("kern.osproductversion")
		major, _, _ := strings.Cut(version, ".")
		n, _ := strconv.Atoi(major)
		api.windowLocal = n >= 27
		if sym, err := purego.Dlsym(cg, "CGEventSetWindowLocation"); err == nil && n > 0 {
			purego.RegisterFunc(&api.setWindowLocation, sym)
		}
		purego.RegisterLibFunc(&api.eventSetLocation, cg, "CGEventSetLocation")
		purego.RegisterLibFunc(&api.eventCreateMouseEvent, cg, "CGEventCreateMouseEvent")
		purego.RegisterLibFunc(&api.eventSetIntField, cg, "CGEventSetIntegerValueField")
		purego.RegisterLibFunc(&api.eventCreateScrollWheel2, cg, "CGEventCreateScrollWheelEvent2")
		purego.RegisterLibFunc(&api.eventCreateKeyboardEvent, cg, "CGEventCreateKeyboardEvent")
		purego.RegisterLibFunc(&api.eventSetFlags, cg, "CGEventSetFlags")
		purego.RegisterLibFunc(&api.eventSetUnicodeString, cg, "CGEventKeyboardSetUnicodeString")
		purego.RegisterLibFunc(&api.eventPostToPID, cg, "CGEventPostToPid")
		purego.RegisterLibFunc(&api.cfRelease, cf, "CFRelease")
		cgAPI = api
	})
	return cgAPI, cgErr
}

type darwinBackend struct {
	cg *darwinCG
}

// NewNativeBackend creates the macOS pure-Go backend.
func NewNativeBackend() (Backend, error) {
	cg, err := loadCG()
	if err != nil {
		return nil, err
	}
	return &darwinBackend{cg: cg}, nil
}

func (b *darwinBackend) Permissions() Permissions {
	sr := b.cg.preflightScreenCapture()
	ax := b.cg.axIsProcessTrusted()
	var missing []string
	if !sr {
		missing = append(missing, "Screen Recording")
	}
	if !ax {
		missing = append(missing, "Accessibility")
	}
	hint := ""
	if len(missing) > 0 {
		hint = fmt.Sprintf("Grant %s to this terminal/app in System Settings -> Privacy & Security", strings.Join(missing, " and "))
	}
	return Permissions{
		ScreenRecording: sr,
		Accessibility:   ax,
		Hint:            hint,
	}
}

func (b *darwinBackend) Displays() ([]Display, error) {
	var ids [16]uint32
	var count uint32
	if rc := b.cg.getActiveDisplayList(uint32(len(ids)), &ids[0], &count); rc != 0 {
		return nil, fmt.Errorf("CGGetActiveDisplayList failed: %d", rc)
	}
	mainID := b.cg.mainDisplayID()
	out := make([]Display, 0, count)
	for i := uint32(0); i < count; i++ {
		id := ids[i]
		r := b.cg.displayBounds(id)
		var pw, ph int
		if mode := b.cg.displayCopyMode(id); mode != 0 {
			pw = int(b.cg.displayModePixelW(mode))
			ph = int(b.cg.displayModePixelH(mode))
			b.cg.displayModeRelease(mode)
		}
		if pw <= 0 {
			pw = int(math.Round(r.W))
		}
		if ph <= 0 {
			ph = int(math.Round(r.H))
		}
		scale := 1.0
		if r.W > 0 {
			scale = math.Round(float64(pw)/r.W*100) / 100
		}
		out = append(out, Display{
			Index:    int(i),
			ID:       id,
			Main:     id == mainID,
			OriginX:  r.X,
			OriginY:  r.Y,
			LogicalW: r.W,
			LogicalH: r.H,
			PixelW:   pw,
			PixelH:   ph,
			Scale:    scale,
		})
	}
	return out, nil
}

func (b *darwinBackend) Capture(ctx context.Context, display Display) (image.Image, error) {
	// Use macOS screencapture (ScreenCaptureKit-backed on modern macOS, works across macOS 15-27+).
	// Prefer BMP first to avoid PNG compression overhead (~5x faster encode/decode), fallback to PNG.
	tmpDir := os.TempDir()
	base := filepath.Join(tmpDir, fmt.Sprintf("ir-cu-cap-%d-%d", os.Getpid(), time.Now().UnixNano()))
	displayArg := fmt.Sprintf("%d", display.Index+1)

	bmpPath := base + ".bmp"
	defer os.Remove(bmpPath)
	cmd := exec.CommandContext(ctx, "/usr/sbin/screencapture", "-x", "-t", "bmp", "-D", displayArg, bmpPath)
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
	cmd = exec.CommandContext(ctx, "/usr/sbin/screencapture", "-x", "-t", "png", "-D", displayArg, pngPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		if !b.cg.preflightScreenCapture() {
			return nil, fmt.Errorf("screencapture failed (Screen Recording permission missing): %s", strings.TrimSpace(string(out)))
		}
		return nil, fmt.Errorf("screencapture failed: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	f, err := os.Open(pngPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	img, _, err := image.Decode(f)
	if err != nil {
		return nil, fmt.Errorf("decode captured png: %w", err)
	}
	return img, nil
}

func (b *darwinBackend) requireAccessibility() error {
	if !b.cg.axIsProcessTrusted() {
		return fmt.Errorf("accessibility permission not granted; allow this terminal/app in System Settings -> Privacy & Security -> Accessibility")
	}
	return nil
}

// Each gesture owns its destination. Even if the window disappears halfway
// through a drag, its mouse-up must never be sent to the user's desktop.
type darwinInput struct {
	*darwinBackend
	window     Window
	group      int64
	showCursor bool
	flags      uint64
	last       FloatPoint
	primed     bool // the gesture's activation primer is out
	keyed      bool // keyWithoutRaise made the window key; Done undoes it
	dragging   bool
}

func (b *darwinBackend) Input(w Window, showCursor bool) (Input, error) {
	if err := b.requireAccessibility(); err != nil {
		return nil, err
	}
	if w.ID == 0 || w.PID <= 0 {
		return nil, fmt.Errorf("no window owner at target; take a fresh shot --window ID")
	}
	if b.cg.setWindowLocation == nil {
		return nil, fmt.Errorf("window-directed input unavailable on this macOS version")
	}
	wins, err := b.AllWindows()
	if err != nil {
		return nil, err
	}
	for _, live := range wins {
		if sameFrame(live, w) {
			return &darwinInput{darwinBackend: b, window: live, showCursor: showCursor && !live.Offscreen, group: time.Now().UnixNano()}, nil
		}
	}
	return nil, fmt.Errorf("window %d moved or closed; take a fresh screenshot", w.ID)
}

func (b *darwinInput) Point(pt FloatPoint, pressed bool) {
	if b.showCursor {
		showPointer(pt, pressed)
	}
}

func (b *darwinInput) LastInputMethod() string { return "cg_event" }

func (b *darwinInput) Hold(mods []Modifier) { b.flags = modifierFlags(mods) }

// Done ends the gesture: a window made key for it is let go.
func (b *darwinInput) Done() {
	if b.keyed {
		b.keyed = false
		b.postActivation(false)
	}
}

// prime readies a background window for its first press: it becomes key
// inside its own app, unraised. No activation primer click: one at (-1,-1)
// raised the window over the person's (Maps, measured on the Mac).
func (b *darwinInput) prime() {
	if b.primed {
		return
	}
	b.primed = true
	b.keyed = b.keyWithoutRaise()
}

// Keyboard events are delivered by PID. Do not send a shortcut to a different
// window of the same app, even when the app itself is in the background.
func (b *darwinInput) checkKeyboard() error {
	wins, err := b.Windows()
	if err != nil {
		return err
	}
	for _, w := range wins {
		if w.PID == b.window.PID {
			if sameFrame(w, b.window) {
				return nil
			}
			break
		}
	}
	return fmt.Errorf("window %d is not the application's first visible window; keyboard input withheld", b.window.ID)
}

// WindowServer needs both the global event location and a separate location
// stamp. macOS 27 changed the latter to window-local coordinates (trycua/cua#5492).
func (b *darwinInput) pointer(ev uintptr, pt FloatPoint) error {
	w := b.window
	if !(pt.X >= w.OriginX && pt.Y >= w.OriginY && pt.X < w.OriginX+w.LogicalW && pt.Y < w.OriginY+w.LogicalH) {
		return fmt.Errorf("target outside window %d", w.ID)
	}
	loc := cgPoint{X: pt.X, Y: pt.Y}
	b.cg.eventSetFlags(ev, b.flags)
	b.cg.eventSetLocation(ev, loc)
	if b.cg.windowLocal {
		loc.X -= w.OriginX
		loc.Y -= w.OriginY
	}
	b.cg.setWindowLocation(ev, loc.X, loc.Y)
	// Window number and the two window-under-pointer fields must agree.
	for _, field := range []uint32{51, 91, 92} {
		b.cg.eventSetIntField(ev, field, int64(w.ID))
	}
	b.cg.eventSetIntField(ev, 58, b.group)
	b.post(ev)
	b.last = pt
	return nil
}

func (b *darwinInput) post(ev uintptr) {
	b.cg.eventSetIntField(ev, 40, int64(b.window.PID)) // kCGEventTargetUnixProcessID
	b.cg.eventPostToPID(b.window.PID, ev)
}

func (b *darwinInput) mouse(pt FloatPoint, kind, button uint32, clickState int) error {
	ev := b.cg.eventCreateMouseEvent(0, kind, cgPoint{X: pt.X, Y: pt.Y}, button)
	if ev == 0 {
		return fmt.Errorf("CGEventCreateMouseEvent failed")
	}
	defer b.cg.cfRelease(ev)
	b.cg.eventSetIntField(ev, cgMouseEventClickState, int64(clickState))
	b.cg.eventSetIntField(ev, 3, int64(button))
	// Field 0 marks the phase: 2 a move, 3 the gesture (Cua Driver's recipe).
	// A click carries the window-directed subtype 3; a drag is a plain drag.
	up := kind == cgEventLeftMouseUp || kind == cgEventRightMouseUp || kind == cgEventOtherMouseUp
	switch kind {
	case cgEventMouseMoved:
		b.cg.eventSetIntField(ev, 0, 2)
		b.cg.eventSetIntField(ev, 7, 3)
	case cgEventLeftMouseDragged, cgEventRightMouseDragged, cgEventOtherMouseDragged:
		b.dragging = true
		b.cg.eventSetIntField(ev, 0, 3)
		b.cg.eventSetIntField(ev, 4, int64(math.Round(pt.X)-math.Round(b.last.X)))
		b.cg.eventSetIntField(ev, 5, int64(math.Round(pt.Y)-math.Round(b.last.Y)))
	default:
		b.cg.eventSetIntField(ev, 0, 3)
		if !(up && b.dragging) {
			b.cg.eventSetIntField(ev, 7, 3)
		}
	}
	if up {
		b.dragging = false
	}
	if err := b.pointer(ev, pt); err != nil {
		return err
	}
	switch kind {
	case cgEventMouseMoved, cgEventLeftMouseUp, cgEventRightMouseUp, cgEventOtherMouseUp:
		b.Point(pt, false)
	default:
		b.Point(pt, true)
	}
	return nil
}

func (b *darwinInput) Move(pt FloatPoint) error {
	return b.mouse(pt, cgEventMouseMoved, cgMouseButtonLeft, 0)
}

func (b *darwinInput) DragMove(pt FloatPoint, btn Button) error {
	switch btn {
	case ButtonRight:
		return b.mouse(pt, cgEventRightMouseDragged, cgMouseButtonRight, 1)
	case ButtonMiddle:
		return b.mouse(pt, cgEventOtherMouseDragged, cgMouseButtonCenter, 1)
	default:
		return b.mouse(pt, cgEventLeftMouseDragged, cgMouseButtonLeft, 1)
	}
}

func (b *darwinInput) MouseButton(pt FloatPoint, btn Button, down bool, clickState int) error {
	kind, button := uint32(cgEventLeftMouseDown), uint32(cgMouseButtonLeft)
	switch btn {
	case ButtonRight:
		kind, button = cgEventRightMouseDown, cgMouseButtonRight
	case ButtonMiddle:
		kind, button = cgEventOtherMouseDown, cgMouseButtonCenter
	}
	if down {
		b.prime()
	} else {
		kind++ // Each CG mouse-up code follows its down code.
	}
	return b.mouse(pt, kind, button, clickState)
}

func (b *darwinInput) Scroll(pt FloatPoint, dx, dy int) error {
	ev := b.cg.eventCreateScrollWheel2(0, cgScrollEventUnitLine, 2, int32(dy*3), int32(dx*3), 0)
	if ev == 0 {
		return fmt.Errorf("CGEventCreateScrollWheelEvent2 failed")
	}
	defer b.cg.cfRelease(ev)
	return b.pointer(ev, pt)
}

func (b *darwinInput) PinchZoom(_ FloatPoint, delta int) error {
	key := KeyCode("=")
	steps := delta
	if delta < 0 {
		key = KeyCode("-")
		steps = -delta
	}
	for i := 0; i < steps; i++ {
		if err := b.PressKey([]Modifier{ModMeta}, key); err != nil {
			return err
		}
		if i+1 < steps {
			time.Sleep(40 * time.Millisecond)
		}
	}
	return nil
}

func (b *darwinInput) TypeText(text string, paste bool) error {
	if err := b.checkKeyboard(); err != nil {
		return err
	}
	if text == "" {
		return nil
	}
	// Only an explicit --paste may temporarily use the system clipboard.
	if paste {
		return b.pasteText(text)
	}
	for _, r := range text {
		units := utf16.Encode([]rune{r})
		down := b.cg.eventCreateKeyboardEvent(0, 0, true)
		up := b.cg.eventCreateKeyboardEvent(0, 0, false)
		if down == 0 || up == 0 {
			if down != 0 {
				b.cg.cfRelease(down)
			}
			if up != 0 {
				b.cg.cfRelease(up)
			}
			return fmt.Errorf("CGEventCreateKeyboardEvent(unicode) failed")
		}
		b.cg.eventSetFlags(down, 0)
		b.cg.eventSetFlags(up, 0)
		b.cg.eventSetUnicodeString(down, uintptr(len(units)), &units[0])
		b.cg.eventSetUnicodeString(up, uintptr(len(units)), &units[0])
		b.post(down)
		time.Sleep(5 * time.Millisecond)
		b.post(up)
		b.cg.cfRelease(down)
		b.cg.cfRelease(up)
		time.Sleep(5 * time.Millisecond)
	}
	return nil
}

func (b *darwinInput) pasteText(text string) error {
	// Best-effort backup and restore of plain-text clipboard around Cmd+V.
	// Explicitly force UTF-8 locale: under launchd/SSH where LANG is unset, macOS pbcopy
	// silently drops non-ASCII (CJK) bytes unless LC_CTYPE=UTF-8 is present.
	utf8Env := append(os.Environ(), "LC_CTYPE=UTF-8", "LANG=en_US.UTF-8")
	prevCmd := exec.Command("/usr/bin/pbpaste")
	prevCmd.Env = utf8Env
	prev, prevErr := prevCmd.Output()

	cp := exec.Command("/usr/bin/pbcopy")
	cp.Env = utf8Env
	cp.Stdin = strings.NewReader(text)
	if err := cp.Run(); err != nil {
		return fmt.Errorf("pbcopy failed: %w", err)
	}
	time.Sleep(35 * time.Millisecond)
	err := b.PressKey([]Modifier{ModMeta}, KeyCode("v"))
	if err == nil {
		time.Sleep(260 * time.Millisecond)
	}
	if prevErr == nil {
		restore := exec.Command("/usr/bin/pbcopy")
		restore.Env = utf8Env
		restore.Stdin = bytes.NewReader(prev)
		_ = restore.Run()
	}
	return err
}

var darwinKeyCodes = map[KeyCode]uint16{
	"a": 0x00, "s": 0x01, "d": 0x02, "f": 0x03, "h": 0x04, "g": 0x05, "z": 0x06, "x": 0x07,
	"c": 0x08, "v": 0x09, "b": 0x0B, "q": 0x0C, "w": 0x0D, "e": 0x0E, "r": 0x0F, "y": 0x10,
	"t": 0x11, "1": 0x12, "2": 0x13, "3": 0x14, "4": 0x15, "6": 0x16, "5": 0x17, "=": 0x18,
	"9": 0x19, "7": 0x1A, "-": 0x1B, "8": 0x1C, "0": 0x1D, "]": 0x1E, "o": 0x1F, "u": 0x20,
	"[": 0x21, "i": 0x22, "p": 0x23, "enter": 0x24, "l": 0x25, "j": 0x26, "'": 0x27, "k": 0x28,
	";": 0x29, "\\": 0x2A, ",": 0x2B, "/": 0x2C, "n": 0x2D, "m": 0x2E, ".": 0x2F, "tab": 0x30,
	"space": 0x31, "`": 0x32, "backspace": 0x33, "esc": 0x35,
	"f1": 0x7A, "f2": 0x78, "f3": 0x63, "f4": 0x76, "f5": 0x60, "f6": 0x61,
	"f7": 0x62, "f8": 0x64, "f9": 0x65, "f10": 0x6D, "f11": 0x67, "f12": 0x6F,
	"home": 0x73, "pageup": 0x74, "delete": 0x75, "end": 0x77, "pagedown": 0x79,
	"left": 0x7B, "right": 0x7C, "down": 0x7D, "up": 0x7E,
}

var darwinModKeyCodes = map[Modifier]uint16{
	ModMeta:  0x37,
	ModShift: 0x38,
	ModAlt:   0x3A,
	ModCtrl:  0x3B,
}

func modifierFlags(mods []Modifier) uint64 {
	var flags uint64
	for _, m := range mods {
		switch m {
		case ModShift:
			flags |= cgFlagMaskShift
		case ModCtrl:
			flags |= cgFlagMaskControl
		case ModAlt:
			flags |= cgFlagMaskAlternate
		case ModMeta:
			flags |= cgFlagMaskCommand
		}
	}
	return flags
}

func (b *darwinInput) PressKey(mods []Modifier, key KeyCode) error {
	if err := b.checkKeyboard(); err != nil {
		return err
	}
	vk, ok := darwinKeyCodes[key]
	if !ok {
		return fmt.Errorf("unsupported macOS key %q", key)
	}
	flags := modifierFlags(mods)

	// Send modifier keys before the primary key (required by WKWebView/Electron shortcuts like Cmd+V)
	// and always release them in reverse order.
	var held []uint16
	var curFlags uint64
	defer func() {
		for i := len(held) - 1; i >= 0; i-- {
			if ev := b.cg.eventCreateKeyboardEvent(0, held[i], false); ev != 0 {
				b.post(ev)
				b.cg.cfRelease(ev)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	for _, m := range mods {
		if mvk, ok := darwinModKeyCodes[m]; ok {
			curFlags |= modifierFlags([]Modifier{m})
			if ev := b.cg.eventCreateKeyboardEvent(0, mvk, true); ev != 0 {
				b.cg.eventSetFlags(ev, curFlags)
				b.post(ev)
				b.cg.cfRelease(ev)
				held = append(held, mvk)
				time.Sleep(15 * time.Millisecond)
			}
		}
	}

	down := b.cg.eventCreateKeyboardEvent(0, vk, true)
	up := b.cg.eventCreateKeyboardEvent(0, vk, false)
	if down == 0 || up == 0 {
		if down != 0 {
			b.cg.cfRelease(down)
		}
		if up != 0 {
			b.cg.cfRelease(up)
		}
		return fmt.Errorf("CGEventCreateKeyboardEvent failed for %q", key)
	}
	defer b.cg.cfRelease(down)
	defer b.cg.cfRelease(up)

	b.cg.eventSetFlags(down, flags)
	b.cg.eventSetFlags(up, flags)
	b.post(down)
	time.Sleep(35 * time.Millisecond)
	b.post(up)
	time.Sleep(15 * time.Millisecond)
	return nil
}

//go:build windows

package icu

import (
	"fmt"
	"math"
	"runtime"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	procPostMessageW           = user32.NewProc("PostMessageW")
	procScreenToClient         = user32.NewProc("ScreenToClient")
	procChildWindowFromPointEx = user32.NewProc("ChildWindowFromPointEx")
	procGetGUIThreadInfo       = user32.NewProc("GetGUIThreadInfo")
	procAttachThreadInput      = user32.NewProc("AttachThreadInput")
	procGetKeyboardState       = user32.NewProc("GetKeyboardState")
	procSetKeyboardState       = user32.NewProc("SetKeyboardState")
	procMapVirtualKeyW         = user32.NewProc("MapVirtualKeyW")
	procOpenClipboard          = user32.NewProc("OpenClipboard")
	procCloseClipboard         = user32.NewProc("CloseClipboard")
	procEmptyClipboard         = user32.NewProc("EmptyClipboard")
	procSetClipboardData       = user32.NewProc("SetClipboardData")
	procGlobalAlloc            = kernel32.NewProc("GlobalAlloc")
	procGlobalLock             = kernel32.NewProc("GlobalLock")
	procGlobalUnlock           = kernel32.NewProc("GlobalUnlock")
	procRtlMoveMemory          = kernel32.NewProc("RtlMoveMemory")
)

const (
	wmMouseMove   = 0x0200
	wmLButtonDown = 0x0201
	wmLButtonUp   = 0x0202
	wmLButtonDbl  = 0x0203
	wmRButtonDown = 0x0204
	wmRButtonDbl  = 0x0206
	wmMButtonDown = 0x0207
	wmMButtonDbl  = 0x0209
	wmMouseWheel  = 0x020A
	wmMouseHWheel = 0x020E
	wmKeyDown     = 0x0100
	wmKeyUp       = 0x0101
	wmChar        = 0x0102
	wmSysKeyDown  = 0x0104
	wmSysKeyUp    = 0x0105
	wmPaste       = 0x0302

	mkLButton = 0x01
	mkRButton = 0x02
	mkShift   = 0x04
	mkControl = 0x08
	mkMButton = 0x10

	cwpSkipInvisible   = 1
	cwpSkipDisabled    = 2
	cwpSkipTransparent = 4
)

// winInput posts window messages to one top-level window and its children.
// Posted messages move nothing on screen and activate nothing; the person's
// mouse and keyboard stay theirs.
type winInput struct {
	window   Window
	hwnd     windows.HWND
	cursor   *Cursor
	mods     []Modifier
	buttons  uintptr      // MK_*BUTTON held by this gesture
	captured windows.HWND // the child that took the press, as a mouse capture would
	done     func()       // pointerActing's
}

func (b *winBackend) Input(w Window, cursor *Cursor) (Input, error) {
	var live Window
	var ok bool
	physical(func() {
		h := windows.HWND(uintptr(w.ID))
		if v, _, _ := procIsWindow.Call(uintptr(h)); v != 0 {
			live, ok = describe(h)
		}
	})
	if !ok || !sameFrame(live, w) {
		return nil, fmt.Errorf("window %d moved or closed; take a fresh screenshot", w.ID)
	}
	if live.Offscreen {
		cursor = nil
	}
	return &winInput{window: live, hwnd: windows.HWND(uintptr(w.ID)), cursor: cursor, done: pointerActing()}, nil
}

func (in *winInput) Point(pt FloatPoint, pressed bool) {
	if in.cursor != nil {
		showPointer(*in.cursor, pt, pressed, uintptr(in.hwnd))
	}
}

func (in *winInput) Hold(mods []Modifier) { in.mods = mods }

func (in *winInput) Done() { in.done() }

func (in *winInput) LastInputMethod() string { return "post_message" }

func (in *winInput) keys() uintptr {
	k := in.buttons
	for _, m := range in.mods {
		switch m {
		case ModShift:
			k |= mkShift
		case ModCtrl:
			k |= mkControl
		}
	}
	return k
}

func lparam(x, y int32) uintptr {
	return uintptr(uint32(uint16(int16(x))) | uint32(uint16(int16(y)))<<16)
}

func (in *winInput) popupAt(pt FloatPoint) windows.HWND {
	px, py := int32(math.Round(pt.X)), int32(math.Round(pt.Y))
	for _, p := range winClientPopups(in.hwnd, in.window.PID) {
		if px >= p.rect.Left && px < p.rect.Right && py >= p.rect.Top && py < p.rect.Bottom {
			return p.hwnd
		}
	}
	return 0
}

// childAt is the deepest child window under a screen point (including owned
// popups and context menus) and the point in its client coordinates, scaled to
// the window's own DPI. Call within physical.
func (in *winInput) childAt(pt FloatPoint) (windows.HWND, int32, int32, error) {
	h := in.hwnd
	if in.captured != 0 {
		h = in.captured
	} else {
		if pop := in.popupAt(pt); pop != 0 {
			h = pop
		} else {
			w := in.window
			if !(pt.X >= w.OriginX && pt.Y >= w.OriginY && pt.X < w.OriginX+w.LogicalW && pt.Y < w.OriginY+w.LogicalH) {
				return 0, 0, 0, fmt.Errorf("target outside window %d", w.ID)
			}
		}
		for {
			p := [2]int32{int32(math.Round(pt.X)), int32(math.Round(pt.Y))}
			procScreenToClient.Call(uintptr(h), uintptr(unsafe.Pointer(&p)))
			c, _, _ := procChildWindowFromPointEx.Call(uintptr(h), uintptr(uint32(p[0]))|uintptr(uint32(p[1]))<<32, cwpSkipInvisible|cwpSkipDisabled|cwpSkipTransparent)
			if c == 0 || windows.HWND(c) == h {
				break
			}
			h = windows.HWND(c)
		}
	}
	p := [2]int32{int32(math.Round(pt.X)), int32(math.Round(pt.Y))}
	procScreenToClient.Call(uintptr(h), uintptr(unsafe.Pointer(&p)))
	s := windowScale(h)
	return h, int32(math.Round(float64(p[0]) * s)), int32(math.Round(float64(p[1]) * s)), nil
}

func post(h windows.HWND, msg uint32, w, l uintptr) error {
	if r, _, err := procPostMessageW.Call(uintptr(h), uintptr(msg), w, l); r == 0 {
		if err == windows.ERROR_ACCESS_DENIED {
			return fmt.Errorf("target window is elevated (UAC/UIPI); run icu with matching privilege")
		}
		return fmt.Errorf("PostMessage %#x: %v", msg, err)
	}
	return nil
}

func (in *winInput) mouse(pt FloatPoint, msg uint32) (err error) {
	physical(func() {
		var h windows.HWND
		var x, y int32
		if h, x, y, err = in.childAt(pt); err == nil {
			err = post(h, msg, in.keys(), lparam(x, y))
		}
	})
	return err
}

func (in *winInput) Move(pt FloatPoint) error {
	if err := in.mouse(pt, wmMouseMove); err != nil {
		return err
	}
	in.Point(pt, in.buttons != 0)
	return nil
}

func (in *winInput) DragMove(pt FloatPoint, _ Button) error { return in.Move(pt) }

func (in *winInput) MouseButton(pt FloatPoint, btn Button, down bool, clickState int) error {
	msg, flag := uint32(wmLButtonDown), uintptr(mkLButton)
	dbl := uint32(wmLButtonDbl)
	switch btn {
	case ButtonRight:
		msg, flag, dbl = wmRButtonDown, mkRButton, wmRButtonDbl
	case ButtonMiddle:
		msg, flag, dbl = wmMButtonDown, mkMButton, wmMButtonDbl
	}
	if down {
		if clickState == 2 {
			msg = dbl
		}
		var err error
		physical(func() {
			var h windows.HWND
			var x, y int32
			if h, x, y, err = in.childAt(pt); err == nil {
				in.buttons |= flag
				in.captured = h
				err = post(h, msg, in.keys(), lparam(x, y))
			}
		})
		in.Point(pt, true)
		return err
	}
	in.buttons &^= flag
	err := in.mouse(pt, msg+1) // Each WM_*BUTTONUP follows its WM_*BUTTONDOWN.
	if in.buttons == 0 {
		in.captured = 0
	}
	in.Point(pt, false)
	return err
}

// Scroll posts wheel notches to the window under the point. The wheel
// messages carry screen coordinates.
func (in *winInput) Scroll(pt FloatPoint, dx, dy int) (err error) {
	return in.wheel(pt, dx, dy, in.keys())
}

func (in *winInput) wheel(pt FloatPoint, dx, dy int, keys uintptr) (err error) {
	physical(func() {
		var h windows.HWND
		if h, _, _, err = in.childAt(pt); err != nil {
			return
		}
		s := windowScale(h)
		l := lparam(int32(math.Round(pt.X*s)), int32(math.Round(pt.Y*s)))
		for _, axis := range []struct {
			msg uint32
			n   int
		}{{wmMouseWheel, dy}, {wmMouseHWheel, dx}} {
			if axis.n == 0 {
				continue
			}
			delta := uintptr(uint16(int16(axis.n * 120)))
			if err = post(h, axis.msg, keys|delta<<16, l); err != nil {
				return
			}
		}
	})
	return err
}

// PinchZoom is Ctrl and the wheel, as browsers and editors zoom.
func (in *winInput) PinchZoom(pt FloatPoint, delta int) error {
	return in.wheel(pt, 0, delta, in.keys()|mkControl)
}

// focus is the control that has keyboard focus inside the bound window (or an
// active popup/menu owned by it), read from the window's own thread.
func (in *winInput) focus() (h windows.HWND, err error) {
	physical(func() {
		tid, _, _ := procGetWindowThreadProcessId.Call(uintptr(in.hwnd), 0)
		var gi guiThreadInfo
		gi.Size = uint32(unsafe.Sizeof(gi))
		h = in.hwnd
		if r, _, _ := procGetGUIThreadInfo.Call(tid, uintptr(unsafe.Pointer(&gi))); r != 0 {
			if gi.MenuOwner != 0 && isBoundOrOwnedPopup(gi.MenuOwner, in.hwnd, in.window.PID) {
				if gi.Focus != 0 {
					h = gi.Focus
				} else {
					h = gi.MenuOwner
				}
				return
			}
			if gi.Focus != 0 {
				if !isBoundOrOwnedPopup(gi.Focus, in.hwnd, in.window.PID) {
					err = fmt.Errorf("keyboard focus is in another window of the app; keyboard input withheld")
					return
				}
				h = gi.Focus
			}
		}
	})
	return h, err
}

type guiThreadInfo struct {
	Size                                               uint32
	Flags                                              uint32
	Active, Focus, Capture, MenuOwner, MoveSize, Caret windows.HWND
	CaretRect                                          winRect
}

func (in *winInput) TypeText(text string, paste bool) error {
	h, err := in.focus()
	if err != nil || text == "" {
		return err
	}
	if paste {
		if err := setClipboard(text); err != nil {
			return err
		}
		err := post(h, wmPaste, 0, 0)
		keysTaken(h) // the clipboard may then hold another text
		return err
	}
	for _, u := range utf16.Encode([]rune(text)) {
		if u == '\n' {
			u = '\r'
		}
		if err := post(h, wmChar, uintptr(u), 1); err != nil {
			return err
		}
		time.Sleep(2 * time.Millisecond)
	}
	return nil
}

func setClipboard(text string) error {
	u := utf16.Encode([]rune(text + "\x00"))
	if r, _, err := procOpenClipboard.Call(0); r == 0 {
		return fmt.Errorf("OpenClipboard: %v", err)
	}
	defer procCloseClipboard.Call()
	procEmptyClipboard.Call()
	mem, _, err := procGlobalAlloc.Call(0x0002, uintptr(len(u)*2)) // GMEM_MOVEABLE
	if mem == 0 {
		return fmt.Errorf("GlobalAlloc: %v", err)
	}
	p, _, _ := procGlobalLock.Call(mem)
	procRtlMoveMemory.Call(p, uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)*2))
	procGlobalUnlock.Call(mem)
	if r, _, err := procSetClipboardData.Call(13, mem); r == 0 { // CF_UNICODETEXT
		return fmt.Errorf("SetClipboardData: %v", err)
	}
	return nil
}

var winVK = map[KeyCode]uint16{
	"enter": 0x0D, "tab": 0x09, "space": 0x20, "backspace": 0x08, "delete": 0x2E, "esc": 0x1B,
	"home": 0x24, "end": 0x23, "pageup": 0x21, "pagedown": 0x22,
	"left": 0x25, "up": 0x26, "right": 0x27, "down": 0x28,
	"f1": 0x70, "f2": 0x71, "f3": 0x72, "f4": 0x73, "f5": 0x74, "f6": 0x75,
	"f7": 0x76, "f8": 0x77, "f9": 0x78, "f10": 0x79, "f11": 0x7A, "f12": 0x7B,
	"-": 0xBD, "=": 0xBB, "[": 0xDB, "]": 0xDD, "\\": 0xDC, ";": 0xBA, "'": 0xDE,
	",": 0xBC, ".": 0xBE, "/": 0xBF, "`": 0xC0,
}

var winModVK = map[Modifier]uint16{ModShift: 0x10, ModCtrl: 0x11, ModAlt: 0x12, ModMeta: 0x5B}

func vkOf(key KeyCode) (uint16, bool) {
	if vk, ok := winVK[key]; ok {
		return vk, true
	}
	if len(key) == 1 {
		c := key[0]
		switch {
		case c >= 'a' && c <= 'z':
			return uint16(c - 'a' + 'A'), true
		case c >= '0' && c <= '9':
			return uint16(c), true
		}
	}
	return 0, false
}

// PressKey posts key-down and key-up messages to the focused control, with
// the modifiers' own messages around them. An app reads a modifier from its
// thread's key state, not from the messages: with one, that state is held down
// until the app has taken the keys (holdModifiers).
func (in *winInput) PressKey(mods []Modifier, key KeyCode) error {
	vk, ok := vkOf(key)
	if !ok {
		return fmt.Errorf("key %q unavailable on Windows", key)
	}
	h, err := in.focus()
	if err != nil {
		return err
	}
	if len(mods) > 0 {
		release, err := holdModifiers(h, mods)
		if err != nil {
			return err
		}
		defer release()
	}
	alt := false
	for _, m := range mods {
		alt = alt || m == ModAlt
	}
	send := func(vk uint16, down bool) error {
		scan, _, _ := procMapVirtualKeyW.Call(uintptr(vk), 0)
		l := uintptr(1) | scan<<16
		msg := uint32(wmKeyDown)
		if !down {
			l |= 1<<30 | 1<<31
			msg = wmKeyUp
		}
		if alt {
			l |= 1 << 29
			msg += wmSysKeyDown - wmKeyDown
		}
		return post(h, msg, uintptr(vk), l)
	}
	for _, m := range mods {
		if err := send(winModVK[m], true); err != nil {
			return err
		}
	}
	err = send(vk, true)
	if err == nil {
		err = send(vk, false)
	}
	for i := len(mods) - 1; i >= 0; i-- {
		if e := send(winModVK[mods[i]], false); err == nil {
			err = e
		}
	}
	return err
}

// keysTaken waits for h's thread to take the messages posted to it. An empty
// message sent is answered when the thread next asks for one, so a busy app is
// waited for (up to half a second each); a posted message goes with each answer.
func keysTaken(h windows.HWND) {
	const wmNull, abortIfHung = 0, 2
	for range 5 {
		var out uintptr
		procSendMessageTimeout.Call(uintptr(h), wmNull, 0, 0, abortIfHung, 500, uintptr(unsafe.Pointer(&out)))
		time.Sleep(10 * time.Millisecond)
	}
}

// holdModifiers shows mods as down in the key state of h's thread, whose input queue this one
// joins until release. The keyboard itself and other apps are not touched.
func holdModifiers(h windows.HWND, mods []Modifier) (release func(), err error) {
	runtime.LockOSThread()
	var msg [64]byte
	procPeekMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0, 0) // gives this thread a queue
	self := uintptr(windows.GetCurrentThreadId())
	tid, _, _ := procGetWindowThreadProcessId.Call(uintptr(h), 0)
	if r, _, err := procAttachThreadInput.Call(self, tid, 1); r == 0 {
		runtime.UnlockOSThread()
		return nil, fmt.Errorf("key combination not sent: AttachThreadInput: %v", err)
	}
	var was, held [256]byte
	procGetKeyboardState.Call(uintptr(unsafe.Pointer(&was)))
	held = was
	for _, m := range mods {
		held[winModVK[m]] |= 0x80
		if m != ModMeta {
			held[winLeftVK[m]] |= 0x80
		}
	}
	procSetKeyboardState.Call(uintptr(unsafe.Pointer(&held)))
	return func() {
		keysTaken(h)
		procSetKeyboardState.Call(uintptr(unsafe.Pointer(&was)))
		procAttachThreadInput.Call(self, tid, 0)
		runtime.UnlockOSThread()
	}, nil
}

// winLeftVK are the left keys, down with their modifier.
var winLeftVK = map[Modifier]uint16{ModShift: 0xA0, ModCtrl: 0xA2, ModAlt: 0xA4}

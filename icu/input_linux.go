//go:build linux

package icu

import (
	"errors"
	"fmt"
	"github.com/jezek/xgb"
	x "github.com/jezek/xgb/xproto"
	"math"
	"time"
)

type xInput struct {
	*xDesktop
	window     x.Window
	meta       Window
	cursor     *Cursor
	held       uint16
	mods       uint16
	pressed    x.Window
	pressedMPX bool
	lastMethod string
	done       func() // act's
}

func (b *xDesktop) Input(w Window, cursor *Cursor) (Input, error) {
	live, err := b.window(x.Window(w.ID))
	if err != nil || live.Offscreen || !sameFrame(live, w) {
		return nil, fmt.Errorf("X11 window %d changed or is unmapped; refresh the screenshot", w.ID)
	}
	live.App, live.Title = w.App, w.Title
	if !b.shape {
		cursor = nil
	}
	return &xInput{xDesktop: b, window: x.Window(w.ID), meta: live, cursor: cursor, done: b.act()}, nil
}

func (in *xInput) LastInputMethod() string { return in.lastMethod }

// isPointExposed checks whether pt on the bound window is not covered by any
// higher window in EWMH stacking order. MPX sends real pointer events that hit
// the topmost visible window, so it is only used when the point is exposed.
func (in *xInput) popupWindowAt(rx, ry int16) x.Window {
	popups := in.clientPopups(in.meta)
	for i := len(popups) - 1; i >= 0; i-- {
		p := popups[i]
		if int(rx) >= p.x && int(rx) < p.x+p.w && int(ry) >= p.y && int(ry) < p.y+p.h {
			return p.id
		}
	}
	return 0
}

func (in *xInput) isPointExposed(pt FloatPoint) bool {
	rx, ry := int16(math.Floor(pt.X)), int16(math.Floor(pt.Y))
	if in.popupWindowAt(rx, ry) != 0 {
		return true
	}
	wins, err := in.Windows()
	if err != nil {
		return false
	}
	for _, other := range wins {
		if other.ID == uint32(in.window) {
			return true
		}
		if pt.X >= other.OriginX && pt.X < other.OriginX+other.LogicalW &&
			pt.Y >= other.OriginY && pt.Y < other.OriginY+other.LogicalH {
			return false
		}
	}
	return false
}

// Press performs AT-SPI2 Action.DoAction on the control under pt.
func (in *xInput) Press(pt FloatPoint) (bool, error) {
	_, ok, err := in.PressNamed(pt)
	return ok, err
}

// PressNamed tries AT-SPI2 over D-Bus first (works on GTK/Qt/Chromium even when
// the target window is covered), returning false to let pointer input run.
func (in *xInput) PressNamed(pt FloatPoint) (string, bool, error) {
	a, err := openATSPI()
	if err != nil {
		return "", false, nil
	}
	defer a.Close()
	ok, err := a.PressAt(in.meta, pt)
	if err != nil || !ok {
		return "", false, nil
	}
	in.Point(pt, true)
	in.Point(pt, false)
	in.lastMethod = "atspi_action"
	return "atspi_action", true, nil
}

// TypeAt writes text via AT-SPI2 EditableText when an editable control is under
// pt, bypassing XSendEvent keyboard filtering in GTK/Qt/Chromium.
func (in *xInput) TypeAt(pt FloatPoint, text string, paste bool) (string, bool, error) {
	if paste || text == "" {
		return "", false, nil
	}
	a, err := openATSPI()
	if err != nil {
		return "", false, nil
	}
	defer a.Close()
	ok, err := a.TypeAt(in.meta, pt, text)
	if err != nil || !ok {
		return "", false, nil
	}
	in.lastMethod = "atspi_text"
	return "atspi_text", true, nil
}

func (in *xInput) Point(pt FloatPoint, pressed bool) {
	if in.cursor != nil {
		in.showPointer(*in.cursor, int16(math.Floor(pt.X)), int16(math.Floor(pt.Y)), pressed, in.window)
	}
}

func (in *xInput) Done() { in.done() }

func (in *xInput) Hold(mods []Modifier) {
	in.mods = 0
	for _, m := range mods {
		in.mods |= xModMask(m)
	}
}

func xModMask(m Modifier) uint16 {
	switch m {
	case ModShift:
		return x.ModMaskShift
	case ModCtrl:
		return x.ModMaskControl
	case ModAlt:
		return x.ModMask1
	case ModMeta:
		return x.ModMask4
	}
	return 0
}

func xButton(btn Button) byte {
	switch btn {
	case ButtonMiddle:
		return 2
	case ButtonRight:
		return 3
	default:
		return 1
	}
}

// The root and event coordinates must refer to the same point. Walk only
// native X windows beneath the bound client, even when another app covers it.
func (in *xInput) at(rx, ry int16) (x.Window, int16, int16, error) {
	win := in.window
	if in.pressed != 0 {
		win = in.pressed
	} else if pw := in.popupWindowAt(rx, ry); pw != 0 {
		win = pw
	}
	for {
		pos, err := x.TranslateCoordinates(in.c, in.root, win, rx, ry).Reply()
		if err != nil {
			return 0, 0, 0, err
		}
		if in.pressed != 0 || pos.Child == 0 {
			return win, pos.DstX, pos.DstY, nil
		}
		win = pos.Child
	}
}

func (in *xInput) pointer(pt FloatPoint, kind, button byte) error {
	rx, ry := int16(math.Floor(pt.X)), int16(math.Floor(pt.Y))
	inBounds := in.popupWindowAt(rx, ry) != 0 || (pt.X >= in.meta.OriginX && pt.Y >= in.meta.OriginY &&
		pt.X < in.meta.OriginX+in.meta.LogicalW && pt.Y < in.meta.OriginY+in.meta.LogicalH)
	// Prefer rootless MPX+XTEST when the target point is inside the bound window
	// and unoccluded (or we already pressed via MPX): sends real non-send_event
	// XI2 events accepted by GTK3/4, Qt5/6, and Chromium without touching the
	// user's primary cursor.
	useMPX := in.pressedMPX || (in.pressed == 0 && inBounds && in.mods == 0 && in.isPointExposed(pt))
	if useMPX {
		if mpx := in.ensureMPX(); mpx != nil {
			var err error
			switch kind {
			case x.MotionNotify:
				err = mpx.move(rx, ry)
			case x.ButtonPress:
				err = mpx.button(rx, ry, button, true)
			case x.ButtonRelease:
				err = mpx.button(rx, ry, button, false)
			}
			if err == nil {
				if kind == x.ButtonPress {
					in.pressedMPX = true
					if button <= 5 {
						in.held = uint16(x.ButtonMask1) << (button - 1)
					}
				} else if kind == x.ButtonRelease {
					in.held = 0
					in.pressedMPX = false
				}
				if in.cursor != nil && (kind == x.MotionNotify || button <= 3) {
					in.showPointer(*in.cursor, rx, ry, in.held != 0, in.window)
				}
				in.lastMethod = "mpx_xtest"
				return nil
			}
		}
	}

	w, lx, ly, err := in.at(rx, ry)
	if err != nil {
		return err
	}
	if in.pressed == 0 {
		g, err := x.GetGeometry(in.c, x.Drawable(w)).Reply()
		if err != nil || lx < 0 || ly < 0 || int(lx) >= int(g.Width) || int(ly) >= int(g.Height) {
			return errors.New("point outside X11 target window")
		}
	}
	// Core motion and button events share the same wire layout.
	ev := x.ButtonPressEvent{Root: in.root, Event: w, Detail: x.Button(button), RootX: rx, RootY: ry, EventX: lx, EventY: ly, SameScreen: true, State: in.held | in.mods}
	data := ev.Bytes()
	data[0] = kind
	// Deliver only to the client owning this X window. Propagation can
	// reach a reparenting window manager and unexpectedly raise the app.
	if err := x.SendEventChecked(in.c, false, w, 0, string(data)).Check(); err != nil {
		return err
	}
	if kind == x.ButtonPress {
		in.pressed = w
		if button <= 5 {
			in.held = uint16(x.ButtonMask1) << (button - 1)
		}
	} else if kind == x.ButtonRelease {
		in.held = 0
		in.pressed = 0
	}
	if in.cursor != nil && (kind == x.MotionNotify || button <= 3) {
		in.showPointer(*in.cursor, rx, ry, in.held != 0, in.window)
	}
	in.lastMethod = "x11_sendevent"
	return nil
}

func (in *xInput) Move(pt FloatPoint) error               { return in.pointer(pt, x.MotionNotify, 0) }
func (in *xInput) DragMove(pt FloatPoint, _ Button) error { return in.Move(pt) }

func (in *xInput) MouseButton(pt FloatPoint, btn Button, down bool, _ int) error {
	kind := byte(x.ButtonPress)
	if !down {
		kind = x.ButtonRelease
	}
	return in.pointer(pt, kind, xButton(btn))
}

func (in *xInput) Scroll(pt FloatPoint, dx, dy int) error {
	if dx < -200 || dx > 200 || dy < -200 || dy > 200 {
		return errors.New("scroll at most 200 ticks per axis")
	}
	for _, axis := range []struct {
		n      int
		button byte
	}{{dy, 4}, {dx, 6}} {
		if axis.n < 0 {
			axis.n = -axis.n
			axis.button++
		}
		for range axis.n {
			if err := in.pointer(pt, x.ButtonPress, axis.button); err != nil {
				return err
			}
			if err := in.pointer(pt, x.ButtonRelease, axis.button); err != nil {
				return err
			}
		}
	}
	return nil
}

func (in *xInput) PinchZoom(_ FloatPoint, delta int) error {
	key := KeyCode("=")
	if delta < 0 {
		delta = -delta
		key = "-"
	}
	for range delta {
		if err := in.PressKey([]Modifier{ModCtrl}, key); err != nil {
			return err
		}
	}
	return nil
}

type xKey struct {
	code  x.Keycode
	shift bool
}
type xKeymap map[x.Keysym]xKey

// Do not rewrite the X server keymap to synthesize missing characters.
func (in *xInput) keymap() (xKeymap, error) {
	first := in.setup.MinKeycode
	r, err := x.GetKeyboardMapping(in.c, first, byte(in.setup.MaxKeycode-first+1)).Reply()
	if err != nil {
		return nil, err
	}
	keys := xKeymap{}
	width := int(r.KeysymsPerKeycode)
	if width == 0 {
		return nil, errors.New("empty X11 keyboard mapping")
	}
	for i, s := range r.Keysyms {
		if s == 0 || i%width > 1 {
			continue
		}
		if _, exists := keys[s]; !exists || i%width == 0 {
			keys[s] = xKey{code: first + x.Keycode(i/width), shift: i%width == 1}
		}
	}
	return keys, nil
}

var xKeysyms = map[KeyCode]x.Keysym{
	"enter": 0xff0d, "tab": 0xff09, "space": 32, "backspace": 0xff08, "delete": 0xffff, "esc": 0xff1b,
	"home": 0xff50, "left": 0xff51, "up": 0xff52, "right": 0xff53, "down": 0xff54, "pageup": 0xff55, "pagedown": 0xff56, "end": 0xff57,
	"f1": 0xffbe, "f2": 0xffbf, "f3": 0xffc0, "f4": 0xffc1, "f5": 0xffc2, "f6": 0xffc3,
	"f7": 0xffc4, "f8": 0xffc5, "f9": 0xffc6, "f10": 0xffc7, "f11": 0xffc8, "f12": 0xffc9,
}

func (in *xInput) keyDestination() (x.Window, error) {
	f, err := x.GetInputFocus(in.c).Reply()
	if err != nil {
		return 0, err
	}
	// Respect a focused child, but never redirect a key to another client.
	for id := f.Focus; id != 0 && id != in.root && id != x.InputFocusPointerRoot; {
		if id == in.window {
			return f.Focus, nil
		}
		parent, err := x.QueryTree(in.c, id).Reply()
		if err != nil {
			return 0, err
		}
		id = parent.Parent
	}
	return in.window, nil
}

func (in *xInput) sendKey(dst x.Window, code x.Keycode, state uint16, down bool) error {
	kind := byte(x.KeyPress)
	if !down {
		kind = x.KeyRelease
	}
	data := x.KeyPressEvent{Root: in.root, Event: dst, Detail: code, State: state, SameScreen: true}.Bytes()
	data[0] = kind
	in.lastMethod = "x11_sendevent"
	return x.SendEventChecked(in.c, false, dst, 0, string(data)).Check()
}

func (in *xInput) chord(keys xKeymap, k xKey, mods []Modifier) (err error) {
	if k.code == 0 {
		return errors.New("key unavailable in X11 keymap")
	}
	dst, err := in.keyDestination()
	if err != nil {
		return err
	}
	if k.shift {
		mods = append(mods, ModShift)
	}
	var state uint16
	for _, mod := range mods {
		var sym x.Keysym
		var bit uint16
		switch mod {
		case ModShift:
			sym, bit = 0xffe1, x.ModMaskShift
		case ModCtrl:
			sym, bit = 0xffe3, x.ModMaskControl
		case ModAlt:
			sym, bit = 0xffe9, x.ModMask1
		case ModMeta:
			sym, bit = 0xffeb, x.ModMask4
		}
		if state&bit != 0 {
			continue
		}
		code := keys[sym].code
		if code == 0 {
			return fmt.Errorf("modifier %s unavailable", mod)
		}
		if err = in.sendKey(dst, code, state, true); err != nil {
			return err
		}
		state |= bit
		defer func() {
			up := in.sendKey(dst, code, state, false)
			state &^= bit
			if err == nil {
				err = up
			}
		}()
	}
	if err = in.sendKey(dst, k.code, state, true); err != nil {
		return err
	}
	return in.sendKey(dst, k.code, state, false)
}

func (in *xInput) PressKey(mods []Modifier, key KeyCode) error {
	m, err := in.keymap()
	if err != nil {
		return err
	}
	s := xKeysyms[key]
	if len(key) == 1 {
		s = x.Keysym(key[0])
	}
	return in.chord(m, m[s], mods)
}

func (in *xInput) TypeText(text string, paste bool) error {
	if paste {
		return in.paste(text)
	}
	m, err := in.keymap()
	if err != nil {
		return err
	}
	var chars []xKey
	for _, r := range text {
		s := x.Keysym(r)
		switch r {
		case '\r', '\n':
			s = 0xff0d
		case '\t':
			s = 0xff09
		default:
			if r > 255 {
				s |= 0x01000000
			}
		}
		k := m[s]
		if k.code == 0 {
			return fmt.Errorf("character %U %w; use type --paste to replace the X11 clipboard", r, ErrNotOnKeyboard)
		}
		chars = append(chars, k)
	}
	for _, k := range chars {
		if err := in.chord(m, k, nil); err != nil {
			return err
		}
		time.Sleep(5 * time.Millisecond)
	}
	return nil
}

// paste offers UTF-8 only when explicitly requested. X11 transfers the
// selection lazily: do not close its owner before the application asks for it.
func (in *xInput) paste(text string) error {
	if len(text) == 0 {
		return nil
	}
	if len(text) > int(in.setup.MaximumRequestLength)*4-24 {
		return errors.New("paste exceeds the X11 request size")
	}
	if _, err := in.keyDestination(); err != nil {
		return err
	}
	var selection, targets, utf8, plain x.Atom
	for name, dest := range map[string]*x.Atom{"CLIPBOARD": &selection, "TARGETS": &targets, "UTF8_STRING": &utf8, "text/plain;charset=utf-8": &plain} {
		atom, err := x.InternAtom(in.c, false, uint16(len(name)), name).Reply()
		if err != nil {
			return err
		}
		*dest = atom.Atom
	}
	owner, err := x.NewWindowId(in.c)
	if err != nil {
		return err
	}
	if err = x.CreateWindowChecked(in.c, 0, owner, in.root, 0, 0, 1, 1, 0, x.WindowClassInputOnly, 0, 0, nil).Check(); err != nil {
		return err
	}
	defer x.DestroyWindow(in.c, owner)
	if err = x.SetSelectionOwnerChecked(in.c, owner, selection, x.TimeCurrentTime).Check(); err != nil {
		return err
	}
	if err = in.PressKey([]Modifier{ModCtrl}, "v"); err != nil {
		return err
	}
	// An application may ask more than once (a clipboard manager first, the formats, then the
	// text): the owner stays a little after each answer.
	served := false
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		ev, wireErr := in.c.PollForEvent()
		if wireErr != nil {
			return wireErr
		}
		if ev == nil {
			time.Sleep(5 * time.Millisecond)
			continue
		}
		rq, ok := ev.(x.SelectionRequestEvent)
		if !ok || rq.Owner != owner || rq.Selection != selection {
			continue
		}
		property := rq.Property
		if property == 0 {
			property = rq.Target
		}
		switch rq.Target {
		case targets:
			formats := make([]byte, 12)
			xgb.Put32(formats, uint32(targets))
			xgb.Put32(formats[4:], uint32(utf8))
			xgb.Put32(formats[8:], uint32(plain))
			err = x.ChangePropertyChecked(in.c, x.PropModeReplace, rq.Requestor, property, x.AtomAtom, 32, 3, formats).Check()
		case utf8, plain:
			err = x.ChangePropertyChecked(in.c, x.PropModeReplace, rq.Requestor, property, rq.Target, 8, uint32(len(text)), []byte(text)).Check()
		default:
			property = x.AtomNone
		}
		if err != nil {
			return err
		}
		notify := x.SelectionNotifyEvent{Requestor: rq.Requestor, Time: rq.Time, Selection: selection, Target: rq.Target, Property: property}
		if err = x.SendEventChecked(in.c, false, rq.Requestor, 0, string(notify.Bytes())).Check(); err != nil {
			return err
		}
		if rq.Target == utf8 || rq.Target == plain {
			served = true
			deadline = time.Now().Add(400 * time.Millisecond)
		}
	}
	if served {
		return nil
	}
	return errors.New("X11 clipboard was not requested; check the focused field")
}

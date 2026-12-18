//go:build darwin

package icu

import (
	"runtime"
	"time"

	"github.com/ebitengine/purego/objc"
)

// AppKit's own application-activated (subtype 1) and -deactivated (2)
// event, posted to one window's process alone through public API, as
// Bridge's background computer use does (bridge.surf, EYHN/kwwk, MIT): the
// window becomes key inside its app without a raise, so it takes pointer
// events as a key window would, while the person's front app stays front.
func (b *darwinInput) postActivation(active bool) bool {
	if _, err := loadVDispAPI(); err != nil { // loads AppKit
		return false
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	sel := objc.RegisterName
	pool := objc.ID(objc.GetClass("NSAutoreleasePool")).Send(sel("new"))
	defer pool.Send(sel("drain"))
	subtype := int16(2)
	if active {
		subtype = 1
	}
	ev := objc.ID(objc.GetClass("NSEvent")).Send(sel("otherEventWithType:location:modifierFlags:timestamp:windowNumber:context:subtype:data1:data2:"),
		uint64(13), cgPoint{}, uint64(0), float64(0), int64(b.window.ID), objc.ID(0), subtype, int64(0), int64(0))
	if ev == 0 {
		return false
	}
	cg := objc.Send[uintptr](ev, sel("CGEvent"))
	if cg == 0 {
		return false
	}
	b.cg.eventSetIntField(cg, 51, int64(b.window.ID))
	b.cg.eventSetIntField(cg, 58, b.group)
	b.post(cg)
	return true
}

// keyWithoutRaise readies a background window for a press. It reports
// whether it did; Done posts the deactivation once the gesture is over.
func (b *darwinInput) keyWithoutRaise() bool {
	if frontPID() == b.window.PID || !b.postActivation(true) {
		return false
	}
	// AppKit updates its key-window routing before the first event arrives.
	time.Sleep(50 * time.Millisecond)
	return true
}

// frontPID is the active application, read without activating anything.
func frontPID() int32 {
	if _, err := loadVDispAPI(); err != nil {
		return 0
	}
	ws := objc.ID(objc.GetClass("NSWorkspace")).Send(objc.RegisterName("sharedWorkspace"))
	app := ws.Send(objc.RegisterName("frontmostApplication"))
	return objc.Send[int32](app, objc.RegisterName("processIdentifier"))
}

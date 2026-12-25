//go:build darwin

package icu

import (
	"fmt"
	"math"
	"os"
	"runtime"
	"testing"

	"github.com/ebitengine/purego/objc"
)

var darwinMainQueue = make(chan func())

func init() {
	runtime.LockOSThread()
}

func TestMain(m *testing.M) {
	done := make(chan int, 1)
	go func() {
		done <- m.Run()
	}()
	for {
		select {
		case fn := <-darwinMainQueue:
			fn()
		case code := <-done:
			os.Exit(code)
		}
	}
}

func runOnDarwinMain(fn func()) {
	done := make(chan struct{})
	darwinMainQueue <- func() {
		defer close(done)
		fn()
	}
	<-done
}

func TestBuildPiPWindowOffscreen(t *testing.T) {
	var skipMsg, failMsg string
	runOnDarwinMain(func() {
		if _, err := loadVDispAPI(); err != nil {
			skipMsg = "AppKit unavailable: " + err.Error()
			return
		}
		app := ensureAccessoryApp()
		if app == 0 {
			skipMsg = "NSApplication unavailable"
			return
		}
		sel := objc.RegisterName
		aspect := pipAspect(1710, 1112)
		minW, maxW := pipWidthBounds(1710, 1112, aspect)
		ui, ok := buildPiPWindow(cgRect{X: 1270, Y: 48, W: 420, H: 273}, 1710, 1112, minW, maxW, aspect)
		if !ok || ui.panel == 0 || ui.vLayer == 0 || ui.trPill == 0 || ui.badgeLbl == 0 {
			failMsg = "buildPiPWindow failed"
			return
		}
		defer func() {
			ui.panel.Send(sel("close"))
			ui.panel.Send(sel("release"))
		}()

		if objc.Send[bool](ui.panel, sel("isVisible")) {
			failMsg = "offscreen test window should not be visible"
			return
		}
		if objc.Send[bool](ui.panel, sel("canBecomeKeyWindow")) {
			failMsg = "PiP panel must not become key window (prevents WindowServer keyThief focus theft)"
			return
		}
		if objc.Send[bool](ui.panel, sel("canBecomeMainWindow")) {
			failMsg = "PiP panel must not become main window"
			return
		}
		if !objc.Send[bool](ui.panel, sel("becomesKeyOnlyIfNeeded")) {
			failMsg = "PiP panel should set becomesKeyOnlyIfNeeded=true"
			return
		}

	})
	if skipMsg != "" {
		t.Skip(skipMsg)
	}
	if failMsg != "" {
		t.Fatal(failMsg)
	}
}

func TestBackgroundContextMenuSkipsModalAXShowMenu(t *testing.T) {
	var skipMsg, failMsg string
	runOnDarwinMain(func() {
		if _, err := loadVDispAPI(); err != nil {
			skipMsg = "AppKit unavailable: " + err.Error()
			return
		}
		before := frontPID()
		// Bound PID (-999) differs from frontPID(), modeling a background app such as Zen.
		in := &darwinInput{
			darwinBackend: &darwinBackend{},
			window:        Window{ID: 1, PID: -999, LogicalW: 1200, LogicalH: 800},
			origFront:     before,
		}
		method, ok, err := in.ContextMenu(FloatPoint{X: 300, Y: 300})
		if err != nil || ok || method != "" {
			failMsg = "background ContextMenu must skip modal AXShowMenu to prevent focus theft"
			return
		}
		if after := frontPID(); before > 0 && after != before {
			failMsg = "frontPID changed during background ContextMenu check"
			return
		}
	})
	if skipMsg != "" {
		t.Skip(skipMsg)
	}
	if failMsg != "" {
		t.Fatal(failMsg)
	}
}

func TestBuildPointerPanelsOffscreen(t *testing.T) {
	var skipMsg, failMsg string
	runOnDarwinMain(func() {
		if _, err := loadVDispAPI(); err != nil {
			skipMsg = "AppKit unavailable: " + err.Error()
			return
		}
		app := ensureAccessoryApp()
		if app == 0 {
			skipMsg = "NSApplication unavailable"
			return
		}
		before := frontPID()
		sel := objc.RegisterName
		arrow := newNSImage(pointerPNG(Cursor{Name: "Hideki"}, 1))
		if arrow == 0 {
			failMsg = "no image of the pointer"
			return
		}
		arrow.Send(sel("release"))

		size := cgSize{W: 90, H: 46}
		panel, arrowView := buildPointerPanel(size)
		if panel == 0 || arrowView == 0 {
			failMsg = "buildPointerPanel failed"
			return
		}
		cg, err := loadCG()
		if err != nil {
			failMsg = err.Error()
			return
		}
		peek := buildPeek(cg)
		if peek == nil || peek.layer == 0 {
			failMsg = "buildPeek failed"
			return
		}
		patch := buildPatch(cg)
		if patch == nil || objc.Send[objc.ID](patch.layer, sel("mask")) == 0 {
			failMsg = "buildPatch failed"
			return
		}
		for _, p := range []objc.ID{panel, peek.panel, patch.panel} {
			defer func() {
				p.Send(sel("close"))
				p.Send(sel("release"))
			}()
			if objc.Send[bool](p, sel("canBecomeKeyWindow")) || objc.Send[bool](p, sel("canBecomeMainWindow")) {
				failMsg = "a panel must never become key or main window"
				return
			}
			if !objc.Send[bool](p, sel("ignoresMouseEvents")) {
				failMsg = "a panel must start out letting the mouse through"
				return
			}
			if objc.Send[uint64](p, sel("sharingType")) != 0 {
				failMsg = "a panel must stay out of icu's screenshots (NSWindowSharingNone)"
				return
			}
		}
		if lvl := objc.Send[int64](peek.panel, sel("level")); lvl >= 20 || lvl <= 8 {
			failMsg = fmt.Sprintf("the held-pointer picture at level %d, want above the apps and below the Dock and the menu bar", lvl)
			return
		}
		afr := objc.Send[cgRect](arrowView, sel("frame"))
		tipX, tipY := afr.X+pointerHotX, afr.Y+afr.H-pointerHotY
		if math.Abs(tipX-pointerPadPt-pointerHotX) > 0.05 || math.Abs(tipY-pointerPadPt-size.H+pointerHotY) > 0.05 {
			failMsg = fmt.Sprintf("pointer tip at (%.2f, %.2f) of its panel", tipX, tipY)
			return
		}
		if after := frontPID(); before > 0 && after != before {
			failMsg = "frontPID changed while constructing the pointer's panels"
			return
		}
	})
	if skipMsg != "" {
		t.Skip(skipMsg)
	}
	if failMsg != "" {
		t.Fatal(failMsg)
	}
}

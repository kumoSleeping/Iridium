//go:build darwin

package icu

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/ebitengine/purego/objc"
)

// runPiPLoop opens a lightweight, non-activating floating NSPanel in the bottom-right corner
// of the main display showing the virtual display / latest marked frame (like a meeting PiP).
// Closing the PiP window exits the loop cleanly so the daemon evacuates windows and stops.
func runPiPLoop(ctx context.Context, sessionDir string, dispID uint32, mainBounds cgRect) {
	clsApp := objc.GetClass("NSApplication")
	clsPanel := objc.GetClass("NSPanel")
	clsImgView := objc.GetClass("NSImageView")
	clsImg := objc.GetClass("NSImage")
	clsStr := objc.GetClass("NSString")
	clsDate := objc.GetClass("NSDate")
	clsPool := objc.GetClass("NSAutoreleasePool")
	if clsApp == 0 || clsPanel == 0 || clsImgView == 0 || clsImg == 0 || clsStr == 0 || clsDate == 0 {
		<-ctx.Done()
		return
	}

	selAlloc := objc.RegisterName("alloc")
	selInit := objc.RegisterName("init")
	selRelease := objc.RegisterName("release")
	selDrain := objc.RegisterName("drain")
	selStrUTF8 := objc.RegisterName("stringWithUTF8String:")
	selDateAfter := objc.RegisterName("dateWithTimeIntervalSinceNow:")
	selNextEvent := objc.RegisterName("nextEventMatchingMask:untilDate:inMode:dequeue:")
	selSendEvent := objc.RegisterName("sendEvent:")
	selUpdateWins := objc.RegisterName("updateWindows")
	selIsVisible := objc.RegisterName("isVisible")
	selSetImage := objc.RegisterName("setImage:")
	selInitFile := objc.RegisterName("initWithContentsOfFile:")

	pool0 := objc.Send[objc.ID](objc.Send[objc.ID](objc.ID(clsPool), selAlloc), selInit)

	app := objc.Send[objc.ID](objc.ID(clsApp), objc.RegisterName("sharedApplication"))
	if app == 0 {
		if pool0 != 0 {
			pool0.Send(selDrain)
		}
		<-ctx.Done()
		return
	}
	// NSApplicationActivationPolicyAccessory (1): no Dock icon, never steals foreground focus.
	objc.Send[bool](app, objc.RegisterName("setActivationPolicy:"), int64(1))
	app.Send(objc.RegisterName("finishLaunching"))

	const pipW, pipH = 320.0, 200.0
	x := mainBounds.W - pipW - 24
	if x < 24 {
		x = 24
	}
	y := 48.0

	// Titled (1) | Closable (2) | UtilityWindow (16) | NonactivatingPanel (128) = 147.
	const styleMask uint64 = 1 | 2 | 16 | 128
	const backingBuffered uint64 = 2
	panel := objc.Send[objc.ID](
		objc.Send[objc.ID](objc.ID(clsPanel), selAlloc),
		objc.RegisterName("initWithContentRect:styleMask:backing:defer:"),
		cgRect{X: x, Y: y, W: pipW, H: pipH},
		styleMask,
		backingBuffered,
		false,
	)
	if panel == 0 {
		if pool0 != 0 {
			pool0.Send(selDrain)
		}
		<-ctx.Done()
		return
	}
	defer func() {
		panel.Send(objc.RegisterName("close"))
		panel.Send(selRelease)
	}()

	title := objc.Send[objc.ID](objc.ID(clsStr), selStrUTF8, "ir-cu PiP")
	objc.Send[uintptr](panel, objc.RegisterName("setTitle:"), title)
	objc.Send[uintptr](panel, objc.RegisterName("setLevel:"), int64(3)) // NSFloatingWindowLevel
	objc.Send[uintptr](panel, objc.RegisterName("setHidesOnDeactivate:"), false)
	objc.Send[uintptr](panel, objc.RegisterName("setReleasedWhenClosed:"), false)
	// CanJoinAllSpaces (1) | FullScreenAuxiliary (16)
	objc.Send[uintptr](panel, objc.RegisterName("setCollectionBehavior:"), uint64(1|16))

	imgView := objc.Send[objc.ID](
		objc.Send[objc.ID](objc.ID(clsImgView), selAlloc),
		objc.RegisterName("initWithFrame:"),
		cgRect{X: 0, Y: 0, W: pipW, H: pipH},
	)
	if imgView != 0 {
		objc.Send[uintptr](imgView, objc.RegisterName("setImageScaling:"), uint64(3))      // ProportionallyUpOrDown
		objc.Send[uintptr](imgView, objc.RegisterName("setAutoresizingMask:"), uint64(18)) // Width|Height sizable
		objc.Send[uintptr](panel, objc.RegisterName("setContentView:"), imgView)
		imgView.Send(selRelease)
	}

	panel.Send(objc.RegisterName("orderFrontRegardless"))
	if pool0 != 0 {
		pool0.Send(selDrain)
	}

	modeStr := objc.Send[objc.ID](
		objc.Send[objc.ID](objc.ID(clsStr), selAlloc),
		objc.RegisterName("initWithUTF8String:"),
		"kCFRunLoopDefaultMode",
	)
	defer modeStr.Send(selRelease)
	previewPath := filepath.Join(sessionDir, "pip-live.jpg")
	defer os.Remove(previewPath)

	var capturing atomic.Bool
	var lastMod time.Time
	lastLive := time.Time{}

	loadImage := func(path string) {
		if imgView == 0 || path == "" {
			return
		}
		nsPath := objc.Send[objc.ID](objc.ID(clsStr), selStrUTF8, path)
		if nsPath == 0 {
			return
		}
		img := objc.Send[objc.ID](objc.Send[objc.ID](objc.ID(clsImg), selAlloc), selInitFile, nsPath)
		if img != 0 {
			objc.Send[uintptr](imgView, selSetImage, img)
			img.Send(selRelease)
		}
	}

	for {
		select {
		case <-ctx.Done():
			return
		default:
		}

		pool := objc.Send[objc.ID](objc.Send[objc.ID](objc.ID(clsPool), selAlloc), selInit)
		until := objc.Send[objc.ID](objc.ID(clsDate), selDateAfter, float64(0.12))
		ev := objc.Send[objc.ID](app, selNextEvent, ^uint64(0), until, modeStr, true)
		if ev != 0 {
			objc.Send[uintptr](app, selSendEvent, ev)
			app.Send(selUpdateWins)
		}

		// Exit cleanly if the user clicked the PiP window's close button.
		if !objc.Send[bool](panel, selIsVisible) {
			if pool != 0 {
				pool.Send(selDrain)
			}
			return
		}

		// Prefer the latest marked frame when fresh; otherwise pull a live virtual-display preview.
		if p, mod := newestSessionFrame(sessionDir); p != "" && mod.After(lastMod) {
			lastMod = mod
			loadImage(p)
		} else if time.Since(lastLive) >= 1200*time.Millisecond && capturing.CompareAndSwap(false, true) {
			lastLive = time.Now()
			go func() {
				defer capturing.Store(false)
				captureVDispPreview(dispID, previewPath)
			}()
		}
		if fi, err := os.Stat(previewPath); err == nil && fi.ModTime().After(lastMod) {
			lastMod = fi.ModTime()
			loadImage(previewPath)
		}

		if pool != 0 {
			pool.Send(selDrain)
		}
	}
}

func newestSessionFrame(sessionDir string) (string, time.Time) {
	var bestPath string
	var bestMod time.Time
	for _, name := range []string{"latest-marked.webp", "latest-marked.jpg", "latest-marked.png"} {
		p := filepath.Join(sessionDir, name)
		if fi, err := os.Stat(p); err == nil && fi.ModTime().After(bestMod) {
			bestPath = p
			bestMod = fi.ModTime()
		}
	}
	return bestPath, bestMod
}

func captureVDispPreview(dispID uint32, dstPath string) {
	b, err := NewNativeBackend()
	if err != nil {
		return
	}
	displays, err := b.Displays()
	if err != nil {
		return
	}
	idx := -1
	for _, d := range displays {
		if d.ID == dispID {
			idx = d.Index
			break
		}
	}
	if idx < 0 {
		return
	}
	tmp := dstPath + ".tmp.jpg"
	cmd := exec.Command("screencapture", "-x", "-t", "jpg", "-D", fmt.Sprintf("%d", idx+1), tmp)
	if err := cmd.Run(); err != nil {
		_ = os.Remove(tmp)
		return
	}
	_ = os.Rename(tmp, dstPath)
}

//go:build darwin

package icu

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/ebitengine/purego/objc"
)

// The server need not have an AppKit event loop. Share a short-lived panel
// process across gestures. Only coordinates and the pressed state cross the pipe.
var pointerPanel struct {
	sync.Mutex
	pipe io.WriteCloser
}

func showPointer(p FloatPoint, pressed bool) {
	c := &pointerPanel
	c.Lock()
	defer c.Unlock()
	if c.pipe == nil {
		exe, err := os.Executable()
		if err != nil {
			return
		}
		args := []string{"_pointer"}
		if base := strings.TrimSuffix(strings.ToLower(filepath.Base(exe)), ".exe"); base == "iridium" || base == "ir" {
			args = append([]string{"cu"}, args...)
		}
		cmd := exec.Command(exe, args...)
		in, err := cmd.StdinPipe()
		if err != nil {
			return
		}
		if cmd.Start() != nil {
			in.Close()
			return
		}
		c.pipe = in
		go func() {
			_ = cmd.Wait()
			c.Lock()
			defer c.Unlock()
			if c.pipe == in {
				c.pipe = nil
			}
		}()
	}
	state := 0
	if pressed {
		state = 1
	}
	if _, err := fmt.Fprintf(c.pipe, "%.2f %.2f %d\n", p.X, p.Y, state); err != nil {
		_ = c.pipe.Close()
		c.pipe = nil
	}
}

// How long the pointer stays after its last move: through the pause while a
// model looks at the result, or briefly once its owner has exited.
const (
	pointerStay     = 15 * time.Second
	pointerLeftStay = 1200 * time.Millisecond
	pointerFade     = 250 * time.Millisecond
	pointerPressMin = 140 * time.Millisecond
	pointerPressed  = 0.82
)

// RunPointer draws feedback on the initial thread, above every window, so the
// person sees each move and press even in a covered window. It never posts input.
func RunPointer() {
	if _, err := loadVDispAPI(); err != nil {
		return
	}
	cg, err := loadCG()
	if err != nil {
		return
	}
	sel := objc.RegisterName
	class := func(name string) objc.ID { return objc.ID(objc.GetClass(name)) }
	pool := class("NSAutoreleasePool").Send(sel("new"))
	defer pool.Send(sel("drain"))
	app := ensureAccessoryApp()
	if app == 0 {
		return
	}
	app.Send(sel("finishLaunching"))
	r := cgRect{W: pointerSizePt, H: pointerSizePt}
	// Borderless NSPanel with NSWindowStyleMaskNonactivatingPanel.
	panel := objc.Send[objc.ID](class("NSPanel").Send(sel("alloc")), sel("initWithContentRect:styleMask:backing:defer:"), r, uint64(128), uint64(2), false)
	if panel == 0 {
		return
	}
	defer panel.Send(sel("release"))
	panel.Send(sel("setOpaque:"), false)
	panel.Send(sel("setBackgroundColor:"), class("NSColor").Send(sel("clearColor")))
	panel.Send(sel("setIgnoresMouseEvents:"), true)
	panel.Send(sel("setHidesOnDeactivate:"), false)
	panel.Send(sel("setHasShadow:"), true)
	panel.Send(sel("setSharingType:"), uint64(0)) // NSWindowSharingNone: visible on screen, excluded from captures/ROI diffs.
	panel.Send(sel("setLevel:"), int64(1000))     // NSScreenSaverWindowLevel: above menus and full-screen apps.
	// All spaces, stationary, out of window cycling, beside full-screen apps.
	panel.Send(sel("setCollectionBehavior:"), uint64(1|16|64|256))
	raw, err := renderPointerPNG()
	if err != nil || len(raw) == 0 {
		return
	}
	data := class("NSData").Send(sel("dataWithBytes:length:"), unsafe.Pointer(&raw[0]), uint64(len(raw)))
	runtime.KeepAlive(raw)
	if data == 0 {
		return
	}
	arrow := class("NSImage").Send(sel("alloc")).Send(sel("initWithData:"), data)
	if arrow == 0 {
		return
	}
	defer arrow.Send(sel("release"))
	arrow.Send(sel("setSize:"), cgSize{W: pointerSizePt, H: pointerSizePt})
	view := class("NSImageView").Send(sel("alloc")).Send(sel("initWithFrame:"), r)
	defer view.Send(sel("release"))
	view.Send(sel("setImage:"), arrow)
	view.Send(sel("setImageScaling:"), uint64(3))
	panel.Send(sel("setContentView:"), view)
	type update struct {
		p       cgPoint
		pressed int
	}
	moves := make(chan update, 64)
	go func() {
		defer close(moves)
		in := bufio.NewReader(os.Stdin)
		for {
			var u update
			if _, err := fmt.Fscan(in, &u.p.X, &u.p.Y, &u.pressed); err != nil {
				return
			}
			moves <- u
		}
	}()
	mode := class("NSString").Send(sel("stringWithUTF8String:"), "kCFRunLoopDefaultMode")
	press := func(down bool) {
		k := 1.0
		if down {
			k = pointerPressed
		}
		view.Send(sel("setFrame:"), cgRect{X: pointerHotX * (1 - k), Y: (pointerSizePt - pointerHotY) * (1 - k), W: pointerSizePt * k, H: pointerSizePt * k})
	}
	var visible, down bool
	var downAt time.Time
	last := time.Now()
	for {
		for drained := false; !drained; {
			select {
			case u, ok := <-moves:
				if !ok {
					moves = nil
					drained = true
					break
				}
				h := cg.displayBounds(cg.mainDisplayID()).H
				panel.Send(sel("setFrameTopLeftPoint:"), cgPoint{X: u.p.X - pointerHotX, Y: h - u.p.Y + pointerHotY})
				panel.Send(sel("setAlphaValue:"), float64(1))
				if !visible {
					panel.Send(sel("orderFrontRegardless"))
				}
				if u.pressed == 1 && !down {
					down, downAt = true, time.Now()
					press(true)
				} else if u.pressed == 0 {
					down = false
				}
				visible = true
				last = time.Now()
			default:
				drained = true
			}
		}
		// A click shorter than the eye can see still shows its press.
		if !down && time.Since(downAt) > pointerPressMin {
			press(false)
		}
		stay := pointerStay
		if moves == nil {
			stay = pointerLeftStay
		}
		age := time.Since(last)
		if visible && age >= stay+pointerFade {
			panel.Send(sel("orderOut:"), objc.ID(0))
			visible = false
		} else if visible && age > stay {
			panel.Send(sel("setAlphaValue:"), 1-float64(age-stay)/float64(pointerFade))
		}
		if !visible && (moves == nil || age >= stay+pointerFade) {
			return
		}
		tick := class("NSAutoreleasePool").Send(sel("new"))
		until := class("NSDate").Send(sel("dateWithTimeIntervalSinceNow:"), float64(0.008))
		ev := app.Send(sel("nextEventMatchingMask:untilDate:inMode:dequeue:"), ^uint64(0), until, mode, true)
		if ev != 0 {
			app.Send(sel("sendEvent:"), ev)
		}
		app.Send(sel("updateWindows"))
		tick.Send(sel("drain"))
	}
}

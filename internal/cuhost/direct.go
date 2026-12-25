package cuhost

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"runtime"
	"slices"
	"strings"
	"time"

	cu "github.com/kumoSleeping/iridium/icu"
	"github.com/kumoSleeping/iridium/internal/api"
)

const directHoldMax = 15 * time.Second

type directHeld struct {
	backend   cu.Backend
	in        cu.Input
	btn       cu.Button
	at        cu.FloatPoint
	windowID  uint32
	displayID uint32
	ox, oy    float64
	lw, lh    float64
	timer     *time.Timer
	free      func() // gives up the app's turn
}

type directFocus struct {
	hasPt     bool
	x, y      float64
	windowID  uint32
	displayID uint32
}

func (h *Host) recordWinPixels(winID uint32, w, hh int) {
	if winID == 0 || w <= 0 || hh <= 0 {
		return
	}
	h.stateMu.Lock()
	if h.winPixels == nil {
		h.winPixels = map[uint32]cu.Size{}
	}
	h.winPixels[winID] = cu.Size{W: w, H: hh}
	h.stateMu.Unlock()
}

func (h *Host) lookupWinPixels(winID uint32) cu.Size {
	if winID == 0 {
		return cu.Size{}
	}
	h.stateMu.Lock()
	defer h.stateMu.Unlock()
	return h.winPixels[winID]
}

// releaseDirectLocked releases any held interactive mouse drag. Caller must hold h.inputMu.
func (h *Host) releaseDirectLocked() {
	d := h.direct
	if d == nil {
		return
	}
	h.direct = nil
	if d.timer != nil {
		d.timer.Stop()
	}
	if d.in != nil {
		d.in.Hold(nil)
		_ = d.in.MouseButton(d.at, d.btn, false, 1)
		d.in.Done()
	}
	d.free()
	if closer, ok := d.backend.(io.Closer); ok {
		_ = closer.Close()
	}
}

func parseDirectButton(raw string) cu.Button {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "right":
		return cu.ButtonRight
	case "middle", "center":
		return cu.ButtonMiddle
	default:
		return cu.ButtonLeft
	}
}

func parseDirectMods(list []string) ([]cu.Modifier, error) {
	if len(list) == 0 {
		return nil, nil
	}
	return cu.ParseModifiers(strings.Join(list, "+"))
}

func clampUnit(v float64) float64 {
	if math.IsNaN(v) || v < 0 {
		return 0
	}
	if v >= 1 {
		return 0.9995
	}
	return v
}

func pasteMod() cu.Modifier {
	if runtime.GOOS == "darwin" {
		return cu.ModMeta
	}
	return cu.ModCtrl
}

func (h *Host) wakeProducersSoon() {
	h.NotifyProducers()
	time.AfterFunc(85*time.Millisecond, h.NotifyProducers)
}

// Input executes one low-latency interactive control or clipboard action on this host.
func (h *Host) Input(ctx context.Context, req api.CUInput) (api.CUInputResult, error) {
	res, err := h.input(ctx, req)
	res.Error = h.reason(req.By, res.Error)
	return res, err
}

func (h *Host) input(ctx context.Context, req api.CUInput) (api.CUInputResult, error) {
	if !h.Enabled() {
		return api.CUInputResult{}, ErrDisabled
	}
	if h.open == nil {
		return api.CUInputResult{Error: "native cu unavailable on " + runtime.GOOS}, nil
	}

	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	if kind == "" {
		return api.CUInputResult{}, errors.New("missing cu input kind")
	}

	if kind == "copy" {
		txt, err := cu.ReadClipboard()
		if err != nil {
			return api.CUInputResult{OK: false, Error: err.Error()}, nil
		}
		return api.CUInputResult{OK: true, Text: txt}, nil
	}

	// People's actions wait for each other, in turn: only an agent's script in the same app refuses one.
	h.inputMu.Lock()
	defer h.inputMu.Unlock()

	// Fast path for continuing or finishing an active drag on the retained Input handle.
	if h.direct != nil && (kind == "move" || kind == "up") {
		d := h.direct
		pt := cu.FloatPoint{
			X: d.ox + clampUnit(req.X)*d.lw,
			Y: d.oy + clampUnit(req.Y)*d.lh,
		}
		d.at = pt
		h.lastDirect = directFocus{hasPt: true, x: clampUnit(req.X), y: clampUnit(req.Y), windowID: d.windowID, displayID: d.displayID}
		if kind == "move" {
			if d.timer != nil {
				d.timer.Reset(directHoldMax)
			}
			if err := d.in.DragMove(pt, d.btn); err != nil {
				h.releaseDirectLocked()
				return api.CUInputResult{OK: false, Error: err.Error()}, nil
			}
			h.NotifyProducers()
			return api.CUInputResult{OK: true}, nil
		}
		// kind == "up"
		_ = d.in.DragMove(pt, d.btn)
		h.direct = nil
		if d.timer != nil {
			d.timer.Stop()
		}
		d.in.Hold(nil)
		err := d.in.MouseButton(pt, d.btn, false, 1)
		d.in.Done()
		d.free()
		if closer, ok := d.backend.(io.Closer); ok {
			_ = closer.Close()
		}
		h.wakeProducersSoon()
		if err != nil {
			return api.CUInputResult{OK: false, Error: err.Error()}, nil
		}
		return api.CUInputResult{OK: true}, nil
	}

	if kind == "up" {
		return api.CUInputResult{OK: true}, nil
	}

	// Any non-continuation action releases a stale drag first.
	h.releaseDirectLocked()

	if kind == "paste" && req.Key == "clipboard_only" {
		if err := cu.WriteClipboard(req.Text); err != nil {
			return api.CUInputResult{OK: false, Error: err.Error()}, nil
		}
		return api.CUInputResult{OK: true}, nil
	}

	backend, err := h.open()
	if err != nil {
		return api.CUInputResult{OK: false, Error: err.Error()}, nil
	}
	keepBackend := false
	defer func() {
		if !keepBackend {
			if closer, ok := backend.(io.Closer); ok {
				_ = closer.Close()
			}
		}
	}()

	nx, ny := req.X, req.Y
	winID := req.WindowID
	dispID := req.DisplayID
	if (kind == "key" || kind == "type" || kind == "paste") && nx == 0 && ny == 0 {
		if h.lastDirect.hasPt && (winID == 0 || h.lastDirect.windowID == winID) && (dispID == 0 || h.lastDirect.displayID == dispID) {
			nx, ny = h.lastDirect.x, h.lastDirect.y
		} else {
			nx, ny = 0.5, 0.5
		}
	}
	nx, ny = clampUnit(nx), clampUnit(ny)

	boundWin, ox, oy, lw, lh, hasBound, err := h.resolveDirectSpace(backend, winID, dispID)
	if err != nil {
		return api.CUInputResult{OK: false, Error: err.Error()}, nil
	}
	pt := cu.FloatPoint{X: ox + nx*lw, Y: oy + ny*lh}

	target := boundWin
	if !hasBound {
		if wb, ok := backend.(cu.WindowBackend); ok {
			if wins, werr := wb.Windows(); werr == nil {
				if top := cu.TopWindowAt(wins, pt); top != nil {
					target = *top
				}
			}
		}
	}
	turnCtx, cancel := context.WithTimeout(ctx, 350*time.Millisecond)
	defer cancel()
	who := ""
	if req.By != nil {
		who = req.By.Name
	}
	free, _, err := h.turns.Take(turnCtx, backend, target, who)
	if err != nil {
		return api.CUInputResult{}, ErrBusy
	}
	defer func() {
		if !keepBackend {
			free()
		}
	}()
	openTargetInput := func() (cu.Input, error) { return backend.Input(target, nil) }

	switch kind {
	case "click":
		mods, err := parseDirectMods(req.Mods)
		if err != nil {
			return api.CUInputResult{}, err
		}
		// The first press of a double click was sent as it was made: this is the second alone.
		press := 1
		if req.Count >= 2 {
			press = 2
		}
		btn := parseDirectButton(req.Button)
		in, err := openTargetInput()
		if err != nil {
			return api.CUInputResult{OK: false, Error: err.Error()}, nil
		}
		defer in.Done()
		h.lastDirect = directFocus{hasPt: true, x: nx, y: ny, windowID: winID, displayID: dispID}
		_ = in.Move(pt)
		in.Hold(mods)
		defer in.Hold(nil)
		if err := in.MouseButton(pt, btn, true, press); err != nil {
			return api.CUInputResult{OK: false, Error: err.Error()}, nil
		}
		time.Sleep(28 * time.Millisecond)
		if err := in.MouseButton(pt, btn, false, press); err != nil {
			return api.CUInputResult{OK: false, Error: err.Error()}, nil
		}
		h.wakeProducersSoon()
		return api.CUInputResult{OK: true}, nil

	case "down":
		mods, err := parseDirectMods(req.Mods)
		if err != nil {
			return api.CUInputResult{}, err
		}
		btn := parseDirectButton(req.Button)
		in, err := openTargetInput()
		if err != nil {
			return api.CUInputResult{OK: false, Error: err.Error()}, nil
		}
		_ = in.Move(pt)
		in.Hold(mods)
		if err := in.MouseButton(pt, btn, true, 1); err != nil {
			in.Hold(nil)
			in.Done()
			return api.CUInputResult{OK: false, Error: err.Error()}, nil
		}
		keepBackend = true
		h.lastDirect = directFocus{hasPt: true, x: nx, y: ny, windowID: winID, displayID: dispID}
		dh := &directHeld{
			backend: backend, in: in, btn: btn, at: pt,
			windowID: winID, displayID: dispID, ox: ox, oy: oy, lw: lw, lh: lh, free: free,
		}
		dh.timer = time.AfterFunc(directHoldMax, func() {
			h.inputMu.Lock()
			if h.direct == dh {
				h.releaseDirectLocked()
			}
			h.inputMu.Unlock()
		})
		h.direct = dh
		h.NotifyProducers()
		return api.CUInputResult{OK: true}, nil

	case "move":
		in, err := openTargetInput()
		if err != nil {
			return api.CUInputResult{OK: false, Error: err.Error()}, nil
		}
		defer in.Done()
		h.lastDirect = directFocus{hasPt: true, x: nx, y: ny, windowID: winID, displayID: dispID}
		if err := in.Move(pt); err != nil {
			return api.CUInputResult{OK: false, Error: err.Error()}, nil
		}
		h.NotifyProducers()
		return api.CUInputResult{OK: true}, nil

	case "scroll":
		if req.DX == 0 && req.DY == 0 {
			return api.CUInputResult{OK: true}, nil
		}
		dx := max(-50, min(50, req.DX))
		dy := max(-50, min(50, req.DY))
		in, err := openTargetInput()
		if err != nil {
			return api.CUInputResult{OK: false, Error: err.Error()}, nil
		}
		defer in.Done()
		h.lastDirect = directFocus{hasPt: true, x: nx, y: ny, windowID: winID, displayID: dispID}
		_ = in.Move(pt)
		if err := in.Scroll(pt, dx, dy); err != nil {
			return api.CUInputResult{OK: false, Error: err.Error()}, nil
		}
		h.wakeProducersSoon()
		return api.CUInputResult{OK: true}, nil

	case "key":
		if strings.TrimSpace(req.Key) == "" {
			return api.CUInputResult{}, errors.New("missing key")
		}
		mods, keyCode, err := cu.ParseKeyCombo(req.Key)
		if err != nil {
			return api.CUInputResult{}, err
		}
		extraMods, err := parseDirectMods(req.Mods)
		if err != nil {
			return api.CUInputResult{}, err
		}
		for _, m := range extraMods {
			if !slices.Contains(mods, m) {
				mods = append(mods, m)
			}
		}
		in, err := openTargetInput()
		if err != nil {
			return api.CUInputResult{OK: false, Error: err.Error()}, nil
		}
		defer in.Done()
		if err := in.PressKey(mods, keyCode); err != nil {
			return api.CUInputResult{OK: false, Error: err.Error()}, nil
		}
		var copied string
		if (keyCode == "c" || keyCode == "x") && slices.Contains(mods, pasteMod()) {
			time.Sleep(55 * time.Millisecond)
			copied, _ = cu.ReadClipboard()
		}
		h.wakeProducersSoon()
		return api.CUInputResult{OK: true, Text: copied}, nil

	case "type":
		if req.Text == "" {
			return api.CUInputResult{OK: true}, nil
		}
		in, err := openTargetInput()
		if err != nil {
			return api.CUInputResult{OK: false, Error: err.Error()}, nil
		}
		defer in.Done()
		err = in.TypeText(req.Text, false)
		if errors.Is(err, cu.ErrNotOnKeyboard) {
			err = in.TypeText(req.Text, true)
		}
		if err != nil {
			return api.CUInputResult{OK: false, Error: err.Error()}, nil
		}
		h.wakeProducersSoon()
		return api.CUInputResult{OK: true}, nil

	case "paste":
		clipErr := cu.WriteClipboard(req.Text)
		in, inErr := openTargetInput()
		if inErr != nil {
			if clipErr == nil {
				return api.CUInputResult{OK: true}, nil
			}
			return api.CUInputResult{OK: false, Error: inErr.Error()}, nil
		}
		defer in.Done()
		if req.Text != "" && runtime.GOOS == "linux" && clipErr != nil {
			if err := in.TypeText(req.Text, true); err != nil {
				return api.CUInputResult{OK: false, Error: err.Error()}, nil
			}
		} else if err := in.PressKey([]cu.Modifier{pasteMod()}, "v"); err != nil {
			if clipErr != nil {
				return api.CUInputResult{OK: false, Error: err.Error()}, nil
			}
		}
		h.wakeProducersSoon()
		return api.CUInputResult{OK: true}, nil

	default:
		return api.CUInputResult{}, fmt.Errorf("unknown cu input kind %q", req.Kind)
	}
}

func (h *Host) resolveDirectSpace(backend cu.Backend, windowID, displayID uint32) (cu.Window, float64, float64, float64, float64, bool, error) {
	win, disp, err := resolveTarget(backend, windowID, displayID)
	if err != nil {
		return cu.Window{}, 0, 0, 0, 0, false, err
	}
	// The preview falls back to the display; a press meant for a closed window goes nowhere.
	if win == nil && windowID != 0 {
		return cu.Window{}, 0, 0, 0, 0, false, fmt.Errorf("window %d is closed", windowID)
	}
	if win != nil && win.LogicalW > 0 && win.LogicalH > 0 {
		px := h.lookupWinPixels(win.ID)
		ox, oy, lw, lh := cu.WindowCaptureBounds(*win, disp, px.W, px.H)
		return *win, ox, oy, lw, lh, true, nil
	}
	if disp.LogicalW <= 0 || disp.LogicalH <= 0 {
		return cu.Window{}, 0, 0, 0, 0, false, errors.New("invalid display dimensions")
	}
	return cu.Window{}, disp.OriginX, disp.OriginY, disp.LogicalW, disp.LogicalH, false, nil
}

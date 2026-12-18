package icu

import (
	"context"
	"fmt"
	"image"
	"math"
	"time"
)

const (
	thumbW            = 160
	thumbH            = 90
	roiW              = 48
	roiH              = 32
	roiSpanX          = 260 // Full-res pixel span around target for local foveal diff.
	roiSpanY          = 180
	pixelDeltaThresh  = 18     // Luma delta to count a downsampled pixel as changed.
	microNoiseRatio   = 0.0015 // <0.15% changed: ignore cursor blink, clock tick, tiny spinner.
	reactionRatio     = 0.0020 // >=0.20% global changed vs baseline counts as a real screen reaction.
	roiReactionRatio  = 0.005  // >=0.5% changed inside the 260x180 foveal patch around click target.
	pollInterval      = 100 * time.Millisecond
	defaultSettleTail = 250 * time.Millisecond
	shortSettleTail   = 150 * time.Millisecond
)

// WaitSpec configures how an action waits for the screen after executing.
type WaitSpec struct {
	Until   WaitMode
	Seconds float64
}

// ValidateWait validates wait mode ("change" or "fixed") and enforces the strict
// 4-choice duration set (0.5, 2, 5, 10 seconds).
func ValidateWait(until string, seconds float64) (WaitSpec, error) {
	mode := WaitMode(until)
	if mode == "" {
		mode = WaitChange
	}
	if mode != WaitChange && mode != WaitFixed {
		return WaitSpec{}, fmt.Errorf("invalid --until %q (must be change or fixed)", until)
	}
	for _, v := range ValidWaitSeconds {
		if math.Abs(seconds-v) < 1e-6 {
			return WaitSpec{Until: mode, Seconds: v}, nil
		}
	}
	return WaitSpec{}, fmt.Errorf("invalid --wait %g (must be one of 0.5, 2, 5, 10)", seconds)
}

// Thumbnail downsamples an image into a small 160x90 grayscale buffer for <0.5ms diffing.
func Thumbnail(src image.Image) ([]byte, int, int) {
	if src == nil {
		return nil, 0, 0
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return nil, 0, 0
	}
	out := make([]byte, thumbW*thumbH)
	switch m := src.(type) {
	case *image.RGBA:
		for ty := 0; ty < thumbH; ty++ {
			sy := (ty*h + h/2) / thumbH
			row := m.Pix[sy*m.Stride:]
			for tx := 0; tx < thumbW; tx++ {
				sx := (tx*w + w/2) / thumbW
				i := sx * 4
				out[ty*thumbW+tx] = luma(row[i], row[i+1], row[i+2])
			}
		}
	case *image.NRGBA:
		for ty := 0; ty < thumbH; ty++ {
			sy := (ty*h + h/2) / thumbH
			row := m.Pix[sy*m.Stride:]
			for tx := 0; tx < thumbW; tx++ {
				sx := (tx*w + w/2) / thumbW
				i := sx * 4
				out[ty*thumbW+tx] = luma(row[i], row[i+1], row[i+2])
			}
		}
	default:
		for ty := 0; ty < thumbH; ty++ {
			sy := b.Min.Y + (ty*h+h/2)/thumbH
			for tx := 0; tx < thumbW; tx++ {
				sx := b.Min.X + (tx*w+w/2)/thumbW
				r, g, bl, _ := src.At(sx, sy).RGBA()
				out[ty*thumbW+tx] = luma(byte(r>>8), byte(g>>8), byte(bl>>8))
			}
		}
	}
	return out, thumbW, thumbH
}

func luma(r, g, b byte) byte {
	return byte((77*int(r) + 150*int(g) + 29*int(b)) >> 8)
}

// DiffRatio returns the fraction of thumbnail pixels whose luma differs by >= pixelDeltaThresh.
func DiffRatio(a, b []byte) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 1.0
	}
	changed := 0
	for i := range a {
		d := int(a[i]) - int(b[i])
		if d < 0 {
			d = -d
		}
		if d >= pixelDeltaThresh {
			changed++
		}
	}
	return float64(changed) / float64(len(a))
}

// WaitResult holds the captured frame and settlement metadata after waiting.
type WaitResult struct {
	Img           image.Image
	Thumb         []byte
	Changed       bool
	SettledReason string
	ElapsedMS     int64
}

// ROIThumbnail extracts a compact 48x32 grayscale patch around center in full-image pixel space
// so subtle local reactions (focus ring, small counter 9.70->9.80, checkbox) are caught immediately.
func ROIThumbnail(src image.Image, center *Point) []byte {
	if src == nil || center == nil {
		return nil
	}
	b := src.Bounds()
	if b.Dx() <= 0 || b.Dy() <= 0 {
		return nil
	}
	r := image.Rect(center.X-roiSpanX/2, center.Y-roiSpanY/2, center.X+roiSpanX/2, center.Y+roiSpanY/2).Intersect(b)
	if r.Dx() < 8 || r.Dy() < 8 {
		return nil
	}
	out := make([]byte, roiW*roiH)
	w, h := r.Dx(), r.Dy()
	for ty := 0; ty < roiH; ty++ {
		sy := r.Min.Y + (ty*h+h/2)/roiH
		for tx := 0; tx < roiW; tx++ {
			sx := r.Min.X + (tx*w+w/2)/roiW
			cr, cg, cb, _ := src.At(sx, sy).RGBA()
			out[ty*roiW+tx] = luma(byte(cr>>8), byte(cg>>8), byte(cb>>8))
		}
	}
	return out
}

// WaitForScreen executes either fixed sleep or two-stage change+settle waiting,
// bounded strictly by spec.Seconds.
func WaitForScreen(ctx context.Context, capture func(context.Context) (image.Image, error), baseThumb []byte, spec WaitSpec) (WaitResult, error) {
	return WaitForScreenROI(ctx, capture, baseThumb, nil, nil, spec)
}

// WaitForScreenROI extends WaitForScreen with foveal local-ROI reaction detection around roiCenter.
func WaitForScreenROI(ctx context.Context, capture func(context.Context) (image.Image, error), baseThumb, baseROI []byte, roiCenter *Point, spec WaitSpec) (WaitResult, error) {
	start := time.Now()
	maxDur := time.Duration(spec.Seconds * float64(time.Second))

	hasReaction := func(th, roi []byte) bool {
		if len(baseThumb) == 0 || DiffRatio(baseThumb, th) >= reactionRatio {
			return true
		}
		if len(baseROI) > 0 && len(roi) == len(baseROI) && DiffRatio(baseROI, roi) >= roiReactionRatio {
			return true
		}
		return false
	}

	if spec.Until == WaitFixed {
		if err := sleepCtx(ctx, maxDur); err != nil {
			return WaitResult{}, err
		}
		img, err := capture(ctx)
		if err != nil {
			return WaitResult{}, err
		}
		th, _, _ := Thumbnail(img)
		roi := ROIThumbnail(img, roiCenter)
		return WaitResult{
			Img:           img,
			Thumb:         th,
			Changed:       hasReaction(th, roi),
			SettledReason: "fixed",
			ElapsedMS:     time.Since(start).Milliseconds(),
		}, nil
	}

	// WaitChange mode: Phase 1 (wait for reaction) -> Phase 2 (wait for short settle tail).
	settleTail := defaultSettleTail
	if spec.Seconds <= 0.5 {
		settleTail = shortSettleTail
	}
	deadline := start.Add(maxDur)

	var (
		lastImg     image.Image
		lastThumb   []byte
		lastROI     []byte
		reacted     bool
		quietSince  time.Time
		firstSample = true
	)

	// Give the UI one brief tick before the first poll so instant reactions settle cleanly.
	initialWait := 60 * time.Millisecond
	if initialWait > maxDur {
		initialWait = maxDur
	}
	if err := sleepCtx(ctx, initialWait); err != nil {
		return WaitResult{}, err
	}

	for {
		img, err := capture(ctx)
		if err != nil {
			return WaitResult{}, err
		}
		th, _, _ := Thumbnail(img)
		roi := ROIThumbnail(img, roiCenter)
		now := time.Now()

		if !reacted {
			if hasReaction(th, roi) {
				reacted = true
				quietSince = now
			}
		} else if !firstSample {
			stillMoving := DiffRatio(lastThumb, th) >= microNoiseRatio ||
				(len(lastROI) > 0 && len(roi) == len(lastROI) && DiffRatio(lastROI, roi) >= roiReactionRatio)
			if stillMoving {
				// Still animating / repainting; reset quiet window.
				quietSince = now
			} else if now.Sub(quietSince) >= settleTail {
				return WaitResult{
					Img:           img,
					Thumb:         th,
					Changed:       true,
					SettledReason: "settled",
					ElapsedMS:     time.Since(start).Milliseconds(),
				}, nil
			}
		}

		lastImg, lastThumb, lastROI = img, th, roi
		firstSample = false

		rem := time.Until(deadline)
		if rem <= 0 {
			reason := "no_change"
			if reacted {
				reason = "timeout_animating"
			}
			return WaitResult{
				Img:           lastImg,
				Thumb:         lastThumb,
				Changed:       reacted,
				SettledReason: reason,
				ElapsedMS:     time.Since(start).Milliseconds(),
			}, nil
		}
		step := pollInterval
		if rem < step {
			step = rem
		}
		if err := sleepCtx(ctx, step); err != nil {
			return WaitResult{}, err
		}
	}
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

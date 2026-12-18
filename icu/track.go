package icu

import (
	"image"
	"math"
)

const (
	// Template half-size in downsampled (1x logical) pixels: 48x24px captures the target
	// widget plus a small slice of adjacent context so repeated icons stay distinguishable.
	trackHalfW = 24
	trackHalfH = 12

	// Search window around original position in downsampled pixels (generous vertical
	// corridor for scrolling chat/lists, tighter horizontal corridor).
	trackSearchX = 90
	trackSearchY = 360

	trackMinStdDev   = 8.0  // Skip tracking on flat/blank regions (e.g. empty canvas or whitespace).
	trackSameThresh  = 0.94 // Instant hit at original coordinates if NCC >= 0.94.
	trackMatchThresh = 0.84 // Minimum NCC required to retarget to a shifted position.
	trackProxWeight  = 0.05 // Mild distance bonus preferring the nearest match among near-ties.
)

// TrackResult describes whether a target stayed put, shifted (scrolled), or disappeared.
type TrackResult struct {
	Found   bool
	Skipped bool // True if template was too flat/small to track reliably.
	Shifted bool
	NewPx   Point
	DeltaPx Point
	Score   float64
}

// TrackTarget locates the visual template around origPx from prevImg inside curImg.
// Both images are raw-resolution captures of the same display/window; internally it
// downsamples high-DPI frames (step=2 for Retina/4K) so coarse-to-fine search finishes
// in ~2-5ms in pure Go.
func TrackTarget(prevImg, curImg image.Image, origPx Point) TrackResult {
	if prevImg == nil || curImg == nil {
		return TrackResult{Found: true, Skipped: true, NewPx: origPx}
	}
	pb, cb := prevImg.Bounds(), curImg.Bounds()
	if pb.Dx() <= 0 || pb.Dy() <= 0 || cb.Dx() <= 0 || cb.Dy() <= 0 {
		return TrackResult{Found: true, Skipped: true, NewPx: origPx}
	}
	// If image dimensions changed drastically (e.g. window resized), skip pixel tracking.
	if absInt(pb.Dx()-cb.Dx()) > max(32, pb.Dx()/8) || absInt(pb.Dy()-cb.Dy()) > max(32, pb.Dy()/8) {
		return TrackResult{Found: true, Skipped: true, NewPx: origPx}
	}

	step := 1
	if max(pb.Dx(), pb.Dy()) > 1920 {
		step = 2
	}

	prevG := toGrayPlane(prevImg, step)
	curG := toGrayPlane(curImg, step)

	ox := (origPx.X - pb.Min.X) / step
	oy := (origPx.Y - pb.Min.Y) / step

	// Clamp template inside prevG.
	x1 := max(0, ox-trackHalfW)
	y1 := max(0, oy-trackHalfH)
	x2 := min(prevG.w, ox+trackHalfW)
	y2 := min(prevG.h, oy+trackHalfH)
	tw, th := x2-x1, y2-y1
	if tw < 12 || th < 8 || tw > curG.w || th > curG.h {
		return TrackResult{Found: true, Skipped: true, NewPx: origPx}
	}

	tmpl := extractPatch(prevG, x1, y1, tw, th)
	tMean, tVar := patchStats(tmpl)
	tStd := math.Sqrt(tVar)
	if tStd < trackMinStdDev {
		// Target sits on a uniform/flat background (e.g. blank input or canvas); don't chase noise.
		return TrackResult{Found: true, Skipped: true, NewPx: origPx}
	}

	// Fast path (<0.1ms): check exact original position first.
	if x1+tw <= curG.w && y1+th <= curG.h {
		if score := patchNCC(tmpl, tMean, tStd, curG, x1, y1, tw, th); score >= trackSameThresh {
			return TrackResult{Found: true, NewPx: origPx, Score: round2(score)}
		}
	}

	// Search bounds in curG for top-left (cx, cy) of matching patch.
	minX := max(0, x1-trackSearchX)
	maxX := min(curG.w-tw, x1+trackSearchX)
	minY := max(0, y1-trackSearchY)
	maxY := min(curG.h-th, y1+trackSearchY)
	if minX > maxX || minY > maxY {
		return TrackResult{Found: true, Skipped: true, NewPx: origPx}
	}
	maxDist := math.Hypot(float64(trackSearchX), float64(trackSearchY))

	// Coarse pass on a 2x box-averaged plane: smooths 1px edges so stride-2 grid points
	// never miss thin UI borders, then refines the top 6 peaks at exact 1px resolution.
	coarsePrev := downsample2x(prevG)
	coarseCur := downsample2x(curG)
	cx1, cy1 := x1/2, y1/2
	ctw, cth := max(4, tw/2), max(4, th/2)
	if cx1+ctw > coarsePrev.w {
		ctw = coarsePrev.w - cx1
	}
	if cy1+cth > coarsePrev.h {
		cth = coarsePrev.h - cy1
	}
	cTmpl := extractPatch(coarsePrev, cx1, cy1, ctw, cth)
	cMean, cVar := patchStats(cTmpl)
	cStd := math.Sqrt(cVar)

	type cand struct {
		x, y  int
		score float64
	}
	var top [6]cand
	for i := range top {
		top[i].score = -2
	}
	if cStd >= 3.0 && ctw >= 4 && cth >= 3 {
		cMinX := max(0, minX/2)
		cMaxX := min(coarseCur.w-ctw, maxX/2)
		cMinY := max(0, minY/2)
		cMaxY := min(coarseCur.h-cth, maxY/2)
		for cy := cMinY; cy <= cMaxY; cy += 2 {
			for cx := cMinX; cx <= cMaxX; cx += 2 {
				ncc := patchNCC(cTmpl, cMean, cStd, coarseCur, cx, cy, ctw, cth)
				if ncc < 0.45 {
					continue
				}
				d := math.Hypot(float64(cx*2-x1), float64(cy*2-y1)) / maxDist
				eff := ncc - trackProxWeight*d
				if eff > top[len(top)-1].score {
					top[len(top)-1] = cand{cx * 2, cy * 2, eff}
					for j := len(top) - 1; j > 0 && top[j].score > top[j-1].score; j-- {
						top[j], top[j-1] = top[j-1], top[j]
					}
				}
			}
		}
	}

	// Fine pass: 1px exact NCC in ±5px neighborhood around each top coarse peak.
	bestNCC := -2.0
	bestEff := -2.0
	bestX, bestY := x1, y1
	for _, c := range top {
		if c.score < 0 {
			continue
		}
		fx1, fx2 := max(minX, c.x-5), min(maxX, c.x+5)
		fy1, fy2 := max(minY, c.y-5), min(maxY, c.y+5)
		for cy := fy1; cy <= fy2; cy++ {
			for cx := fx1; cx <= fx2; cx++ {
				ncc := patchNCC(tmpl, tMean, tStd, curG, cx, cy, tw, th)
				if ncc < trackMatchThresh {
					continue
				}
				d := math.Hypot(float64(cx-x1), float64(cy-y1)) / maxDist
				eff := ncc - trackProxWeight*d
				if eff > bestEff {
					bestEff = eff
					bestNCC = ncc
					bestX, bestY = cx, cy
				}
			}
		}
	}

	if bestNCC < trackMatchThresh {
		return TrackResult{Found: false, NewPx: origPx, Score: round2(maxFloat(0, bestNCC))}
	}

	dx := (bestX - x1) * step
	dy := (bestY - y1) * step
	newPx := Point{
		X: min(max(origPx.X+dx, cb.Min.X), cb.Max.X-1),
		Y: min(max(origPx.Y+dy, cb.Min.Y), cb.Max.Y-1),
	}
	shifted := absInt(dx) >= 3 || absInt(dy) >= 3
	return TrackResult{
		Found:   true,
		Shifted: shifted,
		NewPx:   newPx,
		DeltaPx: Point{X: dx, Y: dy},
		Score:   round2(bestNCC),
	}
}

type grayPlane struct {
	pix  []byte
	w, h int
}

func toGrayPlane(src image.Image, step int) grayPlane {
	b := src.Bounds()
	w := max(1, (b.Dx()+step-1)/step)
	h := max(1, (b.Dy()+step-1)/step)
	pix := make([]byte, w*h)
	switch m := src.(type) {
	case *image.RGBA:
		for y := 0; y < h; y++ {
			sy := y * step
			row := m.Pix[sy*m.Stride:]
			dst := pix[y*w:]
			for x := 0; x < w; x++ {
				i := x * step * 4
				dst[x] = luma(row[i], row[i+1], row[i+2])
			}
		}
	case *image.NRGBA:
		for y := 0; y < h; y++ {
			sy := y * step
			row := m.Pix[sy*m.Stride:]
			dst := pix[y*w:]
			for x := 0; x < w; x++ {
				i := x * step * 4
				dst[x] = luma(row[i], row[i+1], row[i+2])
			}
		}
	default:
		for y := 0; y < h; y++ {
			sy := b.Min.Y + y*step
			dst := pix[y*w:]
			for x := 0; x < w; x++ {
				sx := b.Min.X + x*step
				r, g, bl, _ := src.At(sx, sy).RGBA()
				dst[x] = luma(byte(r>>8), byte(g>>8), byte(bl>>8))
			}
		}
	}
	return grayPlane{pix: pix, w: w, h: h}
}

func downsample2x(g grayPlane) grayPlane {
	w := max(1, g.w/2)
	h := max(1, g.h/2)
	pix := make([]byte, w*h)
	for y := 0; y < h; y++ {
		r0 := g.pix[(y*2)*g.w:]
		r1 := g.pix[(y*2+1)*g.w:]
		dst := pix[y*w:]
		for x := 0; x < w; x++ {
			i := x * 2
			dst[x] = byte((int(r0[i]) + int(r0[i+1]) + int(r1[i]) + int(r1[i+1]) + 2) / 4)
		}
	}
	return grayPlane{pix: pix, w: w, h: h}
}

func extractPatch(g grayPlane, x, y, w, h int) []byte {
	out := make([]byte, w*h)
	for row := 0; row < h; row++ {
		copy(out[row*w:(row+1)*w], g.pix[(y+row)*g.w+x:(y+row)*g.w+x+w])
	}
	return out
}

func patchStats(p []byte) (mean, variance float64) {
	n := float64(len(p))
	var sum, sumSq float64
	for _, v := range p {
		f := float64(v)
		sum += f
		sumSq += f * f
	}
	mean = sum / n
	variance = sumSq/n - mean*mean
	if variance < 0 {
		variance = 0
	}
	return mean, variance
}

func patchNCC(tmpl []byte, tMean, tStd float64, cur grayPlane, x, y, w, h int) float64 {
	return patchNCCSub(tmpl, tMean, tStd, cur, x, y, w, h, 1)
}

func patchNCCSub(tmpl []byte, tMean, tStd float64, cur grayPlane, x, y, w, h, stride int) float64 {
	var sumC, sumCSq, sumTC float64
	var n int
	for row := 0; row < h; row += stride {
		tOff := row * w
		cOff := (y+row)*cur.w + x
		for col := 0; col < w; col += stride {
			tv := float64(tmpl[tOff+col])
			cv := float64(cur.pix[cOff+col])
			sumC += cv
			sumCSq += cv * cv
			sumTC += tv * cv
			n++
		}
	}
	if n == 0 {
		return 0
	}
	fn := float64(n)
	cMean := sumC / fn
	cVar := sumCSq/fn - cMean*cMean
	if cVar < 1.0 {
		return 0
	}
	cStd := math.Sqrt(cVar)
	// For subsampled pass recompute exact tmpl mean/std? Using full tMean/tStd is accurate within ~1%.
	cov := sumTC/fn - tMean*cMean
	return cov / (tStd * cStd)
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

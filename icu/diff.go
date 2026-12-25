package icu

import (
	"bytes"
	"context"
	"image"
	"image/draw"
	"time"
)

const (
	thumbW           = 160
	thumbH           = 90
	roiW             = 48
	roiH             = 32
	roiSpanX         = 260 // Full-res pixel span around target for local foveal diff.
	roiSpanY         = 180
	pixelDeltaThresh = 18     // Luma delta to count a downsampled pixel as changed.
	reactionRatio    = 0.0020 // >=0.20% global changed vs baseline counts as a real screen reaction.
	roiReactionRatio = 0.005  // >=0.5% changed inside the 260x180 foveal patch around click target.
	caretMaxW        = 4      // px: a change no wider than this is the caret blinking.
)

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

// typedChange reports whether what differs between two screens is wider than a blinking caret:
// typed letters are too few pixels for the thumbnails, and nothing says where they went.
func typedChange(a, b image.Image) bool {
	if a.Bounds() != b.Bounds() {
		return true
	}
	x, y := asRGBA(a), asRGBA(b)
	w, h := x.Rect.Dx(), x.Rect.Dy()
	minX, maxX := w, -1
	for row := 0; row < h; row++ {
		p, q := x.Pix[row*x.Stride:][:w*4], y.Pix[row*y.Stride:][:w*4]
		if bytes.Equal(p, q) {
			continue
		}
		for i := 0; i < w; i++ {
			d := int(luma(p[i*4], p[i*4+1], p[i*4+2])) - int(luma(q[i*4], q[i*4+1], q[i*4+2]))
			if d >= pixelDeltaThresh || -d >= pixelDeltaThresh {
				minX, maxX = min(minX, i), max(maxX, i)
			}
		}
	}
	return maxX-minX >= caretMaxW
}

func asRGBA(m image.Image) *image.RGBA {
	if r, ok := m.(*image.RGBA); ok {
		return r
	}
	out := image.NewRGBA(m.Bounds())
	draw.Draw(out, out.Rect, m, m.Bounds().Min, draw.Src)
	return out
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

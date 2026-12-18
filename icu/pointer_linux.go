//go:build linux

package icu

import (
	"github.com/jezek/xgb/shape"
	x "github.com/jezek/xgb/xproto"
	"math"
)

// X11 draws the marker on the script connection. Closing it releases the
// window automatically, so no separate AppKit-style helper is required.
func RunPointer() {}

func (b *xDesktop) showPointer(rx, ry int16) {
	if b.marker == 0 {
		b.marker = b.createMarker()
		if b.marker == 0 {
			b.shape = false
			return
		}
	}
	values := []uint32{uint32(int32(rx) - int32(pointerHotX)), uint32(int32(ry) - int32(math.Round(pointerHotY))), x.StackModeAbove}
	x.ConfigureWindow(b.c, b.marker, x.ConfigWindowX|x.ConfigWindowY|x.ConfigWindowStackMode, values)
	x.MapWindow(b.c, b.marker)
}

// Use an empty input shape so the marker cannot receive mouse events or
// change the target of a click. Leave other pixel formats unmodified.
func (b *xDesktop) createMarker() x.Window {
	if !b.shape || b.screen.RootDepth != 24 || b.setup.ImageByteOrder != x.ImageOrderLSBFirst {
		return 0
	}
	ok := false
	for _, f := range b.setup.PixmapFormats {
		if f.Depth == 24 && f.BitsPerPixel == 32 {
			ok = true
		}
	}
	if !ok {
		return 0
	}
	const n = 32
	img := renderPointerImage(n)
	pixels := make([]byte, n*n*4)
	var spans []x.Rectangle
	for row := 0; row < n; row++ {
		start := -1
		for col := 0; col <= n; col++ {
			c := img.RGBAAt(col, row)
			if c.A >= 128 {
				i := (row*n + col) * 4
				pixels[i], pixels[i+1], pixels[i+2] = c.B, c.G, c.R
				if start < 0 {
					start = col
				}
			} else if start >= 0 {
				spans = append(spans, x.Rectangle{X: int16(start), Y: int16(row), Width: uint16(col - start), Height: 1})
				start = -1
			}
		}
	}
	pic, err := x.NewPixmapId(b.c)
	if err != nil || x.CreatePixmapChecked(b.c, 24, pic, x.Drawable(b.root), n, n).Check() != nil {
		return 0
	}
	defer x.FreePixmap(b.c, pic)
	gc, err := x.NewGcontextId(b.c)
	if err != nil || x.CreateGCChecked(b.c, gc, x.Drawable(pic), 0, nil).Check() != nil {
		return 0
	}
	defer x.FreeGC(b.c, gc)
	if x.PutImageChecked(b.c, x.ImageFormatZPixmap, x.Drawable(pic), gc, n, n, 0, 0, 0, 24, pixels).Check() != nil {
		return 0
	}
	id, err := x.NewWindowId(b.c)
	if err != nil {
		return 0
	}
	if err = x.CreateWindowChecked(b.c, 24, id, b.root, 0, 0, n, n, 0, x.WindowClassInputOutput, b.screen.RootVisual, x.CwBackPixmap|x.CwOverrideRedirect, []uint32{uint32(pic), 1}).Check(); err != nil {
		return 0
	}
	if shape.RectanglesChecked(b.c, shape.SoSet, shape.SkInput, x.ClipOrderingUnsorted, id, 0, 0, nil).Check() != nil ||
		shape.RectanglesChecked(b.c, shape.SoSet, shape.SkBounding, x.ClipOrderingUnsorted, id, 0, 0, spans).Check() != nil {
		x.DestroyWindow(b.c, id)
		return 0
	}
	return id
}

package icu

import (
	"bytes"
	"image/png"
	"math"
	"testing"
)

func TestPointerHotspot(t *testing.T) {
	raw, err := renderPointerPNG()
	if err != nil {
		t.Fatalf("renderPointerPNG failed: %v", err)
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("png.Decode failed: %v", err)
	}
	size := img.Bounds().Size()

	// Corners must stay completely transparent so the panel silhouette never clips.
	for _, pt := range [][2]int{{0, 0}, {size.X - 1, 0}, {0, size.Y - 1}, {size.X - 1, size.Y - 1}} {
		_, _, _, a := img.At(pt[0], pt[1]).RGBA()
		if a != 0 {
			t.Fatalf("corner (%d,%d) alpha=%d, want 0", pt[0], pt[1], a)
		}
	}

	// Hotspot tip should land on an opaque part of the cursor tip.
	hx := int(math.Round(pointerHotX * float64(size.X) / pointerSizePt))
	hy := int(math.Round(pointerHotY * float64(size.Y) / pointerSizePt))
	_, _, _, ha := img.At(hx, hy).RGBA()
	if ha < 0x8000 {
		t.Fatalf("hotspot (%d,%d) alpha=%#x, want opaque tip", hx, hy, ha)
	}
}

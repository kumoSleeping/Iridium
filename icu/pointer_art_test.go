package icu

import (
	"bytes"
	"image/color"
	"image/png"
	"math"
	"os"
	"testing"
)

// The pointer drawn points where it clicks: its tip is at the hotspot.
func TestPointerHotspot(t *testing.T) {
	for _, k := range []float64{1, 0.82} {
		img, err := png.Decode(bytes.NewReader(pointerPNG(Cursor{Color: 0xE08030}, k)))
		if err != nil {
			t.Fatal(err)
		}
		hx, hy := int(math.Round((pointerHotX+0.4)*pointerArtScale)), int(math.Round((pointerHotY+0.6)*pointerArtScale))
		if _, _, _, a := img.At(hx, hy).RGBA(); a < 0x8000 {
			t.Errorf("at %v, hotspot (%d,%d) alpha=%#x, want opaque tip", k, hx, hy, a)
		}
	}
}

// A press shrinks the gem alone: the picture keeps its size and the name its place.
func TestPointerLabel(t *testing.T) {
	c := Cursor{Name: "Hideki 秀樹", Color: 0x3070F0}
	up, down := pointerArt(c, 2, 1), pointerArt(c, 2, 0.82)
	if up.Rect != down.Rect {
		t.Fatal(up.Rect, down.Rect)
	}
	if f := os.Getenv("ICU_POINTER_PNG"); f != "" {
		os.WriteFile(f, pointerPNG(c, 1), 0o600)
	}
	if up.Rect.Dx() <= 2*pointerSizePt {
		t.Skip("no font here")
	}
	if at := up.RGBAAt(up.Rect.Dx()-labelH, 2*labelY+3); at != (color.RGBA{0x30, 0x70, 0xF0, 255}) {
		t.Errorf("the name's ground is %v", at)
	}
}

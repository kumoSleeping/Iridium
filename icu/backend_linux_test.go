//go:build linux

package icu

import (
	"image/color"
	"testing"

	x "github.com/jezek/xgb/xproto"
)

// A VNC display can advertise a different depth and stride than the client.
// The image must still have the same pixels at the same click coordinates.
func TestX11WindowPixels(t *testing.T) {
	for _, tc := range []struct {
		name       string
		rgb        [3]uint32
		bpp, order byte
		raw        []byte
	}{
		{"RGB565 with row padding", [3]uint32{0xf800, 0x7e0, 31}, 16, x.ImageOrderLSBFirst, []byte{0, 248, 12, 13, 31, 0, 14, 15}},
		{"BGRX", [3]uint32{0xff0000, 0xff00, 0xff}, 32, x.ImageOrderLSBFirst, []byte{0, 0, 255, 23, 255, 0, 0, 25}},
		{"big endian RGB", [3]uint32{0xff0000, 0xff00, 0xff}, 24, x.ImageOrderMSBFirst, []byte{255, 0, 0, 21, 0, 0, 255, 25}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := x.Format{BitsPerPixel: tc.bpp, ScanlinePad: 32}
			v := x.VisualInfo{Class: x.VisualClassTrueColor, RedMask: tc.rgb[0], GreenMask: tc.rgb[1], BlueMask: tc.rgb[2]}
			got, err := decodeXImage(tc.raw, 1, 2, f, v, tc.order)
			if err != nil {
				t.Fatal(err)
			}
			if got.RGBAAt(0, 0) != (color.RGBA{R: 255, A: 255}) || got.RGBAAt(0, 1) != (color.RGBA{B: 255, A: 255}) {
				t.Fatalf("wrong colors: %v", got.Pix)
			}
		})
	}
}

package desktop

import (
	"fmt"
	"testing"

	mui "github.com/egoist/mygo/ui"
)

// The cover fading in at night is dark throughout: a color gone clear is drawn in the theme's text
// color, white (otae-c #647: white, then black, then the cover).
func TestCoverFadingInStaysDark(t *testing.T) {
	it := &railItem{url: "https://ir.example", label: "example", letter: "E"}
	for _, o := range []float32{0, 0.001, 0.002, 0.004, 0.01, 0.03} {
		tt := mui.NewTester(func(c *mui.Context) {
			mui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Children(func() {
				coverView(c, mainDraw{cover: it, sideW: 292}, 1, o, railNight)
			})
		}, 1100, 700)
		tt.SetDark(true) // the system's dark: its text color white
		tt.Frame()
		img := tt.Image()
		b := img.Bounds()
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				px := img.RGBAAt(x, y)
				if px.R > 60 || px.G > 60 || px.B > 60 {
					t.Fatalf("content at %v: (%d,%d) is %v, not dark", o, x, y, fmt.Sprint(px))
				}
			}
		}
	}
}

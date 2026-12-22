package desktop

import (
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	mui "github.com/egoist/mygo/ui"
)

// The cover fading in at night is dark throughout: a color gone clear is drawn in the theme's text
// color, white (otae-c #647: white, then black, then the cover).
func TestCoverFadingInStaysDark(t *testing.T) {
	it := &railItem{url: "https://ir.example", label: "example", letter: "E"}
	for _, o := range []float32{0, 0.001, 0.002, 0.004, 0.01, 0.03} {
		for _, tall := range []bool{false, true} {
			w, h := 1100, 700
			if tall {
				w, h = 420, 800
			}
			tt := mui.NewTester(func(c *mui.Context) {
				mui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Children(func() {
					coverView(c, mainDraw{cover: it, sideW: 292}, 1, o, railNight, tall, 0)
				})
			}, w, h)
			tt.SetDark(true) // the system's dark: its text color white
			tt.Frame()
			img := tt.Image()
			b := img.Bounds()
			for y := b.Min.Y; y < b.Max.Y; y++ {
				for x := b.Min.X; x < b.Max.X; x++ {
					px := img.RGBAAt(x, y)
					if px.R > 60 || px.G > 60 || px.B > 60 {
						t.Fatalf("content at %v (tall %v): (%d,%d) is %v, not dark", o, tall, x, y, fmt.Sprint(px))
					}
				}
			}
		}
	}
}

// The cover in the portrait layout is the page's there: no sidebar, its top bar, the Iridium in
// the middle (kumo #330). COVER_PNG=dir writes it there to look at.
func TestCoverPortrait(t *testing.T) {
	it := &railItem{url: "https://ir.example", label: "example", letter: "E"}
	for _, night := range []bool{false, true} {
		p := railDay
		if night {
			p = railNight
		}
		tt := mui.NewTester(func(c *mui.Context) {
			mui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Children(func() {
				coverView(c, mainDraw{cover: it, sideW: 292}, 1, 1, p, true, 0)
			})
		}, 420, 800)
		tt.SetDark(night)
		tt.Frame()
		img := tt.Image()
		if dir := os.Getenv("COVER_PNG"); dir != "" {
			f, err := os.Create(filepath.Join(dir, fmt.Sprintf("cover-portrait-%v.png", night)))
			if err == nil {
				png.Encode(f, img)
				f.Close()
			}
		}
		// Between the top bar and the code band, nothing: no sidebar's sketch (its rows there).
		ground := img.RGBAAt(400, 400)
		for y := 60; y < 170; y++ {
			for x := 20; x < 280; x++ {
				if img.RGBAAt(x, y) != ground {
					t.Fatalf("night %v: something at (%d,%d) where a sidebar would be", night, x, y)
				}
			}
		}
	}
}

func TestCoverStartingShowsUpdateLabel(t *testing.T) {
	if got := enWords["连接中（应用更新）"]; got != "Connecting (updating)" {
		t.Fatalf("enWords[连接中（应用更新）] = %q", got)
	}
	it := &railItem{url: "https://ir.example", label: "example", letter: "E"}
	tt := mui.NewTester(func(c *mui.Context) {
		mui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Children(func() {
			coverView(c, mainDraw{cover: it, loading: true, starting: true, sideW: 292}, 1, 1, railDay, false, 0)
		})
	}, 1100, 700)
	tt.Frame()
}

func TestCoverStuckAndUnfocusedRenderStaticCalmFrame(t *testing.T) {
	it := &railItem{url: "https://ir.example", label: "example", letter: "E"}
	for _, tc := range []struct {
		name string
		draw mainDraw
	}{
		{"stuck", mainDraw{cover: it, loading: true, stuck: true, sideW: 292}},
		{"unfocused", mainDraw{cover: it, loading: true, unfocused: true, sideW: 292}},
	} {
		tt := mui.NewTester(func(c *mui.Context) {
			mui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Children(func() {
				coverView(c, tc.draw, 1, 1, railNight, false, 0)
			})
		}, 1100, 700)
		tt.SetDark(true)
		tt.Frame()
		img1 := tt.Image()
		tt.Frame()
		img2 := tt.Image()
		if !bytesEqualRGBA(img1.Pix, img2.Pix) {
			t.Fatalf("%s cover kept animating across frames", tc.name)
		}
	}
}

func bytesEqualRGBA(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

package desktop

import (
	"bytes"
	"image/png"
	"testing"

	"github.com/kumoSleeping/iridium/internal/api"
)

func TestTodoCount(t *testing.T) {
	sideFeed.Lock()
	sideInit()
	was := sideFeed.sides
	sideFeed.sides = map[string]sideAt{
		"https://a": {Side: api.Side{Asks: 1, Needs: []api.SideRow{{ID: "x"}, {ID: "y"}}, Done: []api.SideRow{{ID: "z"}}}},
		"https://b": {Side: api.Side{Needs: []api.SideRow{{ID: "x"}}, Running: []api.SideRow{{ID: "w"}}}},
	}
	sideFeed.Unlock()
	t.Cleanup(func() { sideFeed.Lock(); sideFeed.sides = was; sideFeed.Unlock() })
	if n := todoCount(); n != 4 {
		t.Fatalf("count %d, want 4 (asks and needs, not done or running)", n)
	}
}

func TestDotted(t *testing.T) {
	for _, f := range []struct {
		name string
		mono bool
	}{{"assets/tray.png", false}, {"assets/tray-mac.png", true}} {
		raw, err := assets.ReadFile(f.name)
		if err != nil {
			t.Fatal(err)
		}
		before, _ := png.Decode(bytes.NewReader(raw))
		img, err := png.Decode(bytes.NewReader(dotted(raw, f.mono)))
		if err != nil {
			t.Fatalf("%s: %v", f.name, err)
		}
		w := img.Bounds().Dx()
		r := float64(w) * 0.18
		cx, cy := int(float64(w)-r-float64(w)*0.02), int(r+float64(w)*0.02)
		cr, cg, cb, ca := img.At(cx, cy).RGBA()
		if f.mono && (ca>>8 != 255 || cr|cg|cb != 0) {
			t.Fatalf("%s: dot %d %d %d %d, want opaque black", f.name, cr>>8, cg>>8, cb>>8, ca>>8)
		}
		if !f.mono && (cr>>8 != uint32(todoAmber.R) || cg>>8 != uint32(todoAmber.G) || ca>>8 != 255) {
			t.Fatalf("%s: dot %d %d %d %d, want amber", f.name, cr>>8, cg>>8, cb>>8, ca>>8)
		}
		// The mark's lower left as it was.
		x, y := w/4, w*3/4
		if a, b := img.At(x, y), before.At(x, y); func() bool { r1, g1, b1, a1 := a.RGBA(); r2, g2, b2, a2 := b.RGBA(); return r1>>8 != r2>>8 || g1>>8 != g2>>8 || b1>>8 != b2>>8 || a1>>8 != a2>>8 }() {
			t.Fatalf("%s: the mark changed away from the dot", f.name)
		}
	}
}

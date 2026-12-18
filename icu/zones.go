package icu

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"strings"

	"github.com/kumoSleeping/iridium/icu/uimark"
	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"
)

// ZoneSpec defines one of the 6 screen zones (3 columns x 2 rows: A B C / D E F).
type ZoneSpec struct {
	Name  string     `json:"name"`
	Col   int        `json:"col"`
	Row   int        `json:"row"`
	Color color.RGBA `json:"-"`
	Hex   string     `json:"color"`
}

// Zones defines the 6 fixed high-contrast color zones covering a 3x2 screen grid:
// Top row:    A (ice cyan)  | B (emerald) | C (warm orange)
// Bottom row: D (violet)    | E (gold)    | F (rose)
var Zones = [6]ZoneSpec{
	{Name: "A", Col: 0, Row: 0, Color: color.RGBA{56, 189, 248, 255}, Hex: "#38BDF8"},
	{Name: "B", Col: 1, Row: 0, Color: color.RGBA{52, 211, 153, 255}, Hex: "#34D399"},
	{Name: "C", Col: 2, Row: 0, Color: color.RGBA{251, 146, 60, 255}, Hex: "#FB923C"},
	{Name: "D", Col: 0, Row: 1, Color: color.RGBA{167, 139, 250, 255}, Hex: "#A78BFA"},
	{Name: "E", Col: 1, Row: 1, Color: color.RGBA{250, 204, 21, 255}, Hex: "#FACC15"},
	{Name: "F", Col: 2, Row: 1, Color: color.RGBA{244, 114, 182, 255}, Hex: "#F472B6"},
}

// ParseZoneName returns the ZoneSpec for "A".."F" (case-insensitive).
func ParseZoneName(s string) (ZoneSpec, bool) {
	u := strings.ToUpper(strings.TrimSpace(s))
	for _, z := range Zones {
		if z.Name == u {
			return z, true
		}
	}
	return ZoneSpec{}, false
}

// ZoneRect returns the pixel rectangle for zone z within bounds.
// When overlapFrac > 0 (e.g. 0.08 for zoom), the rectangle expands slightly past
// internal dividers so controls straddling a boundary are never sliced in half.
func ZoneRect(bounds image.Rectangle, z ZoneSpec, overlapFrac float64) image.Rectangle {
	w, h := bounds.Dx(), bounds.Dy()
	x0 := bounds.Min.X + w*z.Col/3
	x1 := bounds.Min.X + w*(z.Col+1)/3
	y0 := bounds.Min.Y + h*z.Row/2
	y1 := bounds.Min.Y + h*(z.Row+1)/2
	if overlapFrac > 0 {
		px := int(float64(x1-x0) * overlapFrac)
		py := int(float64(y1-y0) * overlapFrac)
		x0 -= px
		x1 += px
		y0 -= py
		y1 += py
	}
	return image.Rect(x0, y0, x1, y1).Intersect(bounds)
}

func zoneForPoint(bounds image.Rectangle, pt image.Point) ZoneSpec {
	w, h := max(1, bounds.Dx()), max(1, bounds.Dy())
	col := min(2, max(0, (pt.X-bounds.Min.X)*3/w))
	row := min(1, max(0, (pt.Y-bounds.Min.Y)*2/h))
	return Zones[row*3+col]
}

// ZonedMark pairs a detected rectangle with its zone and compact label (e.g. "E12").
type ZonedMark struct {
	Zone  ZoneSpec
	Label string
	Rect  image.Rectangle
}

// DetectZoned partitions uimark detections into the 6 color zones (A-F) when zoomZone is empty,
// or assigns all marks to zoomZone when zoomed. When limit <= 0, all detected marks are kept.
func DetectZoned(src image.Image, limit int, zoomZone string) []ZonedMark {
	b := src.Bounds()
	if b.Empty() {
		return nil
	}
	const unlimited = 100000
	if z, ok := ParseZoneName(zoomZone); ok {
		lim := limit
		if lim <= 0 {
			lim = unlimited
		}
		rects := uimark.Detect(src, lim)
		out := make([]ZonedMark, len(rects))
		for i, r := range rects {
			out[i] = ZonedMark{Zone: z, Label: fmt.Sprintf("%s%d", z.Name, i+1), Rect: r}
		}
		return out
	}

	poolLimit := unlimited
	if limit > 0 {
		poolLimit = max(limit*3, 400)
	}
	all := uimark.Detect(src, poolLimit)

	buckets := make([][]image.Rectangle, len(Zones))
	for _, r := range all {
		c := r.Min.Add(r.Size().Div(2))
		z := zoneForPoint(b, c)
		idx := z.Row*3 + z.Col
		buckets[idx] = append(buckets[idx], r)
	}

	if limit <= 0 {
		out := make([]ZonedMark, 0, len(all))
		for i, z := range Zones {
			for j, r := range buckets[i] {
				out = append(out, ZonedMark{
					Zone:  z,
					Label: fmt.Sprintf("%s%d", z.Name, j+1),
					Rect:  r,
				})
			}
		}
		return out
	}

	// Optional explicit cap: water-fill evenly across the 6 zones.
	quotas := make([]int, len(Zones))
	remaining := limit
	for remaining > 0 {
		progress := false
		for i := range Zones {
			if remaining == 0 {
				break
			}
			if quotas[i] < len(buckets[i]) {
				quotas[i]++
				remaining--
				progress = true
			}
		}
		if !progress {
			break
		}
	}

	out := make([]ZonedMark, 0, limit)
	for i, z := range Zones {
		bkt := buckets[i]
		q := quotas[i]
		if len(bkt) > q && q > 0 {
			sampled := make([]image.Rectangle, q)
			for j := 0; j < q; j++ {
				sampled[j] = bkt[(j*len(bkt))/q]
			}
			bkt = sampled
		} else if q == 0 {
			bkt = nil
		}
		for j, r := range bkt {
			out = append(out, ZonedMark{
				Zone:  z,
				Label: fmt.Sprintf("%s%d", z.Name, j+1),
				Rect:  r,
			})
		}
	}
	return out
}

// OverlayZoned draws the 6 color-coded zone dividers/badges and labeled landmark boxes.
// In zoomed mode (zoomZone != ""), it omits internal grid dividers and stamps a single
// "<Z> ZOOM" badge in the top-left corner using that zone's signature color.
func OverlayZoned(src image.Image, marks []ZonedMark, zoomZone string) *image.RGBA {
	b := src.Bounds()
	dst := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(dst, dst.Bounds(), src, b.Min, draw.Src)
	ob := dst.Bounds()

	scale := 1
	if max(ob.Dx(), ob.Dy()) > 1920 {
		scale = 2
	}
	ink := color.RGBA{14, 22, 38, 255}
	inkUniform := image.NewUniform(ink)

	fill := func(r image.Rectangle, c image.Image) { draw.Draw(dst, r.Intersect(ob), c, image.Point{}, draw.Src) }
	outline := func(r image.Rectangle, c image.Image) {
		x, y, u, v := r.Min.X, r.Min.Y, r.Max.X, r.Max.Y
		fill(image.Rect(x, y, u, y+scale), c)
		fill(image.Rect(x, v-scale, u, v), c)
		fill(image.Rect(x, y, x+scale, v), c)
		fill(image.Rect(u-scale, y, u, v), c)
	}

	// 1. Draw 3x2 zone dividers and corner badges on overview frames.
	if z, zoomed := ParseZoneName(zoomZone); zoomed {
		drawZoneBadge(dst, image.Pt(10, 10), z.Name+" ZOOM", z.Color, ink, scale)
	} else {
		w, h := ob.Dx(), ob.Dy()
		drawDashedVLine(dst, w/3, 0, h, color.RGBA{255, 255, 255, 140}, color.RGBA{14, 22, 38, 120})
		drawDashedVLine(dst, w*2/3, 0, h, color.RGBA{255, 255, 255, 140}, color.RGBA{14, 22, 38, 120})
		drawDashedHLine(dst, h/2, 0, w, color.RGBA{255, 255, 255, 140}, color.RGBA{14, 22, 38, 120})
		for _, zz := range Zones {
			zr := ZoneRect(ob, zz, 0)
			// Subtle colored corner accent + crisp zone letter badge.
			drawZoneBadge(dst, image.Pt(zr.Min.X+8, zr.Min.Y+8), zz.Name, zz.Color, ink, scale)
		}
	}

	// 2. Collect boxes and place non-overlapping label badges in each zone's color.
	allBoxes := make([]image.Rectangle, len(marks))
	for i, m := range marks {
		allBoxes[i] = m.Rect.Sub(b.Min)
	}
	labels := make([]image.Rectangle, 0, len(marks))
	for i, m := range marks {
		rb := allBoxes[i]
		shade := image.NewUniform(m.Zone.Color)
		sz := image.Pt(len(m.Label)*7+4, 14).Mul(scale)
		lbl := placeLabel(rb, sz, ob, allBoxes, labels)
		labels = append(labels, lbl)
		outline(rb.Inset(-scale), inkUniform)
		outline(rb, shade)
	}
	for i, lbl := range labels {
		m := marks[i]
		tile := image.NewRGBA(image.Rectangle{Max: lbl.Size().Div(scale)})
		draw.Draw(tile, tile.Bounds(), image.NewUniform(m.Zone.Color), image.Point{}, draw.Src)
		d := font.Drawer{Dst: tile, Src: inkUniform, Face: basicfont.Face7x13, Dot: fixed.P(2, 11)}
		d.DrawString(m.Label)
		fill(lbl.Inset(-1), inkUniform)
		for y := lbl.Min.Y; y < lbl.Max.Y; y++ {
			for x := lbl.Min.X; x < lbl.Max.X; x++ {
				if x >= ob.Min.X && x < ob.Max.X && y >= ob.Min.Y && y < ob.Max.Y {
					dst.SetRGBA(x, y, tile.RGBAAt((x-lbl.Min.X)/scale, (y-lbl.Min.Y)/scale))
				}
			}
		}
	}
	return dst
}

func drawZoneBadge(dst *image.RGBA, origin image.Point, text string, bg, fg color.RGBA, scale int) {
	ob := dst.Bounds()
	mul := max(2, scale*2)
	tw := len(text)*7 + 8
	th := 16
	tile := image.NewRGBA(image.Rect(0, 0, tw, th))
	draw.Draw(tile, tile.Bounds(), image.NewUniform(bg), image.Point{}, draw.Src)
	d := font.Drawer{Dst: tile, Src: image.NewUniform(fg), Face: basicfont.Face7x13, Dot: fixed.P(4, 12)}
	d.DrawString(text)

	r := image.Rect(origin.X, origin.Y, origin.X+tw*mul, origin.Y+th*mul)
	// Outer dark border for clarity on both white and dark desktops.
	draw.Draw(dst, r.Inset(-2).Intersect(ob), image.NewUniform(fg), image.Point{}, draw.Src)
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			if x >= ob.Min.X && x < ob.Max.X && y >= ob.Min.Y && y < ob.Max.Y {
				c := tile.RGBAAt((x-r.Min.X)/mul, (y-r.Min.Y)/mul)
				// Slightly blend badge (88% opacity) so content underneath stays faintly readable.
				cur := dst.RGBAAt(x, y)
				dst.SetRGBA(x, y, blendRGBA(cur, c, 224))
			}
		}
	}
}

func drawDashedVLine(dst *image.RGBA, x, y0, y1 int, light, dark color.RGBA) {
	ob := dst.Bounds()
	for y := y0; y < y1; y++ {
		if (y/8)%2 != 0 {
			continue
		}
		if x >= ob.Min.X && x < ob.Max.X && y >= ob.Min.Y && y < ob.Max.Y {
			dst.SetRGBA(x, y, blendRGBA(dst.RGBAAt(x, y), light, light.A))
		}
		if x+1 >= ob.Min.X && x+1 < ob.Max.X && y >= ob.Min.Y && y < ob.Max.Y {
			dst.SetRGBA(x+1, y, blendRGBA(dst.RGBAAt(x+1, y), dark, dark.A))
		}
	}
}

func drawDashedHLine(dst *image.RGBA, y, x0, x1 int, light, dark color.RGBA) {
	ob := dst.Bounds()
	for x := x0; x < x1; x++ {
		if (x/8)%2 != 0 {
			continue
		}
		if x >= ob.Min.X && x < ob.Max.X && y >= ob.Min.Y && y < ob.Max.Y {
			dst.SetRGBA(x, y, blendRGBA(dst.RGBAAt(x, y), light, light.A))
		}
		if x >= ob.Min.X && x < ob.Max.X && y+1 >= ob.Min.Y && y+1 < ob.Max.Y {
			dst.SetRGBA(x, y+1, blendRGBA(dst.RGBAAt(x, y+1), dark, dark.A))
		}
	}
}

func blendRGBA(dst, src color.RGBA, alpha uint8) color.RGBA {
	a := uint32(alpha)
	inv := 255 - a
	return color.RGBA{
		R: uint8((uint32(src.R)*a + uint32(dst.R)*inv) / 255),
		G: uint8((uint32(src.G)*a + uint32(dst.G)*inv) / 255),
		B: uint8((uint32(src.B)*a + uint32(dst.B)*inv) / 255),
		A: 255,
	}
}

func placeLabel(b image.Rectangle, size image.Point, bounds image.Rectangle, boxes, labels []image.Rectangle) image.Rectangle {
	x, y := b.Min.X, b.Min.Y
	w, h := size.X, size.Y
	var best image.Rectangle
	cost := int(^uint(0) >> 1)
	for _, p := range []image.Point{
		{x - w, y}, {x, y - h}, {b.Max.X, y}, {x, b.Max.Y},
		{b.Max.X - w, y - h}, {b.Max.X - w, b.Max.Y}, {x, y}, {b.Max.X - w, y},
	} {
		r := image.Rectangle{Min: p, Max: p.Add(size)}
		r = r.Add(image.Pt(
			min(max(bounds.Min.X-r.Min.X, 0), bounds.Max.X-r.Max.X),
			min(max(bounds.Min.Y-r.Min.Y, 0), bounds.Max.Y-r.Max.Y),
		))
		n := 0
		for _, other := range boxes {
			n += rectArea(r.Intersect(other))
		}
		for _, other := range labels {
			n += rectArea(r.Inset(-1).Intersect(other)) * 30
		}
		if n < cost {
			best, cost = r, n
		}
		if n == 0 {
			break
		}
	}
	return best
}

func rectArea(r image.Rectangle) int {
	if r.Empty() {
		return 0
	}
	return r.Dx() * r.Dy()
}

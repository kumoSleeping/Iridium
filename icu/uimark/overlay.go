package uimark

import (
	"image"
	"image/color"
	"image/draw"
	"strconv"

	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"
)

// Overlay draws numbered landmarks on a copy. The input remains available
// for comparing occluded detail with the marked frame.
func Overlay(src image.Image, boxes []image.Rectangle) *image.RGBA {
	dst := image.NewRGBA(src.Bounds())
	draw.Draw(dst, dst.Bounds(), src, src.Bounds().Min, draw.Src)
	scale := sampleStep(dst.Bounds())
	ink := image.NewUniform(color.RGBA{14, 24, 45, 255})
	palette := []color.RGBA{{0, 236, 209, 255}, {255, 204, 63, 255}, {255, 117, 168, 255}, {131, 205, 255, 255}}
	fill := func(r image.Rectangle, c image.Image) { draw.Draw(dst, r, c, image.Point{}, draw.Src) }
	outline := func(r image.Rectangle, c image.Image) {
		x, y, u, v := r.Min.X, r.Min.Y, r.Max.X, r.Max.Y
		fill(image.Rect(x, y, u, y+scale), c)
		fill(image.Rect(x, v-scale, u, v), c)
		fill(image.Rect(x, y, x+scale, v), c)
		fill(image.Rect(u-scale, y, u, v), c)
	}
	var labels []image.Rectangle
	for i, b := range boxes {
		shade := image.NewUniform(palette[i%len(palette)])
		text := strconv.Itoa(i + 1)
		size := image.Pt(len(text)*7+4, 14)
		label := place(b, size.Mul(scale), dst.Bounds(), boxes, labels)
		labels = append(labels, label)
		outline(b.Inset(-scale), ink)
		outline(b, shade)
	}
	for i, label := range labels {
		text := strconv.Itoa(i + 1)
		tile := image.NewRGBA(image.Rectangle{Max: label.Size().Div(scale)})
		draw.Draw(tile, tile.Bounds(), image.NewUniform(palette[i%len(palette)]), image.Point{}, draw.Src)
		d := font.Drawer{Dst: tile, Src: ink, Face: basicfont.Face7x13, Dot: fixed.P(2, 11)}
		d.DrawString(text)
		fill(label.Inset(-1), ink)
		for y := label.Min.Y; y < label.Max.Y; y++ {
			for x := label.Min.X; x < label.Max.X; x++ {
				dst.SetRGBA(x, y, tile.RGBAAt((x-label.Min.X)/scale, (y-label.Min.Y)/scale))
			}
		}
	}
	return dst
}

func place(b image.Rectangle, size image.Point, bounds image.Rectangle, boxes, labels []image.Rectangle) image.Rectangle {
	x, y := b.Min.X, b.Min.Y
	w, h := size.X, size.Y
	var best image.Rectangle
	cost := int(^uint(0) >> 1)
	for _, p := range []image.Point{
		{x - w, y}, {x, y - h}, {b.Max.X, y}, {x, b.Max.Y}, {b.Max.X - w, y - h}, {b.Max.X - w, b.Max.Y}, {x, y}, {b.Max.X - w, y},
	} {
		r := image.Rectangle{Min: p, Max: p.Add(size)}
		r = r.Add(image.Pt(min(max(bounds.Min.X-r.Min.X, 0), bounds.Max.X-r.Max.X), min(max(bounds.Min.Y-r.Min.Y, 0), bounds.Max.Y-r.Max.Y)))
		n := 0
		for _, other := range boxes {
			n += area(r.Intersect(other))
		}
		for _, other := range labels {
			n += area(r.Inset(-1).Intersect(other)) * 30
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

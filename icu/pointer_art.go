package icu

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
)

const (
	// pointerSizePt is the logical display size of the virtual pointer in points.
	pointerSizePt = 32.0
	// pointerArtScale is the pixels to a point of the art as a file: crisp on Retina.
	pointerArtScale = 4
	// pointerHotX and pointerHotY locate the gem's tip inside the art, from its top left.
	pointerHotX = 4.0
	pointerHotY = 2.0

	// gemCell is the side of one of the gem's pixels, in points.
	gemCell = 1.5
	// gemTilt turns the gem about its tip to point up and left, its left edge upright, as a mouse arrow does.
	gemTilt = 28 * math.Pi / 180
)

// gem is the pointer: a pixel-art gem, drawn upright here, its tip at the top.
// A letter is a color of gemColors, a dot is see-through.
var gem = [...]string{
	".......a.......",
	"......abc......",
	"......adc......",
	".....ebfgh.....",
	".....edffh.....",
	"....ijbfkgl....",
	"....idbfkml....",
	"...ijbnfokgp...",
	"...idbnfokmp...",
	"..qjrnnfoosgt..",
	"..qdrnnfoosmt..",
	".qjrnnufvoosgw.",
	".qdrnnufvoosmw.",
	"xdrnnnufvooosmy",
	"xxdzzznffAAAsyy",
	".BBjdzzfAAsgBB.",
	"...BBzdffgBB...",
	"...CDzzfzzeC...",
	".....CDBDC.....",
	"......DzD......",
}

var gemColors = map[byte]uint32{
	'a': 0x5D82DB,
	'b': 0x0723CD,
	'c': 0x7495E2,
	'd': 0x4D88EC,
	'e': 0x3660CD,
	'f': 0x96B1F4,
	'g': 0x6AC4EB,
	'h': 0x6686D8,
	'i': 0x132CCC,
	'j': 0x4D5EC4,
	'k': 0x2641EA,
	'l': 0x4C7FF5,
	'm': 0xDCFEE6,
	'n': 0x4D5AB8,
	'o': 0x7E8CDF,
	'p': 0x3B6CE2,
	'q': 0x02159A,
	'r': 0x2536B8,
	's': 0x5467E0,
	't': 0x1E55D6,
	'u': 0x577CCC,
	'v': 0x4D65FD,
	'w': 0x0D3BB4,
	'x': 0x021079,
	'y': 0x022FA3,
	'z': 0x0E3AA3,
	'A': 0xAEB5EB,
	'B': 0x433580,
	'C': 0x32287E,
	'D': 0x3B47A8,
}

func artClamp(v, lo, hi float64) float64 { return min(max(v, lo), hi) }

func artSmoothstep(e0, e1, x float64) float64 {
	t := artClamp((x-e0)/(e1-e0), 0, 1)
	return t * t * (3 - 2*t)
}

// gemAt is the gem's color at a point of the canvas.
func gemAt(x, y float64) (hex uint32, ok bool) {
	sin, cos := math.Sincos(gemTilt)
	dx, dy := (x-pointerHotX)/gemCell, (y-pointerHotY)/gemCell
	col := int(math.Floor(dx*cos - dy*sin + float64(len(gem[0]))/2))
	row := int(math.Floor(dx*sin + dy*cos))
	if row < 0 || row >= len(gem) || col < 0 || col >= len(gem[0]) {
		return 0, false
	}
	hex, ok = gemColors[gem[row][col]]
	return hex, ok
}

// tinted is a color of the gem in c: its shades run from dark through c to white as the gem's
// own do.
func tinted(hex, c uint32) uint32 {
	light := func(v uint32) float64 {
		return (0.3*float64(v>>16&0xff) + 0.59*float64(v>>8&0xff) + 0.11*float64(v&0xff)) / 255
	}
	const middle = 0.42
	l := light(hex)
	shade := func(v uint32) uint32 {
		x := float64(v & 0xff)
		if l < middle {
			x *= 0.3 + 0.7*l/middle
		} else {
			x += (255 - x) * (l - middle) / (1 - middle)
		}
		return uint32(math.Round(x))
	}
	return shade(c>>16)<<16 | shade(c>>8)<<8 | shade(c)
}

// pointerArt draws c's pointer, in straight color, px pixels to a point: the gem at k of its
// size, its tip kept in place, and the name below it. The picture's size does not depend on k.
func pointerArt(c Cursor, px, k float64) *image.RGBA {
	side := int(math.Round(pointerSizePt * px))
	label := pointerLabel(c, px)
	at := image.Pt(int(math.Round(labelX*px)), int(math.Round(labelY*px)))
	all := image.Rect(0, 0, side, side)
	if label != nil {
		all = all.Union(label.Rect.Add(at))
	}
	img := image.NewRGBA(all)
	const ss = 8
	step := 1 / px / ss
	for y := range side {
		for x := range side {
			var r, g, b, n uint32
			for i := range ss * ss {
				cx, cy := (float64(x*ss+i%ss)+0.5)*step, (float64(y*ss+i/ss)+0.5)*step
				hex, ok := gemAt(pointerHotX+(cx-pointerHotX)/k, pointerHotY+(cy-pointerHotY)/k)
				if !ok {
					continue
				}
				if c.Color != 0 {
					hex = tinted(hex, c.Color)
				}
				r += hex >> 16 & 0xff
				g += hex >> 8 & 0xff
				b += hex & 0xff
				n++
			}
			if n > 0 {
				img.SetRGBA(x, y, color.RGBA{uint8((r + n/2) / n), uint8((g + n/2) / n), uint8((b + n/2) / n), uint8(n * 255 / (ss * ss))})
			}
		}
	}
	if label != nil {
		for y := range label.Rect.Dy() {
			copy(img.Pix[img.PixOffset(at.X, at.Y+y):], label.Pix[y*label.Stride:(y+1)*label.Stride])
		}
	}
	return img
}

// pointerPNG is pointerArt as a file, crisp on Retina.
func pointerPNG(c Cursor, k float64) []byte {
	var buf bytes.Buffer
	if png.Encode(&buf, pointerArt(c, pointerArtScale, k)) != nil {
		return nil
	}
	return buf.Bytes()
}

// pointerBGRA is art, which keeps straight color, premultiplied as window systems want it.
func pointerBGRA(art *image.RGBA, alpha float64) []byte {
	out := make([]byte, len(art.Pix))
	for i := 0; i < len(out); i += 4 {
		a := float64(art.Pix[i+3]) * artClamp(alpha, 0, 1)
		out[i], out[i+1], out[i+2], out[i+3] = byte(float64(art.Pix[i+2])*a/255), byte(float64(art.Pix[i+1])*a/255), byte(float64(art.Pix[i])*a/255), byte(a)
	}
	return out
}

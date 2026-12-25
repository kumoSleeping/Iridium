package icu

import (
	"image"
	"image/color"
	"math"
	"os"
	"strings"
	"sync"

	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
)

// The name beside a pointer, on a pill of its color at the gem's lower right, in points.
const (
	labelX, labelY = 17, 27
	labelH         = 17
	labelPad       = 6
	labelText      = 11
	labelMax       = 130 // of the words
)

var labelFonts struct {
	sync.Mutex
	open  map[string]*sfnt.Font // by file; nil: not to be read
	files []string              // in the order tried
}

// labelFont is the first of the system's fonts with r; nil: none.
func labelFont(r rune) *sfnt.Font {
	l := &labelFonts
	if l.open == nil {
		l.open = map[string]*sfnt.Font{}
	}
	var buf sfnt.Buffer
	has := func(f *sfnt.Font) bool {
		if f == nil {
			return false
		}
		i, err := f.GlyphIndex(&buf, r)
		return err == nil && i != 0
	}
	for _, file := range l.files {
		if f := l.open[file]; has(f) {
			return f
		}
	}
	for _, file := range labelFontFiles(r) {
		if _, tried := l.open[file]; tried {
			continue
		}
		f := openFont(file)
		l.open[file] = f
		l.files = append(l.files, file)
		if has(f) {
			return f
		}
	}
	return nil
}

// openFont reads glyphs from the file as they are needed: one with Chinese is tens of MB.
func openFont(file string) *sfnt.Font {
	f, err := os.Open(file)
	if err != nil {
		return nil
	}
	c, err := sfnt.ParseCollectionReaderAt(f)
	if err != nil {
		f.Close()
		return nil
	}
	first, err := c.Font(0)
	if err != nil {
		f.Close()
		return nil
	}
	return first
}

type labelGlyph struct {
	face    font.Face
	r       rune
	advance fixed.Int26_6
}

// pointerLabel draws the name, px pixels to a point; nil: no name, or no font for it.
func pointerLabel(c Cursor, px float64) *image.RGBA {
	labelFonts.Lock()
	defer labelFonts.Unlock()
	faces := map[*sfnt.Font]font.Face{}
	defer func() {
		for _, f := range faces {
			f.Close()
		}
	}()
	glyph := func(r rune) (labelGlyph, bool) {
		f := labelFont(r)
		if f == nil {
			return labelGlyph{}, false
		}
		if faces[f] == nil {
			face, err := opentype.NewFace(f, &opentype.FaceOptions{Size: labelText * px, DPI: 72})
			if err != nil {
				return labelGlyph{}, false
			}
			faces[f] = face
		}
		a, ok := faces[f].GlyphAdvance(r)
		return labelGlyph{faces[f], r, a}, ok
	}
	var line []labelGlyph
	var wide fixed.Int26_6
	for _, r := range strings.TrimSpace(c.Name) {
		g, ok := glyph(r)
		if !ok || len(line) == 0 && r == ' ' {
			continue
		}
		if wide+g.advance > fixed.I(int(labelMax*px)) {
			if dots, ok := glyph('…'); ok {
				line, wide = append(line, dots), wide+dots.advance
			}
			break
		}
		line, wide = append(line, g), wide+g.advance
	}
	if len(line) == 0 {
		return nil
	}
	hex := c.Color
	if hex == 0 {
		hex = gemColors['j']
	}
	ground := color.RGBA{uint8(hex >> 16), uint8(hex >> 8), uint8(hex), 255}
	ink := color.RGBA{255, 255, 255, 255}
	if 299*int(ground.R)+587*int(ground.G)+114*int(ground.B) > 165*1000 {
		ink = color.RGBA{17, 17, 17, 255}
	}
	h := labelH * px
	w := math.Ceil(float64(wide)/64 + 2*labelPad*px)
	img := image.NewRGBA(image.Rect(0, 0, int(w), int(math.Round(h))))
	r := h / 2
	for y := range img.Rect.Dy() {
		for x := range img.Rect.Dx() {
			cx, cy := float64(x)+0.5, float64(y)+0.5
			out := math.Hypot(cx-min(max(cx, r), w-r), cy-r) - r // how far outside the pill
			if a := min(max(0.5-out, 0), 1); a > 0 {
				ground.A = uint8(math.Round(255 * a))
				img.SetRGBA(x, y, ground)
			}
		}
	}
	// Capitals stand in the middle of the pill.
	dot := fixed.Point26_6{X: fixed.Int26_6(labelPad * px * 64), Y: fixed.Int26_6((h/2 + 0.36*labelText*px) * 64)}
	for _, g := range line {
		if to, mask, from, _, ok := g.face.Glyph(dot, g.r); ok {
			for y := to.Min.Y; y < to.Max.Y; y++ {
				for x := to.Min.X; x < to.Max.X; x++ {
					if !(image.Point{X: x, Y: y}).In(img.Rect) {
						continue
					}
					_, _, _, a := mask.At(from.X+x-to.Min.X, from.Y+y-to.Min.Y).RGBA()
					c := img.RGBAAt(x, y)
					mix := func(under, over uint8) uint8 {
						return uint8((uint32(under)*(0xffff-a) + uint32(over)*a) / 0xffff)
					}
					img.SetRGBA(x, y, color.RGBA{mix(c.R, ink.R), mix(c.G, ink.G), mix(c.B, ink.B), c.A})
				}
			}
		}
		dot.X += g.advance
	}
	return img
}

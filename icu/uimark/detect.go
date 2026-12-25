// Package uimark finds visual landmarks in screenshots without OCR or a model.
package uimark

import (
	"cmp"
	"image"
	"image/draw"
	"slices"
)

// Detect returns up to limit landmarks in image coordinates. A mark's number
// is its index plus one. Callers must use the table from the same frame.
func Detect(src image.Image, limit int) []image.Rectangle {
	b := src.Bounds()
	if limit <= 0 || b.Empty() {
		return nil
	}
	// Sample high-DPI screenshots in roughly logical pixels. The last
	// partial cell is clipped when converting back to source coordinates.
	step := sampleStep(b)
	edges := gradient(src, step)
	inSrc := func(r image.Rectangle) image.Rectangle {
		return image.Rectangle{Min: r.Min.Mul(step), Max: r.Max.Mul(step)}.Add(b.Min).Intersect(b)
	}
	framed := edges.frames()
	// An outline as strong as its caption would join all within it into one.
	parts := slices.DeleteFunc(edges.components(), func(p part) bool {
		if slices.ContainsFunc(framed, func(f candidate) bool {
			return p.Dx() > 40 && abs(p.Min.X-f.Min.X) <= 6 && abs(p.Max.X-f.Max.X) <= 6 && abs(p.Min.Y-f.Min.Y) <= 6 && abs(p.Max.Y-f.Max.Y) <= 6
		}) {
			return true
		}
		if p.Dx() <= 80 || p.Dy() < 24 || p.peaks > 5*(p.Dx()+p.Dy()) || !edges.flat(p.Inset(-2), 8) && !edges.flat(p.Inset(-5), 8) {
			return false
		}
		framed = append(framed, candidate{p.Rectangle, 60})
		return true
	})
	links := inline(parts, func(r image.Rectangle) bool { return tinted(src, inSrc(r)) })
	texts := group(parts, edges)
	in := innards{frames: rects(framed), texts: rects(texts), tinted: func(r image.Rectangle) bool { return tinted(src, inSrc(r)) }}
	boxes := append(framed, compactRows(texts, in, edges)...)
	slices.SortStableFunc(boxes, func(a, b candidate) int { return cmp.Compare(b.score, a.score) })
	marks := make([]image.Rectangle, 0, len(boxes))
	for _, c := range boxes {
		near := marks
		if edges.checkbox(c.Rectangle) {
			// One in a framed row is a target apart from the row.
			near = slices.DeleteFunc(slices.Clone(marks), func(o image.Rectangle) bool { return area(o) > 4*area(c.Rectangle) })
		}
		if !duplicate(near, c.Rectangle) {
			marks = append(marks, c.Rectangle)
		}
	}
	marks = in.open(marks, edges)
	for _, l := range links {
		// In a line of words, those of a link; one all link has its mark.
		if in := slices.IndexFunc(marks, func(o image.Rectangle) bool { return l.In(o.Inset(-2)) }); in >= 0 && l.Dx()*4 < marks[in].Dx()*3 && marks[in].Dy() <= 34 &&
			!slices.ContainsFunc(marks, func(o image.Rectangle) bool { return o != marks[in] && o.Overlaps(l) }) {
			marks = append(marks, l)
		}
	}
	out := make([]image.Rectangle, 0, min(limit, len(marks)))
	for _, r := range marks[:min(limit, len(marks))] {
		out = append(out, inSrc(r))
	}
	// Stable numbering by horizontal bands avoids jumping between columns
	// for icons and text on the same baseline.
	row := func(r image.Rectangle) int { return (r.Min.Y + r.Dy()/2 - b.Min.Y) / (14 * step) }
	slices.SortStableFunc(out, func(a, b image.Rectangle) int {
		return cmp.Or(cmp.Compare(row(a), row(b)), cmp.Compare(a.Min.X, b.Min.X), cmp.Compare(a.Min.Y, b.Min.Y))
	})
	return out
}

func sampleStep(b image.Rectangle) int {
	const maxSide = 1920
	return max(1, (max(b.Dx(), b.Dy())+maxSide-1)/maxSide)
}

type mask struct {
	pix    []byte
	stride int
}

const (
	quiet      byte = 0
	horizontal byte = 1
	vertical   byte = 2
	strong     byte = 4
)

// Use the largest channel transition so e.g. equal-luminance colored
// controls remain visible. A one-pixel clear rim simplifies the flood fill.
func gradient(src image.Image, step int) mask {
	b := src.Bounds()
	var pix []byte
	var stride int
	switch m := src.(type) {
	case *image.RGBA:
		pix, stride = m.Pix, m.Stride
	case *image.NRGBA:
		if m.Opaque() {
			pix, stride = m.Pix, m.Stride
		}
	}
	if pix == nil {
		dst := image.NewRGBA(b)
		draw.Draw(dst, b, src, b.Min, draw.Src)
		pix, stride = dst.Pix, dst.Stride
	}
	w, h := (b.Dx()+step-1)/step, (b.Dy()+step-1)/step
	m := mask{make([]byte, (w+2)*(h+2)), w + 2}
	prev := make([][3]byte, w)
	for y := 0; y < h; y++ {
		row := pix[y*step*stride:]
		dst := m.pix[(y+1)*m.stride+1:]
		var left [3]byte
		for x := 0; x < w; x++ {
			i := x * step * 4
			p := [3]byte(row[i : i+3])
			if step > 1 && x*step+1 < b.Dx() && y*step+1 < b.Dy() {
				// Average a 2x2 patch to keep fine strokes between samples.
				a := [4]byte(row[i : i+4])
				b := [4]byte(row[i+4 : i+8])
				c := [4]byte(row[i+stride : i+stride+4])
				d := [4]byte(row[i+stride+4 : i+stride+8])
				if a != b || a != c || a != d {
					for k := range p {
						p[k] = byte((int(a[k]) + int(b[k]) + int(c[k]) + int(d[k]) + 2) / 4)
					}
				}
			}
			if x > 0 && y > 0 && left == p && prev[x] == p {
				continue
			}
			dx, dy := 0, 0
			if x > 0 {
				dx = diff(p, left)
			}
			if y > 0 {
				dy = diff(p, prev[x])
			}
			prev[x], left = p, p
			var edge byte
			if dx >= 5 {
				edge |= vertical
			}
			if dy >= 5 {
				edge |= horizontal
			}
			if max(dx, dy) >= 24 {
				edge |= strong
			}
			dst[x] = edge
		}
	}
	return m
}

func diff(a, b [3]byte) int {
	r, g, bv := int(a[0])-int(b[0]), int(a[1])-int(b[1]), int(a[2])-int(b[2])
	return max(r, -r, g, -g, bv, -bv)
}

type part struct {
	image.Rectangle
	peaks int
}

// Eight-connected flood fill on strong edges. Clear the bit on enqueue,
// leaving the two direction bits available for background checks.
func (m mask) components() []part {
	var parts []part
	s := m.stride
	todo := make([]int, 0, 256)
	for i, v := range m.pix {
		if v&strong == 0 {
			continue
		}
		x, y := i%s, i/s
		l, t, r, b := x, y, x, y
		peaks := 0
		m.pix[i] &^= strong
		todo = append(todo, i)
		for len(todo) > 0 {
			j := todo[len(todo)-1]
			todo = todo[:len(todo)-1]
			peaks++
			x, y = j%s, j/s
			l, t, r, b = min(l, x), min(t, y), max(r, x), max(b, y)
			for _, k := range [8]int{j - s - 1, j - s, j - s + 1, j - 1, j + 1, j + s - 1, j + s, j + s + 1} {
				if m.pix[k]&strong != 0 {
					m.pix[k] &^= strong
					todo = append(todo, k)
				}
			}
		}
		rect := image.Rect(l-1, t-1, r, b)
		w, h := rect.Dx(), rect.Dy()
		if h < 2 || w < 2 || h > 88 || w > 45*h || h > 8*w || w*h < 6 {
			continue
		}
		if peaks < 3 || (w >= 20 && h < 5) || (w > 30 && h > 24 && peaks*10 < w*h && !m.flat(rect.Inset(-2), 8) && !m.flat(rect.Inset(-5), 8)) {
			continue
		}
		parts = append(parts, part{rect, peaks})
	}
	return parts
}

// A ring of flat color distinguishes glyphs and icons on UI surfaces
// from isolated edges in the middle of a photograph.
func (m mask) flat(r image.Rectangle, tenths int) bool {
	return m.ringMatch(r, tenths, func(v byte) bool { return v == quiet })
}

// noStrong checks whether a perimeter ring has no strong edges, allowing smooth
// color/gloss gradients inside game or elevated UI buttons while rejecting textured photos.
func (m mask) noStrong(r image.Rectangle, tenths int) bool {
	return m.ringMatch(r, tenths, func(v byte) bool { return v&strong == 0 })
}

func (m mask) ringMatch(r image.Rectangle, tenths int, ok func(byte) bool) bool {
	w, h := m.stride-2, len(m.pix)/m.stride-2
	r = r.Intersect(image.Rect(0, 0, w, h))
	count, total := 0, 0
	sample := func(x, y int) {
		total++
		if ok(m.pix[(y+1)*m.stride+x+1]) {
			count++
		}
	}
	for x := r.Min.X; x < r.Max.X; x++ {
		sample(x, r.Min.Y)
		sample(x, r.Max.Y-1)
	}
	for y := r.Min.Y; y < r.Max.Y; y++ {
		sample(r.Min.X, y)
		sample(r.Max.X-1, y)
	}
	return total > 0 && count*10 >= total*tenths
}

// checkbox reports whether r is a small square with straight edges on its four sides.
func (m mask) checkbox(r image.Rectangle) bool {
	w, h := r.Dx(), r.Dy()
	if min(w, h) < 12 || max(w, h) > 26 || abs(w-h) > 2 || !r.In(image.Rect(2, 2, m.stride-4, len(m.pix)/m.stride-4)) {
		return false
	}
	side := func(at, dir int, bit byte) bool {
		for d := range 4 {
			n := 0
			for i := 3; i < min(w, h)-3; i++ {
				x, y := at+dir*d, r.Min.Y+i
				if bit == horizontal {
					x, y = r.Min.X+i, at+dir*d
				}
				if m.pix[(y+1)*m.stride+x+1]&bit != 0 {
					n++
				}
			}
			if n*5 >= (min(w, h)-6)*4 {
				return true
			}
		}
		return false
	}
	return side(r.Min.X, 1, vertical) && side(r.Max.X-1, -1, vertical) && side(r.Min.Y, 1, horizontal) && side(r.Max.Y-1, -1, horizontal)
}

type candidate struct {
	image.Rectangle
	score int
}

// Join close strokes on a common baseline. Only recent components
// within the maximum horizontal gap can extend a group.
const maxGap = 6

func group(parts []part, m mask) []candidate {
	slices.SortStableFunc(parts, func(a, b part) int { return cmp.Compare(a.Min.X, b.Min.X) })
	var boxes []candidate
	var active []part
	emit := func(p part) {
		w, h := p.Dx(), p.Dy()
		if w < 6 || h < 5 || p.peaks < w+h || !m.fits(p.Rectangle) {
			return
		}
		// Sparse edges need cleaner surroundings than text or icons.
		quiet := 6
		if h > 20 && p.peaks*10 < w*h {
			quiet = 8
		}
		if !m.flat(p.Inset(-2), quiet) && !m.flat(p.Inset(-5), 8) {
			return
		}
		score := min(w, 24) + min(h, 24)*2
		if w < 2*h && w >= h/2 && h >= 10 {
			score += 20
		}
		if h <= 9 && w > 35 || w > 230 {
			score -= 12
		}
		boxes = append(boxes, candidate{p.Inset(-1), score})
	}
	for _, p := range parts {
		kept := active[:0]
		for _, q := range active {
			if q.Max.X+maxGap < p.Min.X {
				emit(q)
				continue
			}
			if adjacent(p.Rectangle, q.Rectangle) {
				p.Rectangle = p.Union(q.Rectangle)
				p.peaks += q.peaks
			} else {
				kept = append(kept, q)
			}
		}
		active = append(kept, p)
	}
	for _, p := range active {
		emit(p)
	}
	return boxes
}

// Keep compact thumbnails, but reject large panels before suppression
// so that they cannot hide their children.
func (m mask) fits(r image.Rectangle) bool {
	w, h := r.Dx(), r.Dy()
	if h > 88 {
		return w <= 2*h && w*h*8 <= len(m.pix)
	}
	if h >= 68 && w > max(300, m.stride/3) {
		return false
	}
	return w <= max(300, m.stride*2/3)
}

func adjacent(a, b image.Rectangle) bool {
	dx := max(a.Min.X, b.Min.X) - min(a.Max.X, b.Max.X)
	dy := max(a.Min.Y, b.Min.Y) - min(a.Max.Y, b.Max.Y)
	h := min(a.Dy(), b.Dy())
	if dx < 0 && (-dy*2 >= h || dy <= 3 && h <= 5) {
		return true
	}
	if max(a.Dy(), b.Dy()) > max(19, 2*h) && dx > 1 {
		return false
	}
	// Separate neighboring toolbar icons, even when as close as two words.
	square := func(r image.Rectangle) bool { return abs(r.Dx()-r.Dy())*4 <= r.Dy() }
	if h >= 10 && dx >= 4 && square(a) && square(b) {
		return false
	}
	if h > 25 && dx >= 3 || dx > 0 && max(a.Dy(), b.Dy()) > 30 {
		return false
	}
	return -dy*2 >= h && dx <= min(maxGap, max(4, (h+2)*2/3))
}

func area(r image.Rectangle) int { return r.Dx() * r.Dy() }

func duplicate(boxes []image.Rectangle, r image.Rectangle) bool {
	ar := area(r)
	rmid := r.Min.Y + r.Dy()/2
	for _, b := range boxes {
		overlap := area(b.Intersect(r))
		if overlap == 0 {
			continue
		}
		ab := area(b)
		small, large := min(ar, ab), max(ar, ab)
		if overlap*5 >= small*4 {
			return true
		}
		// Suppress double-stacked badges on the same compact sidebar/list line.
		if max(r.Dy(), b.Dy()) <= 28 && abs(rmid-(b.Min.Y+b.Dy()/2)) <= 5 && large <= small*5 && overlap*4 >= small*3 {
			return true
		}
	}
	return false
}

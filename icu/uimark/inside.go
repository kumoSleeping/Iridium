package uimark

import (
	"cmp"
	"image"
	"image/color"
	"slices"
)

// innards tells what the marks chosen first hide: they suppress all within them.
type innards struct {
	frames, texts []image.Rectangle // everything found, on the sampled grid
	tinted        func(image.Rectangle) bool
}

func rects(cs []candidate) []image.Rectangle {
	out := make([]image.Rectangle, len(cs))
	for i, c := range cs {
		out[i] = c.Rectangle
	}
	return out
}

// open adds to the marks what each of them holds, in place of one that only holds it.
func (in innards) open(marks []image.Rectangle, m mask) []image.Rectangle {
	var out, held []image.Rectangle
	for _, r := range marks {
		kids, panel := in.of(r, m)
		held = append(held, kids...)
		if !panel {
			out = append(out, r)
		}
	}
	for _, k := range held {
		near := slices.DeleteFunc(slices.Clone(out), func(o image.Rectangle) bool { return k.In(o.Inset(-2)) && o.Dx()*4 > k.Dx()*5 })
		if !duplicate(near, k) {
			out = append(out, k)
		}
	}
	return out
}

// of is what a framed area, or a row joined from its cells, holds to act on apart from
// itself. A button's caption, a field's words and its arrow are none. panel: the area is
// only where they lie (a menu, a card of rows), not something to press.
func (in innards) of(r image.Rectangle, m mask) (kids []image.Rectangle, panel bool) {
	// Of a table's rows, one right under another, the row is
	// the mark, and so are its links and icons.
	var alike []int // their tops: an outline is found several times over
	for _, f := range in.frames {
		dy := abs(f.Min.Y - r.Min.Y)
		if abs(f.Min.X-r.Min.X) <= 4 && abs(f.Max.X-r.Max.X) <= 4 && abs(f.Dy()-r.Dy()) <= 6 && dy >= r.Dy()/2 && dy*5 <= r.Dy()*11 &&
			!slices.ContainsFunc(alike, func(y int) bool { return abs(y-f.Min.Y) < r.Dy()/2 }) {
			alike = append(alike, f.Min.Y)
		}
	}
	isRow := len(alike) >= 2 || !slices.Contains(in.frames, r)
	var framed []image.Rectangle
	for _, f := range in.frames {
		if f.In(r) && f.Dx()*5 < r.Dx()*4 && !slices.ContainsFunc(framed, func(o image.Rectangle) bool { return o.Overlaps(f) }) {
			framed = append(framed, f)
		}
	}
	kids = slices.Clone(framed)
	for _, t := range in.texts {
		if t.In(r.Inset(-2)) && !slices.ContainsFunc(framed, t.Overlaps) {
			kids = append(kids, t)
		}
	}
	mid := func(k image.Rectangle) int { return k.Min.Y + k.Dy()/2 }
	slices.SortStableFunc(kids, func(a, b image.Rectangle) int { return cmp.Compare(mid(a), mid(b)) })
	var lines [][]image.Rectangle
	for _, k := range kids {
		if n := len(lines); n > 0 && mid(k)-mid(lines[n-1][0]) <= 8 {
			lines[n-1] = append(lines[n-1], k)
		} else {
			lines = append(lines, []image.Rectangle{k})
		}
	}
	kids = kids[:0]
	for i, l := range lines {
		slices.SortStableFunc(l, func(a, b image.Rectangle) int { return cmp.Compare(a.Min.X, b.Min.X) })
		lines[i] = captioned(l, framed)
		kids = append(kids, lines[i]...)
	}
	if n := len(lines); n > 1 {
		// Two lines close together are one item: a title, and what is said of it.
		pitch := (mid(lines[n-1][0]) - mid(lines[0][0])) / (n - 1)
		if pitch >= 34 || n > 2 && pitch >= 20 {
			return kids, true
		}
		if slices.ContainsFunc(lines, func(l []image.Rectangle) bool { return len(l) > 3 }) {
			return kids, false // a bar, something of it a little lower
		}
		isRow = true
	}
	if isRow {
		if len(lines) == 1 && len(kids) > 2 {
			return in.cells(kids, framed, m), true
		}
		return slices.DeleteFunc(kids, func(k image.Rectangle) bool { return !slices.Contains(framed, k) && !in.pressed(k) }), false
	}
	switch len(kids) {
	case 0:
		return nil, false
	case 1:
		if slices.Contains(framed, kids[0]) && kids[0].Dx()*2 < r.Dx() {
			return kids, false
		}
		return nil, false
	case 2:
		// Words and an icon at one end: a button's, or a field's arrow.
		if min(kids[0].Dx(), kids[1].Dx()) <= 26 {
			return nil, false
		}
	}
	return kids, false
}

// cells are those of a table's row that have a mark: the first with words, a checkbox before
// it, and what looks like something to press.
func (in innards) cells(row, framed []image.Rectangle, m mask) (out []image.Rectangle) {
	named := false
	for _, c := range row {
		box := m.checkbox(c)
		if box || !named || slices.Contains(framed, c) || in.pressed(c) {
			out = append(out, c)
		}
		named = named || !box
	}
	return out
}

// pressed reports whether r, in a row, looks like something to press: an icon or a link.
func (in innards) pressed(r image.Rectangle) bool {
	w, h := r.Dx(), r.Dy()
	return min(w, h) >= 12 && max(w, h) <= 28 && w*10 <= h*16 || in.tinted(r)
}

// inline finds the words of a color in lines of others, as links are in a text.
func inline(parts []part, tinted func(image.Rectangle) bool) []image.Rectangle {
	var out []image.Rectangle
	for _, p := range slices.SortedFunc(slices.Values(parts), func(a, b part) int { return cmp.Compare(a.Min.X, b.Min.X) }) {
		if p.Dy() > 24 || p.Dx() > 80 || !tinted(p.Rectangle) {
			continue
		}
		i := slices.IndexFunc(out, func(o image.Rectangle) bool {
			return p.Min.X-o.Max.X <= 6 && min(o.Max.Y, p.Max.Y)-max(o.Min.Y, p.Min.Y) >= min(o.Dy(), p.Dy())/2 && o.Union(p.Rectangle).Dy() <= 26
		})
		if i < 0 {
			out = append(out, p.Rectangle)
		} else {
			out[i] = out[i].Union(p.Rectangle)
		}
	}
	return slices.DeleteFunc(out, func(o image.Rectangle) bool { return o.Dx() < 14 || o.Dy() < 6 })
}

// captioned joins an icon with the words right after it.
func captioned(line, framed []image.Rectangle) []image.Rectangle {
	out := line[:0:0]
	for _, k := range line {
		if n := len(out); n > 0 && !slices.Contains(framed, k) && !slices.Contains(framed, out[n-1]) {
			p := out[n-1]
			if p.Dx() <= 26 && k.Dx() > 26 && k.Min.X-p.Max.X <= 14 {
				out[n-1] = p.Union(k)
				continue
			}
		}
		out = append(out, k)
	}
	return out
}

// tinted reports whether the words in r are of a color, as a link's are among a table's grey.
func tinted(src image.Image, r image.Rectangle) bool {
	at := func(x, y int) [3]byte {
		switch m := src.(type) {
		case *image.RGBA:
			return [3]byte(m.Pix[m.PixOffset(x, y):])
		case *image.NRGBA:
			return [3]byte(m.Pix[m.PixOffset(x, y):])
		}
		c := color.RGBAModel.Convert(src.At(x, y)).(color.RGBA)
		return [3]byte{c.R, c.G, c.B}
	}
	r = r.Inset(-2).Intersect(src.Bounds()) // its corner is of what is behind the words
	if r.Empty() {
		return false
	}
	// Their mean color, the strongest strokes counting most: the fringes of smoothed grey
	// letters cancel out.
	bg, sum, ink := at(r.Min.X, r.Min.Y), [3]int{}, 0
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			c := at(x, y)
			if d := diff(c, bg); d >= 40 {
				ink += d
				for i := range sum {
					sum[i] += int(c[i]) * d
				}
			}
		}
	}
	return ink > 0 && max(sum[0], sum[1], sum[2])-min(sum[0], sum[1], sum[2]) >= 60*ink
}

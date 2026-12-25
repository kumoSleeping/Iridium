package webm

import (
	"image"
)

// encoder writes VP8 frames (RFC 6386) for pictures of a screen, most of which stays as it was
// from one to the next. Of a key frame all is coded, of the others only the 16x16 blocks that
// changed, each from its neighbours in the frame; the rest is "as before", which is all but free.
// It searches no motion and leaves the loop filter off.
type encoder struct {
	w, h     int // of the picture
	mw, mh   int // in blocks
	src, rec yuv // the last picture as it came, and as a player has it
	before   bool
	q        quant
	inter    []bool // by block: as before in this frame
}

type yuv struct {
	y, u, v []uint8 // of whole blocks
}

func newEncoder(w, h int) *encoder {
	mw, mh := (w+15)/16, (h+15)/16
	e := &encoder{w: w, h: h, mw: mw, mh: mh, inter: make([]bool, mw*mh)}
	e.src, e.rec = e.plane(), e.plane()
	return e
}

func (e *encoder) plane() yuv {
	n := e.mw * e.mh * 64
	return yuv{make([]uint8, 4*n), make([]uint8, n), make([]uint8, n)}
}

// quant are the steps of one quality: of the first (DC) coefficient and the others.
type quant struct {
	index     int
	y, y2, uv [2]int32
}

func quantAt(i int) quant {
	dc, ac := dcQuant[i], acQuant[i]
	return quant{i, [2]int32{dc, ac}, [2]int32{2 * dc, max(8, ac*155/100)}, [2]int32{min(dc, 132), ac}}
}

// encode codes img at quality index q, 0 (best) to 127. changed: how much of the picture did, 0
// to 1; at 0 there is no frame. A frame is a key frame when asked for, the first, or when most changed.
func (e *encoder) encode(img *image.RGBA, q int, key bool) (frame []byte, isKey bool, changed float64) {
	now := e.plane()
	e.convert(img, now)
	n := 0
	for i := range e.inter {
		e.inter[i] = e.before && e.same(now, i%e.mw, i/e.mw)
		if !e.inter[i] {
			n++
		}
	}
	changed = float64(n) / float64(len(e.inter))
	e.src = now
	if n == 0 && e.before {
		return nil, false, 0
	}
	if key = key || !e.before || changed > 0.7; key {
		clear(e.inter)
		n = len(e.inter)
	}
	e.before = true
	e.q = quantAt(q)

	var head, body boolWriter
	head.init()
	body.init()
	if key {
		head.bits(0, 2) // color space, clamping
	}
	head.bits(0, 1)         // segments
	head.bits(0, 1+6+3)     // loop filter: none
	head.bits(0, 1)         // its adjustments
	head.bits(0, 2)         // one partition of tokens
	head.bits(uint32(q), 7) // quality
	head.bits(0, 5)         // the same for all kinds of blocks
	if !key {
		head.bits(0, 2+2+2+2) // the golden and the alternate frame stay; their signs
	}
	head.bits(1, 1) // probabilities stay
	if !key {
		head.bits(1, 1) // the next frame follows this one
	}
	for i := range tokenProbUpdate {
		for j := range tokenProbUpdate[i] {
			for k := range tokenProbUpdate[i][j] {
				for _, p := range tokenProbUpdate[i][j][k] {
					head.bit(p, false)
				}
			}
		}
	}
	coded := uint8(min(max(255*n/len(e.inter), 1), 255))
	head.bits(1, 1) // blocks may be without tokens
	head.bits(uint32(coded), 8)
	if !key {
		head.bits(uint32(max(coded, 1)), 8) // coded in the frame, not as before
		head.bits(255, 8)                   // as in the last frame
		head.bits(128, 8)
		head.bits(0, 2) // the modes' probabilities
		for _, ps := range mvProbUpdate {
			for _, p := range ps {
				head.bit(p, false)
			}
		}
	}

	above := make([][9]uint8, e.mw) // whether the blocks above had tokens: Y 4, U 2, V 2, Y2
	for my := range e.mh {
		var left [9]uint8
		for mx := range e.mw {
			i := my*e.mw + mx
			if e.inter[i] {
				head.bit(coded, true) // no tokens
				head.bit(coded, true)
				head.bit(255, false)
				head.bit(e.stillProb(mx, my), false) // motion: none
				above[mx], left = [9]uint8{}, [9]uint8{}
				continue
			}
			b := e.block(mx, my)
			head.bit(coded, b.empty())
			if !key {
				head.bit(coded, false)
			}
			b.modes(&head, key)
			if b.empty() {
				above[mx], left = [9]uint8{}, [9]uint8{}
			} else {
				b.tokens(&body, &above[mx], &left)
			}
		}
	}
	first, second := head.flush(), body.flush()
	tag := uint32(len(first))<<5 | 1<<4 // shown
	if !key {
		tag |= 1
	}
	frame = append(frame, byte(tag), byte(tag>>8), byte(tag>>16))
	if key {
		frame = append(frame, 0x9d, 0x01, 0x2a, byte(e.w), byte(e.w>>8), byte(e.h), byte(e.h>>8))
	}
	return append(append(frame, first...), second...), key, changed
}

// stillProb is the probability of a motion other than none, by how many neighbours have none.
func (e *encoder) stillProb(mx, my int) uint8 {
	n := 0
	at := func(x, y, weight int) {
		if x >= 0 && y >= 0 && e.inter[y*e.mw+x] {
			n += weight
		}
	}
	at(mx, my-1, 2)
	at(mx-1, my, 2)
	at(mx-1, my-1, 1)
	return [6]uint8{7, 14, 135, 60, 159, 234}[n]
}

// convert is img in the video's colors (BT.601), its edges carried on to whole blocks.
func (e *encoder) convert(img *image.RGBA, to yuv) {
	at := func(x, y int) (r, g, b int32) {
		p := img.Pix[min(y, e.h-1)*img.Stride+min(x, e.w-1)*4:]
		return int32(p[0]), int32(p[1]), int32(p[2])
	}
	stride := 16 * e.mw
	for y := 0; y < 16*e.mh; y += 2 {
		for x := 0; x < stride; x += 2 {
			var r, g, b int32
			for i := range 4 {
				r1, g1, b1 := at(x+i&1, y+i>>1)
				to.y[(y+i>>1)*stride+x+i&1] = uint8((16829*r1 + 33039*g1 + 6416*b1 + 1<<15 + 16<<16) >> 16)
				r, g, b = r+r1, g+g1, b+b1
			}
			i := y/2*stride/2 + x/2
			to.u[i] = uint8((-9714*r - 19070*g + 28784*b + 1<<17 + 128<<18) >> 18)
			to.v[i] = uint8((28784*r - 24103*g - 4681*b + 1<<17 + 128<<18) >> 18)
		}
	}
}

func (e *encoder) same(now yuv, mx, my int) bool {
	rows := func(a, b []uint8, side int) bool {
		stride := side * e.mw
		for y := range side {
			i := (my*side+y)*stride + mx*side
			if string(a[i:i+side]) != string(b[i:i+side]) {
				return false
			}
		}
		return true
	}
	return rows(e.src.y, now.y, 16) && rows(e.src.u, now.u, 8) && rows(e.src.v, now.v, 8)
}

// The ways a block is foretold from what is above and left of it.
const (
	dcPred = iota
	vPred
	hPred
	tmPred
)

// coded is a 16x16 block as it goes into the frame: levels in the order of the zigzag.
type coded struct {
	yMode, uvMode int
	y2            [16]int32
	y             [16][16]int32 // from the second on
	uv            [8][16]int32
	any           bool
}

func (c *coded) empty() bool { return !c.any }

// block codes one and draws it into rec as a player will.
func (e *encoder) block(mx, my int) *coded {
	c := &coded{}
	var pred [256]uint8
	stride := 16 * e.mw
	c.yMode = predict(e.src.y, e.rec.y, stride, mx, my, 16, pred[:])
	var res [16][16]int32
	var dc [16]int32
	src := e.src.y[(my*stride+mx)*16:]
	for b := range 16 {
		x, y := b%4*4, b/4*4
		res[b] = fdct(src[y*stride+x:], stride, pred[y*16+x:], 16)
		dc[b] = res[b][0]
	}
	y2 := fwht(dc)
	c.y2 = c.quantize(&y2, e.q.y2, 0)
	for b := range 16 {
		c.y[b] = c.quantize(&res[b], e.q.y, 1)
	}
	dc = iwht(y2)
	rec := e.rec.y[(my*stride+mx)*16:]
	for b := range 16 {
		x, y := b%4*4, b/4*4
		res[b][0] = dc[b]
		idct(&res[b], pred[y*16+x:], 16, rec[y*stride+x:], stride)
	}

	stride /= 2
	var predUV [2][64]uint8
	c.uvMode = predictUV(e, mx, my, &predUV)
	for p, planes := range [2][2][]uint8{{e.src.u, e.rec.u}, {e.src.v, e.rec.v}} {
		at := (my*stride + mx) * 8
		for b := range 4 {
			x, y := b%2*4, b/2*4
			r := fdct(planes[0][at+y*stride+x:], stride, predUV[p][y*8+x:], 8)
			c.uv[p*4+b] = c.quantize(&r, e.q.uv, 0)
			idct(&r, predUV[p][y*8+x:], 8, planes[1][at+y*stride+x:], stride)
		}
	}
	return c
}

var zigzag = [16]int{0, 1, 4, 8, 5, 2, 3, 6, 9, 12, 13, 10, 7, 11, 14, 15}

// quantize rounds the coefficients to steps of q, leaving in them what a player gets back.
func (c *coded) quantize(co *[16]int32, q [2]int32, from int) (levels [16]int32) {
	for i := from; i < 16; i++ {
		at := zigzag[i]
		step := q[min(i, 1)]
		v := co[at]
		l := min((max(v, -v)+step*3/8)/step, 2047)
		if v < 0 {
			l = -l
		}
		levels[i], co[at] = l, l*step
		c.any = c.any || l != 0
	}
	return levels
}

// edges are the pixels above and left of a block of rec and the corner, as a player takes them
// at the picture's edge.
func edges(rec []uint8, stride, mx, my, side int) (top, left [16]uint8, corner uint8) {
	at := (my*stride + mx) * side
	for i := range side {
		top[i], left[i] = 127, 129
		if my > 0 {
			top[i] = rec[at-stride+i]
		}
		if mx > 0 {
			left[i] = rec[at+i*stride-1]
		}
	}
	switch {
	case my == 0:
		corner = 127
	case mx == 0:
		corner = 129
	default:
		corner = rec[at-stride-1]
	}
	return top, left, corner
}

func foretell(mode int, rec []uint8, stride, mx, my, side int, to []uint8) {
	top, left, corner := edges(rec, stride, mx, my, side)
	dc, n := 0, 0
	for i := range side {
		if my > 0 {
			dc += int(top[i])
			n++
		}
		if mx > 0 {
			dc += int(left[i])
			n++
		}
	}
	if n == 0 {
		dc = 128
	} else {
		dc = (dc + n/2) / n
	}
	for y := range side {
		row := to[y*side : (y+1)*side]
		for x := range row {
			switch mode {
			case dcPred:
				row[x] = uint8(dc)
			case vPred:
				row[x] = top[x]
			case hPred:
				row[x] = left[y]
			case tmPred:
				row[x] = clip(int32(left[y]) + int32(top[x]) - int32(corner))
			}
		}
	}
}

func distance(src []uint8, stride int, pred []uint8, side int) (d int) {
	for y := range side {
		a, b := src[y*stride:y*stride+side], pred[y*side:(y+1)*side]
		for x := range a {
			v := int(a[x]) - int(b[x])
			d += max(v, -v)
		}
	}
	return d
}

// predict puts the nearest of the ways into to.
func predict(src, rec []uint8, stride, mx, my, side int, to []uint8) (best int) {
	var try [256]uint8
	least := -1
	for mode := range 4 {
		foretell(mode, rec, stride, mx, my, side, try[:])
		if d := distance(src[(my*stride+mx)*side:], stride, try[:], side); least < 0 || d < least {
			best, least = mode, d
			copy(to, try[:side*side])
		}
	}
	return best
}

func predictUV(e *encoder, mx, my int, to *[2][64]uint8) (best int) {
	stride := 8 * e.mw
	at := (my*stride + mx) * 8
	least := -1
	for mode := range 4 {
		var try [2][64]uint8
		foretell(mode, e.rec.u, stride, mx, my, 8, try[0][:])
		foretell(mode, e.rec.v, stride, mx, my, 8, try[1][:])
		if d := distance(e.src.u[at:], stride, try[0][:], 8) + distance(e.src.v[at:], stride, try[1][:], 8); least < 0 || d < least {
			best, least, *to = mode, d, try
		}
	}
	return best
}

func clip(v int32) uint8 { return uint8(min(max(v, 0), 255)) }

func bit(on bool) int32 {
	if on {
		return 1
	}
	return 0
}

// fdct and fwht are libvpx's transforms, idct and iwht the ones the format prescribes.
func fdct(src []uint8, stride int, pred []uint8, pstride int) (o [16]int32) {
	var t [16]int32
	for y := range 4 {
		var d [4]int32
		for x := range d {
			d[x] = int32(src[y*stride+x]) - int32(pred[y*pstride+x])
		}
		a, b, c, e := (d[0]+d[3])*8, (d[1]+d[2])*8, (d[1]-d[2])*8, (d[0]-d[3])*8
		t[y*4], t[y*4+2] = a+b, a-b
		t[y*4+1] = (c*2217 + e*5352 + 14500) >> 12
		t[y*4+3] = (e*2217 - c*5352 + 7500) >> 12
	}
	for x := range 4 {
		a, b, c, e := t[x]+t[12+x], t[4+x]+t[8+x], t[4+x]-t[8+x], t[x]-t[12+x]
		o[x], o[8+x] = (a+b+7)>>4, (a-b+7)>>4
		o[4+x] = (c*2217+e*5352+12000)>>16 + bit(e != 0)
		o[12+x] = (e*2217 - c*5352 + 51000) >> 16
	}
	return o
}

func fwht(in [16]int32) (o [16]int32) {
	var t [16]int32
	for y := range 4 {
		d := in[y*4 : y*4+4]
		a, b, c, e := (d[0]+d[2])*4, (d[0]-d[2])*4, (d[1]-d[3])*4, (d[1]+d[3])*4
		t[y*4], t[y*4+1], t[y*4+2], t[y*4+3] = a+e+bit(a != 0), b+c, b-c, a-e
	}
	for x := range 4 {
		a, b, c, e := t[x]+t[8+x], t[x]-t[8+x], t[4+x]-t[12+x], t[4+x]+t[12+x]
		for i, v := range [4]int32{a + e, b + c, b - c, a - e} {
			o[i*4+x] = (v + bit(v < 0) + 3) >> 3
		}
	}
	return o
}

func iwht(in [16]int32) (o [16]int32) {
	var t [16]int32
	for x := range 4 {
		a, b, c, d := in[x]+in[12+x], in[4+x]+in[8+x], in[4+x]-in[8+x], in[x]-in[12+x]
		t[x], t[4+x], t[8+x], t[12+x] = a+b, c+d, a-b, d-c
	}
	for y := range 4 {
		r := t[y*4 : y*4+4]
		a, b, c, d := r[0]+r[3], r[1]+r[2], r[1]-r[2], r[0]-r[3]
		o[y*4], o[y*4+1], o[y*4+2], o[y*4+3] = (a+b+3)>>3, (c+d+3)>>3, (a-b+3)>>3, (d-c+3)>>3
	}
	return o
}

func idct(co *[16]int32, pred []uint8, pstride int, to []uint8, stride int) {
	turn := func(a, b, c, d int32) (int32, int32, int32, int32) {
		p, q := a+c, a-c
		r := (b*35468)>>16 - (d + (d*20091)>>16)
		s := b + (b*20091)>>16 + (d*35468)>>16
		return p + s, q + r, q - r, p - s
	}
	var t [16]int32
	for x := range 4 {
		t[x], t[4+x], t[8+x], t[12+x] = turn(co[x], co[4+x], co[8+x], co[12+x])
	}
	for y := range 4 {
		a, b, c, d := turn(t[y*4], t[y*4+1], t[y*4+2], t[y*4+3])
		for x, v := range [4]int32{a, b, c, d} {
			to[y*stride+x] = clip(int32(pred[y*pstride+x]) + (v+4)>>3)
		}
	}
}

// modes writes how the block is foretold.
func (c *coded) modes(w *boolWriter, key bool) {
	uv := [3]uint8{162, 101, 204}
	if key {
		uv = [3]uint8{142, 114, 183}
		w.bit(145, true)
		w.bit(156, c.yMode >= hPred)
		if c.yMode >= hPred {
			w.bit(128, c.yMode == tmPred)
		} else {
			w.bit(163, c.yMode == vPred)
		}
	} else {
		w.bit(112, c.yMode != dcPred)
		if c.yMode != dcPred {
			w.bit(86, c.yMode == tmPred)
			if c.yMode == tmPred {
				w.bit(37, false)
			} else {
				w.bit(140, c.yMode == hPred)
			}
		}
	}
	for mode := range 3 {
		w.bit(uv[mode], c.uvMode != mode)
		if c.uvMode == mode {
			break
		}
	}
}

func (c *coded) tokens(w *boolWriter, above, left *[9]uint8) {
	put := func(kind, from int, levels *[16]int32, a, l *uint8) {
		some := tokens(w, &tokenProb[kind], from, int(*a+*l), levels)
		*a, *l = some, some
	}
	put(1, 0, &c.y2, &above[8], &left[8])
	for b := range 16 {
		put(0, 1, &c.y[b], &above[b%4], &left[b/4])
	}
	for b := range 8 {
		p := 4 + b/4*2
		put(2, 0, &c.uv[b], &above[p+b%2], &left[p+b/2%2])
	}
}

var bands = [17]int{0, 1, 2, 3, 6, 4, 5, 6, 6, 6, 6, 6, 6, 6, 6, 7, 0}

// The larger levels: from which, and the probabilities of the bits that say how far above it.
var large = [6]struct {
	from  int32
	extra []uint8
}{
	{5, []uint8{159}},
	{7, []uint8{165, 145}},
	{11, []uint8{173, 148, 140}},
	{19, []uint8{176, 155, 140, 135}},
	{35, []uint8{180, 157, 141, 134, 130}},
	{67, []uint8{254, 254, 243, 230, 196, 177, 153, 140, 133, 130, 129}},
}

func tokens(w *boolWriter, probs *[8][3][11]uint8, from, ctx int, levels *[16]int32) (some uint8) {
	last := 15
	for last >= from && levels[last] == 0 {
		last--
	}
	p := &probs[bands[from]][ctx]
	if last < from {
		w.bit(p[0], false)
		return 0
	}
	w.bit(p[0], true)
	for i := from; ; {
		v := levels[i]
		i++
		if v == 0 {
			w.bit(p[1], false)
			p = &probs[bands[i]][0]
			continue
		}
		w.bit(p[1], true)
		l := max(v, -v)
		w.bit(p[2], l > 1)
		next := &probs[bands[i]][1]
		if l > 1 {
			next = &probs[bands[i]][2]
			w.bit(p[3], l > 4)
			if l <= 4 {
				if w.bit(p[4], l > 2); l > 2 {
					w.bit(p[5], l == 4)
				}
			} else {
				n := 5
				for l < large[n].from {
					n--
				}
				if w.bit(p[6], n > 1); n < 2 {
					w.bit(p[7], n == 1)
				} else {
					w.bit(p[8], n > 3)
					w.bit(p[9+bit(n > 3)], n%2 == 1)
				}
				for j, e := range large[n].extra {
					w.bit(e, (l-large[n].from)>>(len(large[n].extra)-1-j)&1 != 0)
				}
			}
		}
		w.bit(128, v < 0)
		if i == 16 {
			return 1
		}
		p = next
		w.bit(p[0], i <= last)
		if i > last {
			return 1
		}
	}
}

// boolWriter is the format's arithmetic coder.
type boolWriter struct {
	out         []byte
	low, spread uint32
	left        int
}

func (w *boolWriter) init() { w.spread, w.left = 255, 24 }

func (w *boolWriter) carry() {
	i := len(w.out) - 1
	for ; w.out[i] == 255; i-- {
		w.out[i] = 0
	}
	w.out[i]++
}

// bit writes one that is not set with a probability of p in 256.
func (w *boolWriter) bit(p uint8, set bool) {
	split := 1 + (w.spread-1)*uint32(p)>>8
	if set {
		w.low += split
		w.spread -= split
	} else {
		w.spread = split
	}
	for w.spread < 128 {
		w.spread <<= 1
		if w.low&(1<<31) != 0 {
			w.carry()
		}
		w.low <<= 1
		if w.left--; w.left == 0 {
			w.out = append(w.out, byte(w.low>>24))
			w.low &= 1<<24 - 1
			w.left = 8
		}
	}
}

// bits writes the low n bits of v, the highest first.
func (w *boolWriter) bits(v uint32, n int) {
	for n--; n >= 0; n-- {
		w.bit(128, v>>n&1 != 0)
	}
}

func (w *boolWriter) flush() []byte {
	if w.low&(1<<(32-w.left)) != 0 {
		w.carry()
	}
	v := w.low << (w.left & 7)
	for range w.left >> 3 {
		v <<= 8
	}
	return append(w.out, byte(v>>24), byte(v>>16), byte(v>>8), byte(v))
}

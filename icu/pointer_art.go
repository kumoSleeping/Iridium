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
	// pointerArtPx is the backing pixel size (4x Retina resolution for crisp edges).
	pointerArtPx = 128
	// pointerHotX and pointerHotY locate the pointing tip inside the logical 32x32 canvas.
	pointerHotX = 4.0
	pointerHotY = 3.4
)

type artVec2 struct{ x, y float64 }

func (a artVec2) add(b artVec2) artVec2 { return artVec2{a.x + b.x, a.y + b.y} }
func (a artVec2) sub(b artVec2) artVec2 { return artVec2{a.x - b.x, a.y - b.y} }
func (a artVec2) mul(s float64) artVec2 { return artVec2{a.x * s, a.y * s} }
func (a artVec2) dot(b artVec2) float64 { return a.x*b.x + a.y*b.y }
func (a artVec2) len() float64          { return math.Hypot(a.x, a.y) }

type artRGBA struct{ r, g, b, a float64 }

func artClamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func artMix(a, b, t float64) float64 { return a + (b-a)*t }

func artSmoothstep(e0, e1, x float64) float64 {
	t := artClamp((x-e0)/(e1-e0), 0, 1)
	return t * t * (3 - 2*t)
}

func artHex(hex uint32, a float64) artRGBA {
	return artRGBA{
		r: float64((hex>>16)&0xff) / 255.0,
		g: float64((hex>>8)&0xff) / 255.0,
		b: float64(hex&0xff) / 255.0,
		a: a,
	}
}

func artMixColor(c1, c2 artRGBA, t float64) artRGBA {
	t = artClamp(t, 0, 1)
	return artRGBA{
		r: artMix(c1.r, c2.r, t),
		g: artMix(c1.g, c2.g, t),
		b: artMix(c1.b, c2.b, t),
		a: artMix(c1.a, c2.a, t),
	}
}

func artOver(dst, src artRGBA) artRGBA {
	outA := src.a + dst.a*(1-src.a)
	if outA <= 1e-6 {
		return artRGBA{}
	}
	return artRGBA{
		r: (src.r*src.a + dst.r*dst.a*(1-src.a)) / outA,
		g: (src.g*src.a + dst.g*dst.a*(1-src.a)) / outA,
		b: (src.b*src.a + dst.b*dst.a*(1-src.a)) / outA,
		a: outA,
	}
}

func artSDPolygon(p artVec2, v []artVec2) float64 {
	n := len(v)
	d := p.sub(v[0]).dot(p.sub(v[0]))
	s := 1.0
	for i, j := 0, n-1; i < n; j, i = i, i+1 {
		e := v[j].sub(v[i])
		w := p.sub(v[i])
		b := w.sub(e.mul(artClamp(w.dot(e)/e.dot(e), 0, 1)))
		if bd := b.dot(b); bd < d {
			d = bd
		}
		c1 := p.y >= v[i].y
		c2 := p.y < v[j].y
		c3 := e.x*w.y > e.y*w.x
		if (c1 && c2 && c3) || (!c1 && !c2 && !c3) {
			s = -s
		}
	}
	return s * math.Sqrt(d)
}

func artSDEllipse(p, c artVec2, rx, ry, angle float64) float64 {
	d := p.sub(c)
	ca, sa := math.Cos(-angle), math.Sin(-angle)
	q := artVec2{d.x*ca - d.y*sa, d.x*sa + d.y*ca}
	nx, ny := q.x/rx, q.y/ry
	k0 := math.Hypot(nx, ny)
	if k0 < 1e-6 {
		return -math.Min(rx, ry)
	}
	k1 := math.Hypot(nx/rx, ny/ry)
	return k0 * (k0 - 1.0) / k1
}

func artSDArcSmile(p, c artVec2, r, angle, halfSweep float64) float64 {
	d := p.sub(c)
	ca, sa := math.Cos(-angle), math.Sin(-angle)
	q := artVec2{d.x*ca - d.y*sa, d.x*sa + d.y*ca}
	a := math.Atan2(q.x, q.y)
	if math.Abs(a) <= halfSweep {
		return math.Abs(q.len() - r)
	}
	end := artVec2{r * math.Sin(halfSweep), r * math.Cos(halfSweep)}
	q.x = math.Abs(q.x)
	return q.sub(end).len()
}

func artEvalCubic(p0, p1, p2, p3 artVec2, t float64) artVec2 {
	u := 1 - t
	return p0.mul(u * u * u).
		add(p1.mul(3 * u * u * t)).
		add(p2.mul(3 * u * t * t)).
		add(p3.mul(t * t * t))
}

func buildPointerBodyPoly() []artVec2 {
	tip := artVec2{5.5, 4.9}
	rightWing := artVec2{22.4, 15.6}
	notch := artVec2{14.2, 18.0}
	leftWing := artVec2{8.4, 24.4}

	segs := [][4]artVec2{
		{tip, {11.0, 6.8}, {18.6, 11.4}, rightWing},
		{rightWing, {23.2, 16.4}, {18.4, 17.6}, notch},
		{notch, {11.8, 18.8}, {10.4, 23.2}, leftWing},
		{leftWing, {7.4, 25.0}, {5.4, 14.0}, tip},
	}
	const steps = 20
	pts := make([]artVec2, 0, len(segs)*steps)
	for _, s := range segs {
		for i := 0; i < steps; i++ {
			pts = append(pts, artEvalCubic(s[0], s[1], s[2], s[3], float64(i)/float64(steps)))
		}
	}
	return pts
}

func buildSparkleUnitPoly() []artVec2 {
	const k = 0.22
	var q [10]artVec2
	for i := 0; i < 10; i++ {
		t := float64(i) / 9.0
		u := 1 - t
		q[i] = artVec2{
			x: 2*u*t*k + t*t,
			y: u*u + 2*u*t*k,
		}
	}
	full := make([]artVec2, 0, 36)
	for i := 0; i < 9; i++ {
		full = append(full, artVec2{q[i].x, -q[i].y})
	}
	for i := 0; i < 9; i++ {
		full = append(full, artVec2{q[9-i].x, q[9-i].y})
	}
	for i := 0; i < 9; i++ {
		full = append(full, artVec2{-q[i].x, q[i].y})
	}
	for i := 0; i < 9; i++ {
		full = append(full, artVec2{-q[9-i].x, -q[9-i].y})
	}
	return full
}

// renderPointerImage draws the cute sakura-pink virtual pointer with a white
// sticker border, glossy highlight, kawaii smile, and floating butter-gold sparkles.
func renderPointerImage(pxSize int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, pxSize, pxSize))
	bodyPoly := buildPointerBodyPoly()
	sparklePoly := buildSparkleUnitPoly()
	sdSparkle := func(p, c artVec2, r float64) float64 {
		q := artVec2{math.Abs(p.x-c.x) / r, math.Abs(p.y-c.y) / r}
		return (artSDPolygon(q, sparklePoly) - 0.05) * r
	}

	scale := pointerSizePt / float64(pxSize)
	aa := scale * 0.85

	white := artHex(0xFFFFFF, 1)
	roseBorder := artHex(0xD9457E, 1)
	pinkTop := artHex(0xFFD6E5, 1)
	pinkMid := artHex(0xFF8EB6, 1)
	pinkBot := artHex(0xF55E96, 1)
	innerGlow := artHex(0xFFF0F6, 1)
	eyeCol := artHex(0x4A1D35, 1)
	blushCol := artHex(0xFF4D88, 0.65)
	starTop := artHex(0xFFF5A8, 1)
	starBot := artHex(0xFFC83D, 1)
	starStroke := artHex(0xDE8E14, 1)

	const faceAngle = 0.16
	faceCenter := artVec2{12.1, 14.3}
	ca, sa := math.Cos(faceAngle), math.Sin(faceAngle)
	toFace := func(lx, ly float64) artVec2 {
		return artVec2{
			x: faceCenter.x + lx*ca - ly*sa,
			y: faceCenter.y + lx*sa + ly*ca,
		}
	}

	leftEye := toFace(-2.25, -0.30)
	rightEye := toFace(2.25, -0.30)
	leftCatch := toFace(-2.55, -0.78)
	rightCatch := toFace(1.95, -0.78)
	leftBlush := toFace(-3.45, 1.05)
	rightBlush := toFace(3.45, 1.05)
	smileCenter := toFace(0.0, 0.20)

	stars := [2]struct {
		c artVec2
		r float64
	}{
		{artVec2{24.6, 23.8}, 3.45},
		{artVec2{18.4, 26.8}, 1.95},
	}

	const ss = 3
	invSS2 := 1.0 / float64(ss*ss)

	for py := 0; py < pxSize; py++ {
		for px := 0; px < pxSize; px++ {
			var accR, accG, accB, accA float64
			for sy := 0; sy < ss; sy++ {
				for sx := 0; sx < ss; sx++ {
					p := artVec2{
						x: (float64(px) + (float64(sx)+0.5)/float64(ss)) * scale,
						y: (float64(py) + (float64(sy)+0.5)/float64(ss)) * scale,
					}
					dBody := artSDPolygon(p, bodyPoly) - 1.05
					dStar1 := sdSparkle(p, stars[0].c, stars[0].r)
					dStar2 := sdSparkle(p, stars[1].c, stars[1].r)

					var col artRGBA

					// White sticker outer border for crisp contrast on light and dark windows.
					dSticker := math.Min(dBody-2.15, math.Min(dStar1-1.15, dStar2-0.90))
					if a := artSmoothstep(aa, -aa, dSticker); a > 0 {
						col = artOver(col, artRGBA{white.r, white.g, white.b, a})
					}

					// Berry-rose inner outline.
					if a := artSmoothstep(aa, -aa, dBody-0.80); a > 0 {
						col = artOver(col, artRGBA{roseBorder.r, roseBorder.g, roseBorder.b, a})
					}

					// Glossy sakura-pink pointer body with kawaii face.
					if a := artSmoothstep(aa, -aa, dBody); a > 0 {
						t := artClamp(((p.x-4.5)*0.60+(p.y-4.0)*0.80)/20.0, 0, 1)
						var fill artRGBA
						if t < 0.45 {
							fill = artMixColor(pinkTop, pinkMid, t/0.45)
						} else {
							fill = artMixColor(pinkMid, pinkBot, (t-0.45)/0.55)
						}
						fill = artMixColor(fill, innerGlow, artSmoothstep(-2.2, -0.25, dBody)*0.18)

						// Jelly specular highlight along the upper-left curve.
						if ha := artSmoothstep(0.65, -0.65, artSDEllipse(p, artVec2{8.2, 8.8}, 1.05, 3.1, -0.34)); ha > 0 {
							fill = artOver(fill, artRGBA{1, 1, 1, 0.56 * ha})
						}
						if ha := artSmoothstep(0.45, -0.45, p.sub(artVec2{7.0, 5.9}).len()-0.62); ha > 0 {
							fill = artOver(fill, artRGBA{1, 1, 1, 0.68 * ha})
						}

						// Rosy blush cheeks.
						dBlush := math.Min(
							artSDEllipse(p, leftBlush, 1.45, 0.88, faceAngle),
							artSDEllipse(p, rightBlush, 1.45, 0.88, faceAngle),
						)
						if ba := artSmoothstep(0.65, -0.5, dBlush); ba > 0 {
							fill = artOver(fill, artRGBA{blushCol.r, blushCol.g, blushCol.b, blushCol.a * ba})
						}

						// Eyes and catchlights.
						dEye := math.Min(
							artSDEllipse(p, leftEye, 0.96, 1.16, faceAngle),
							artSDEllipse(p, rightEye, 0.96, 1.16, faceAngle),
						)
						if ea := artSmoothstep(aa, -aa, dEye); ea > 0 {
							fill = artOver(fill, artRGBA{eyeCol.r, eyeCol.g, eyeCol.b, ea})
						}
						dCatch := math.Min(p.sub(leftCatch).len()-0.37, p.sub(rightCatch).len()-0.37)
						if ca := artSmoothstep(aa*0.8, -aa*0.8, dCatch); ca > 0 {
							fill = artOver(fill, artRGBA{1, 1, 1, 0.96 * ca})
						}

						// Small curved smile.
						if sma := artSmoothstep(aa, -aa, artSDArcSmile(p, smileCenter, 1.18, faceAngle, 0.95)-0.35); sma > 0 {
							fill = artOver(fill, artRGBA{eyeCol.r, eyeCol.g, eyeCol.b, sma})
						}

						fill.a = a
						col = artOver(col, fill)
					}

					// Floating butter-gold sparkles.
					dStars := [2]float64{dStar1, dStar2}
					for i, st := range stars {
						d := dStars[i]
						if a := artSmoothstep(aa, -aa, d-0.52); a > 0 {
							col = artOver(col, artRGBA{starStroke.r, starStroke.g, starStroke.b, a})
						}
						if a := artSmoothstep(aa, -aa, d); a > 0 {
							t := artClamp((p.y-(st.c.y-st.r))/(2*st.r), 0, 1)
							sc := artMixColor(starTop, starBot, t)
							sc.a = a
							col = artOver(col, sc)
						}
					}

					accR += col.r * col.a
					accG += col.g * col.a
					accB += col.b * col.a
					accA += col.a
				}
			}
			a := accA * invSS2
			if a > 1e-6 {
				img.SetRGBA(px, py, color.RGBA{
					R: uint8(math.Round(artClamp(accR*invSS2/a, 0, 1) * 255)),
					G: uint8(math.Round(artClamp(accG*invSS2/a, 0, 1) * 255)),
					B: uint8(math.Round(artClamp(accB*invSS2/a, 0, 1) * 255)),
					A: uint8(math.Round(artClamp(a, 0, 1) * 255)),
				})
			}
		}
	}
	return img
}

// renderPointerPNG encodes the virtual pointer artwork as a 4x PNG.
func renderPointerPNG() ([]byte, error) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, renderPointerImage(pointerArtPx)); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

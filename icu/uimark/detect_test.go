package uimark

import (
	"image"
	"image/color"
	"image/draw"
	"math/rand/v2"
	"slices"
	"testing"
)

func paint(m *image.RGBA, r image.Rectangle, c color.Color) {
	draw.Draw(m, r, image.NewUniform(c), image.Point{}, draw.Src)
}

func TestControls(t *testing.T) {
	m := image.NewRGBA(image.Rect(0, 0, 480, 210))
	paint(m, m.Bounds(), color.White)
	// A faint empty field with one side lost in compression.
	field := image.Rect(22, 22, 317, 51)
	paint(m, field, color.Gray{243})
	paint(m, field.Inset(1), color.White)
	paint(m, image.Rect(22, 23, 23, 50), color.White)
	// Neighbors only four pixels apart, with bright captions.
	for _, x := range []int{22, 94} {
		button := image.Rect(x, 75, x+68, 109)
		paint(m, button, color.RGBA{25, 80, 180, 255})
		for i := range 4 {
			paint(m, image.Rect(x+16+9*i, 87, x+21+9*i, 97), color.White)
		}
	}
	// Several strokes without a frame form one text region.
	for x := 32; x < 102; x += 10 {
		paint(m, image.Rect(x, 140, x+6, 151), color.Black)
	}
	got := Detect(m, 32)
	if len(got) != 4 {
		t.Fatalf("want a field, two buttons and one line, got %v", got)
	}
	for i, want := range []image.Point{{169, 36}, {56, 92}, {128, 92}, {65, 145}} {
		c := got[i].Min.Add(got[i].Size().Div(2))
		if abs(c.X-want.X) > 3 || abs(c.Y-want.Y) > 3 {
			t.Errorf("mark %d at %v, want near %v", i+1, c, want)
		}
	}
	if !slices.Equal(Detect(m, 3), got[:3]) {
		t.Error("budget should keep framed controls before text")
	}
	if !slices.Equal(got, Detect(m, 32)) {
		t.Error("unstable numbering")
	}
}

func TestColorSubimage(t *testing.T) {
	// These two colors have almost identical luminance. Sampling should
	// preserve the original bounds and stride, even with an odd high-DPI crop.
	m := image.NewRGBA(image.Rect(-97, 0, 2300, 340))
	crop := m.SubImage(image.Rect(-17, 35, 2072, 262)).(*image.RGBA)
	paint(crop, crop.Bounds(), color.RGBA{255, 0, 0, 255})
	button := image.Rect(1835, 85, 2057, 157)
	paint(crop, button, color.RGBA{0, 130, 0, 255})
	before := slices.Clone(m.Pix)
	marks := Detect(crop, 20)
	if len(marks) != 1 || !marks[0].In(crop.Bounds()) || !button.Inset(4).In(marks[0]) || !marks[0].In(button.Inset(-5)) {
		t.Fatalf("wrong coordinates %v", marks)
	}
	marked := Overlay(crop, marks)
	if !slices.Equal(before, m.Pix) || marked.Bounds() != crop.Bounds() || marked.At(marks[0].Min.X, marks[0].Min.Y) == crop.At(marks[0].Min.X, marks[0].Min.Y) {
		t.Error("expected separate marked image in source coordinates")
	}
}

func TestTextureAndBlank(t *testing.T) {
	m := image.NewRGBA(image.Rect(0, 0, 400, 240))
	paint(m, m.Bounds(), color.White)
	if marks := Detect(m, 120); len(marks) != 0 {
		t.Fatal(marks)
	}
	rng := rand.New(rand.NewPCG(1, 2))
	for y := 20; y < 210; y++ {
		for x := 15; x < 270; x++ {
			c := rng.Uint32()
			m.SetRGBA(x, y, color.RGBA{uint8(c), uint8(c >> 8), uint8(c >> 16), 255})
		}
	}
	paint(m, image.Rect(280, 98, 376, 140), color.Black)
	marks := Detect(m, 120)
	if len(marks) != 1 || !image.Pt(325, 119).In(marks[0]) {
		t.Fatalf("texture fragmented into %v", marks)
	}
}

func TestTable(t *testing.T) {
	m := image.NewRGBA(image.Rect(0, 0, 490, 250))
	paint(m, m.Bounds(), color.White)
	for _, y := range []int{48, 72, 96, 120} {
		for x := 32; x <= 368; x += 84 {
			for j := range 4 {
				i := x + j*8
				paint(m, image.Rect(i, y, i+4, y+10), color.Black)
			}
		}
	}
	marks := Detect(m, 120)
	if len(marks) != 4 {
		t.Fatalf("want four table rows, got %v", marks)
	}
	for i, r := range marks {
		if !image.Pt(202, 53+24*i).In(r) || r.Dx() < 350 {
			t.Errorf("incomplete row %v", r)
		}
	}
}

func TestGradientShadowButton(t *testing.T) {
	// Mimics a glossy game/modal CTA button: vertical pink gradient fill, white text,
	// and a 4px gray outer ring + soft shadow on a pure white modal surface.
	m := image.NewRGBA(image.Rect(0, 0, 320, 160))
	paint(m, m.Bounds(), color.White)
	// Outer soft shadow + border ring around the button.
	paint(m, image.Rect(92, 56, 228, 102), color.RGBA{210, 210, 215, 255})
	paint(m, image.Rect(94, 58, 226, 98), color.White)
	// Glossy pink gradient button interior (dy ~6/px so interior fails strict quiet==0).
	btn := image.Rect(96, 60, 224, 94)
	for y := btn.Min.Y; y < btn.Max.Y; y++ {
		g := uint8(max(20, 110-(y-btn.Min.Y)*3))
		b := uint8(max(60, 165-(y-btn.Min.Y)*3))
		for x := btn.Min.X; x < btn.Max.X; x++ {
			m.SetRGBA(x, y, color.RGBA{250, g, b, 255})
		}
	}
	// White caption strokes inside.
	for x := 142; x < 178; x += 10 {
		paint(m, image.Rect(x, 71, x+6, 83), color.White)
	}
	marks := Detect(m, 100)
	found := false
	for _, r := range marks {
		if image.Pt(160, 77).In(r) && r.Dx() >= 100 {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected gradient+shadow button to be detected, got %v", marks)
	}
}

func TestWideSearchBar(t *testing.T) {
	// Modern wide search bar (640x40 on 1600x400) must not be rejected as a large panel.
	m := image.NewRGBA(image.Rect(0, 0, 1600, 400))
	paint(m, m.Bounds(), color.White)
	bar := image.Rect(360, 90, 1000, 130)
	paint(m, bar, color.Gray{140})
	paint(m, bar.Inset(1), color.White)
	marks := Detect(m, 100)
	found := false
	for _, r := range marks {
		if r.Dx() >= 580 && r.Dy() >= 34 && r.Dy() <= 46 && image.Pt(680, 110).In(r) {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected wide search bar to be detected, got %v", marks)
	}
}

func BenchmarkDetect(b *testing.B) {
	m := image.NewRGBA(image.Rect(0, 0, 1920, 1080))
	paint(m, m.Bounds(), color.White)
	for y := 15; y < 1050; y += 52 {
		for x := 20; x < 1880; x += 160 {
			paint(m, image.Rect(x, y, x+128, y+32), color.Gray{38})
			for j := range 8 {
				i := x + 18 + 9*j
				paint(m, image.Rect(i, y+10, i+5, y+22), color.White)
			}
		}
	}
	b.ReportAllocs()
	for b.Loop() {
		Detect(m, 120)
	}
}

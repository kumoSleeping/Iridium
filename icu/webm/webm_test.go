package webm

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"math"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/image/vp8"
)

// scene is a window with a list, a photograph and something that moves with i.
func scene(w, h, i int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	fill := func(r image.Rectangle, c color.RGBA) { draw.Draw(img, r, image.NewUniform(c), image.Point{}, draw.Src) }
	fill(img.Rect, color.RGBA{245, 245, 247, 255})
	fill(image.Rect(0, 0, w/4, h), color.RGBA{40, 60, 120, 255})
	rng := rand.New(rand.NewPCG(7, 7))
	for y := 20; y < h-20; y += 18 {
		for x := w/4 + 16; x < w/2; x += 7 {
			fill(image.Rect(x, y, x+rng.IntN(5)+1, y+rng.IntN(9)+2), color.RGBA{20, 20, 20, 255})
		}
	}
	for y := h / 2; y < h; y++ {
		for x := w / 2; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{uint8(128 + 100*math.Sin(float64(x)/17)), uint8(128 + 90*math.Cos(float64(y)/23)), uint8((x * y) >> 6), 255})
		}
	}
	fill(image.Rect(0, 0, 40, 40).Add(image.Pt(30+i*9%(w-80), 30+i*5%(h-80))), color.RGBA{230, 60, 40, 255})
	return img
}

// mse is the mean squared error of the brightness.
func mse(a, b []uint8, w, h, as, bs int) float64 {
	sum := 0.0
	for y := range h {
		for x := range w {
			d := float64(a[y*as+x]) - float64(b[y*bs+x])
			sum += d * d
		}
	}
	return sum / float64(w*h)
}

// A key frame decodes to exactly what the encoder thinks a player has.
func TestKeyFrame(t *testing.T) {
	for _, size := range []image.Point{{X: 320, Y: 200}, {X: 333, Y: 171}, {X: 16, Y: 16}, {X: 5, Y: 3}} {
		for _, q := range []int{0, 20, 60, 127} {
			e := newEncoder(size.X, size.Y)
			img := image.NewRGBA(image.Rectangle{Max: size})
			draw.Draw(img, img.Rect, scene(320, 200, 3), image.Point{}, draw.Src)
			frame, key, _ := e.encode(img, q, false)
			if !key {
				t.Fatal("the first is no key frame")
			}
			d := vp8.NewDecoder()
			d.Init(bytes.NewReader(frame), len(frame))
			if h, err := d.DecodeFrameHeader(); err != nil || h.Width != size.X || h.Height != size.Y {
				t.Fatal(h, err)
			}
			got, err := d.DecodeFrame()
			if err != nil {
				t.Fatal(size, q, err)
			}
			if m := mse(got.Y, e.rec.y, size.X, size.Y, got.YStride, 16*e.mw); m != 0 {
				t.Errorf("%v at %d: a player's picture differs by %f", size, q, m)
			}
			if m := mse(got.Y, e.src.y, size.X, size.Y, got.YStride, 16*e.mw); q <= 20 && m > 25 {
				t.Errorf("%v at %d: %f from the picture", size, q, m)
			}
		}
	}
}

// ffmpeg plays the whole file to the pictures put in: what a frame leaves "as before" does not drift.
func TestVideo(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("no ffmpeg")
	}
	const w, h, n = 322, 214, 60
	v := NewWriter(w, h)
	first := v.Add(scene(w, h, 0), 0, 20)
	if v.Add(scene(w, h, 0), 100*time.Millisecond, 20) != 0 {
		t.Error("the same picture took room")
	}
	for i := 1; i < n; i++ {
		if got := v.Add(scene(w, h, i), time.Duration(i)*400*time.Millisecond, 20); i < 20 && got*4 > first {
			t.Errorf("frame %d takes %d, the first %d", i, got, first)
		}
	}
	file := filepath.Join(t.TempDir(), "v.webm")
	if err := os.WriteFile(file, v.Bytes(n*400*time.Millisecond), 0o600); err != nil {
		t.Fatal(err)
	}
	if to := os.Getenv("WEBM_OUT"); to != "" {
		os.WriteFile(to, v.Bytes(n*400*time.Millisecond), 0o600)
	}
	var complaints bytes.Buffer
	cmd := exec.Command(ffmpeg, "-v", "warning", "-i", file, "-fps_mode", "passthrough", "-f", "rawvideo", "-pix_fmt", "yuv420p", "-")
	cmd.Stderr = &complaints
	out, err := cmd.Output()
	if err != nil || complaints.Len() > 0 {
		t.Fatalf("%v %s", err, complaints.String())
	}
	frame := w*h + 2*((w+1)/2)*((h+1)/2)
	if len(out) != n*frame {
		t.Fatalf("%d frames, want %d", len(out)/frame, n)
	}
	e := newEncoder(w, h)
	for i := range n {
		want := e.plane()
		e.convert(scene(w, h, i), want)
		if m := mse(out[i*frame:], want.y, w, h, w, 16*e.mw); m > 25 {
			t.Fatalf("frame %d is %f from its picture", i, m)
		}
	}
}

func BenchmarkFrame(b *testing.B) {
	img := scene(1280, 800, 1)
	for b.Loop() {
		newEncoder(1280, 800).encode(img, 24, false)
	}
}

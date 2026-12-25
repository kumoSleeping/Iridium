package icu

import (
	"context"
	"image"
	"image/color"
	"image/png"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// filmedBackend has two windows, gray and wide, green and tall. One backend at a time is open for the
// script, another for the film.
type filmedBackend struct {
	fakeWindowBackend
	noise bool
	open  *atomic.Int32
}

func (b *filmedBackend) Close() error { b.open.Add(-1); return nil }

func (b *filmedBackend) CaptureWindow(_ context.Context, w Window) (image.Image, error) {
	bg := color.RGBA{200, 200, 200, 255}
	if w.ID == 2 {
		bg = color.RGBA{0, 160, 0, 255}
	}
	img := makeUIImage(int(w.LogicalW)*2, int(w.LogicalH)*2, bg, []image.Rectangle{image.Rect(60, 60, 180, 100)})
	if b.noise {
		for i := range img.Pix {
			if i%4 != 3 {
				img.Pix[i] = byte(rand.Uint32())
			}
		}
	}
	return img, nil
}

func filming(noise bool, mem *MemorySession) (script func() *Engine, open *atomic.Int32) {
	open = &atomic.Int32{}
	backend := func() (Backend, error) {
		open.Add(1)
		b := &filmedBackend{noise: noise, open: open}
		b.display = Display{Main: true, LogicalW: 1000, LogicalH: 800, PixelW: 2000, PixelH: 1600, Scale: 2}
		b.wins = []Window{
			{ID: 1, PID: 10, App: "Notes", OriginX: 100, OriginY: 50, LogicalW: 400, LogicalH: 300, Scale: 2},
			{ID: 2, PID: 20, App: "Maps", OriginX: 600, OriginY: 50, LogicalW: 150, LogicalH: 300, Scale: 2},
		}
		return b, nil
	}
	return func() *Engine {
		b, _ := backend()
		e, _ := NewEngine(b, Options{Memory: mem, Format: "jpg", Open: backend, Cursor: Cursor{Name: "Ann", Color: 0xE94646}})
		e.now = true
		return e
	}, open
}

func TestRecording(t *testing.T) {
	ctx := t.Context()
	mem := &MemorySession{}
	script, open := filming(false, mem)
	do := func(_ any, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	e := script()
	if _, err := e.RecordStart(); err == nil {
		t.Error("recording begins with no window")
	}
	do(e.ShotWindow(ctx, "1"))
	do(e.RecordStart())
	if _, err := e.RecordStart(); err == nil {
		t.Error("two recordings at once")
	}
	time.Sleep(300 * time.Millisecond)
	e.NoteStep("click 600,400")
	do(e.Click(ctx, "600,400", Press{}))
	e.Release()
	time.Sleep(900 * time.Millisecond)
	if !mem.Recording() || open.Load() != 2 {
		t.Fatalf("between scripts: recording %v, %d backends", mem.Recording(), open.Load())
	}

	e = script()
	e.NoteStep("shot")
	do(e.ShotWindow(ctx, "2"))
	time.Sleep(400 * time.Millisecond)
	text, err := e.RecordStop()
	do(nil, err)
	film := e.Recording()
	if film == nil || film.Length < 1500*time.Millisecond || film.Length > 10*time.Second || !slices.Equal(film.Steps, []string{"0:00 click 600,400", film.Steps[1]}) {
		t.Fatalf("%+v", film)
	}
	if !strings.HasPrefix(text, "recorded 0:0") || !strings.Contains(text, "800x600") || !strings.Contains(text, "\n0:00 click 600,400\n") {
		t.Error(text)
	}
	if mem.Recording() || open.Load() != 2 { // the scripts', which the test keeps open
		t.Errorf("after: recording %v, %d backends", mem.Recording(), open.Load())
	}
	if _, err := e.RecordStop(); err == nil {
		t.Error("stopped twice")
	}

	frames := framesOf(t, film.Video)
	at := func(img image.Image, x, y int) color.RGBA { return color.RGBAModel.Convert(img.At(x, y)).(color.RGBA) }
	first, last := frames[0], frames[len(frames)-1]
	if c := at(first, 600, 400); c.R < 190 || c.G < 190 {
		t.Errorf("before the click there is %v", c)
	}
	var ring, pointer bool
	for _, f := range frames {
		// Left of the tip there is only the ring, below it to the right the pointer.
		for x := 545; x < 595; x++ {
			if c := at(f, x, 400); c.R > 180 && c.G < 150 {
				ring = true
			}
		}
		if c := at(f, 612, 430); c.G < 150 {
			pointer = true
		}
	}
	if !ring || !pointer {
		t.Errorf("ring %v, pointer %v", ring, pointer)
	}
	// The tall window is in the middle, whole.
	if c, d := at(last, 400, 500), at(last, 20, 300); c.G < 130 || c.R > 40 || d.G > 30 {
		t.Errorf("the second window shows as %v, beside it %v", c, d)
	}
}

// framesOf is the video at ten pictures a second.
func framesOf(t *testing.T, video []byte) (out []image.Image) {
	t.Helper()
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("no ffmpeg to look at the video with")
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "v.webm")
	if err := os.WriteFile(file, video, 0o600); err != nil {
		t.Fatal(err)
	}
	if msg, err := exec.Command(ffmpeg, "-v", "warning", "-i", file, "-vf", "fps=10", filepath.Join(dir, "%03d.png")).CombinedOutput(); err != nil || len(msg) > 0 {
		t.Fatalf("ffmpeg: %v %s", err, msg)
	}
	names, _ := filepath.Glob(filepath.Join(dir, "*.png"))
	for _, n := range names {
		f, err := os.Open(n)
		if err != nil {
			t.Fatal(err)
		}
		img, err := png.Decode(f)
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, img)
	}
	if len(out) < 5 {
		t.Fatalf("%d pictures", len(out))
	}
	return out
}

// However much moves, a video stays in the room it has.
func TestRecordingRoom(t *testing.T) {
	mem := &MemorySession{}
	script, _ := filming(true, mem)
	e := script()
	if _, err := e.ShotWindow(t.Context(), "2"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.RecordStart(); err != nil {
		t.Fatal(err)
	}
	r := mem.rec
	one := r.video.Len()
	r.cancel()
	<-r.done
	// Again, with room for ten.
	r.room, r.done = 10*one, make(chan struct{})
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	r.run(ctx)
	if got := r.video.Len(); got > r.room || got < 3*one {
		t.Errorf("%d bytes, a picture is %d, the room %d", got, one, r.room)
	}
}

// A session that ends takes its recording with it.
func TestRecordingEndsWithSession(t *testing.T) {
	mem := &MemorySession{}
	script, open := filming(false, mem)
	e := script()
	if _, err := e.ShotWindow(t.Context(), "1"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.RecordStart(); err != nil {
		t.Fatal(err)
	}
	r := mem.rec
	mem.Close()
	<-r.done
	if mem.Recording() || open.Load() != 1 {
		t.Errorf("recording %v, %d backends", mem.Recording(), open.Load())
	}
}

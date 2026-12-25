package icu

import (
	"context"
	"image"
	"image/color"
	"image/draw"
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

// What a window shows over time, and when each action's picture is taken.
func TestWatchEndsWithTheWindow(t *testing.T) {
	paper := color.RGBA{245, 245, 245, 255}
	const w, h = 1200, 800
	bar := image.Rect(20, 10, 900, 40)
	page := func(rs ...image.Rectangle) image.Image { return makeUIImage(w, h, paper, append(rs, bar)) }
	text := func(x, y int) (rs []image.Rectangle) {
		for r := range 12 {
			for c := range 6 {
				rs = append(rs, image.Rect(x+c*150, y+r*50, x+c*150+90, y+r*50+14))
			}
		}
		return rs
	}
	first, second := page(text(60, 100)...), page(text(100, 124)...)
	blank := page()
	bars := blank.(*image.RGBA)
	bars = &image.RGBA{Pix: slices.Clone(bars.Pix), Stride: bars.Stride, Rect: bars.Rect}
	for r := range 10 {
		draw.Draw(bars, image.Rect(60, 100+r*60, 1100, 124+r*60), image.NewUniform(color.RGBA{215, 215, 215, 255}), image.Point{}, draw.Src)
	}
	spin := func(at time.Duration, x, y int) image.Rectangle {
		i := int(at/(100*time.Millisecond)) % 4
		return image.Rect(x+i*8, y, x+i*8+8, y+20)
	}
	ms := func(n int) time.Duration { return time.Duration(n) * time.Millisecond }
	at := Point{X: 100, Y: 105}
	always := image.Rect(1000, 600, 1100, 700)

	for _, c := range []struct {
		name     string
		from     image.Image
		show     func(time.Duration) image.Image
		pace     pace
		restless image.Rectangle
		reason   string
		min, max time.Duration
	}{
		{name: "a panel opens", from: first, pace: actPace, reason: "settled", min: ms(400), max: ms(700),
			show: func(time.Duration) image.Image { return second }},
		{name: "nothing answers", from: first, pace: actPace, reason: "no_change", min: ms(1400), max: ms(1700),
			show: func(time.Duration) image.Image { return first }},
		{name: "a slow answer", from: first, pace: actPace, reason: "settled", min: ms(1700), max: ms(2000),
			show: func(d time.Duration) image.Image {
				if d < ms(1300) {
					return first
				}
				return second
			}},
		{name: "a page blank for a while", from: first, pace: actPace, reason: "settled", min: ms(3000), max: ms(3600),
			show: func(d time.Duration) image.Image {
				if d < ms(200) {
					return first
				} else if d < ms(3000) {
					return blank
				}
				return second
			}},
		{name: "grey bars, then the page", from: first, pace: actPace, reason: "settled", min: ms(2000), max: ms(2600),
			show: func(d time.Duration) image.Image {
				if d < ms(2000) {
					return bars
				}
				return second
			}},
		{name: "a page with little on it", from: first, pace: actPace, reason: "settled", min: ms(2500), max: ms(2800),
			show: func(time.Duration) image.Image {
				return page(image.Rect(400, 300, 800, 340), image.Rect(400, 360, 800, 400))
			}},
		{name: "Enter in a new tab, the page later", from: blank, pace: submitPace, reason: "settled", min: ms(1200), max: ms(2200),
			show: func(d time.Duration) image.Image {
				if d < ms(1200) {
					return blank
				}
				return second
			}},
		{name: "a spinner, then the page", from: first, pace: actPace, reason: "settled", min: ms(4000), max: ms(4700),
			show: func(d time.Duration) image.Image {
				if d < ms(4000) {
					return page(append(text(60, 100), spin(d, 1000, 14))...)
				}
				return second
			}},
		{name: "a page that never comes", from: first, pace: actPace, reason: "still_loading", min: ms(6000), max: ms(6200),
			show: func(d time.Duration) image.Image { return page(append(text(60, 100), spin(d, 1000, 14))...) }},
		{name: "the same spinner, known to turn always", from: first, pace: actPace, reason: "settled", min: ms(400), max: ms(700),
			restless: always.Union(image.Rect(1000, 14, 1040, 34)),
			show:     func(d time.Duration) image.Image { return page(append(text(100, 124), spin(d, 1000, 14))...) }},
		{name: "a film", from: first, pace: actPace, reason: "still_moving", min: ms(2500), max: ms(2700),
			show: func(d time.Duration) image.Image {
				x := int(d/ms(100)) % 5 * 100
				return page(append(text(60, 100), image.Rect(200+x, 300, 500+x, 700))...)
			}},
		{name: "a scroll", from: first, pace: quickPace, reason: "settled", min: ms(250), max: ms(500),
			show: func(time.Duration) image.Image { return second }},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				thumb, _, _ := Thumbnail(c.from)
				b := before{img: c.from, thumb: thumb, roi: ROIThumbnail(c.from, &at), at: &at, restless: c.restless}
				got, err := watch(context.Background(), func(context.Context) (image.Image, error) { return c.show(time.Since(start)), nil }, b, c.pace)
				if took := time.Since(start); err != nil || got.reason != c.reason || took < c.min || took > c.max {
					t.Fatalf("%s after %v (%v), want %s in %v..%v", got.reason, took, err, c.reason, c.min, c.max)
				}
				if want := got.reason == "still_loading" || got.reason == "still_moving" || !c.restless.Empty(); want == got.restless.Empty() {
					t.Fatalf("restless %v at %s", got.restless, got.reason)
				}
			})
		})
	}
}

// Windows a background window has come before by itself are put back; the person's own
// moves are left alone.
func TestPassedWindows(t *testing.T) {
	win := func(id uint32, x float64) Window {
		return Window{ID: id, PID: int32(id), OriginX: x, LogicalW: 100, LogicalH: 100}
	}
	zen, app, side, gone := win(1, 0), win(2, 50), win(3, 500), win(4, 0)
	above := []Window{gone, app, side}
	if got := passed(above, []Window{zen, app, side}, zen); len(got) != 1 || got[0].ID != app.ID {
		t.Fatalf("raised over the app: %v", got)
	}
	if got := passed(above, []Window{app, zen, side}, zen); len(got) != 0 {
		t.Fatalf("nothing covered: %v", got)
	}
}

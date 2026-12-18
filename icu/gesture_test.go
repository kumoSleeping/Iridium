package icu

import (
	"context"
	"image"
	"image/color"
	"math"
	"slices"
	"testing"
	"time"
)

func gestureEngine(t *testing.T, presser bool) (*Engine, *fakeWindowBackend) {
	t.Helper()
	frame := makeUIImage(800, 500, color.RGBA{245, 245, 245, 255}, []image.Rectangle{image.Rect(80, 100, 180, 140)})
	fb := &fakeWindowBackend{
		fakeBackend: fakeBackend{
			frames:  []image.Image{frame},
			display: Display{Index: 0, Main: true, LogicalW: 800, LogicalH: 500, PixelW: 800, PixelH: 500, Scale: 1},
			pressed: presser,
		},
		wins: []Window{{ID: 7, PID: 70, App: "Zen", OriginX: 0, OriginY: 0, LogicalW: 800, LogicalH: 500}},
	}
	eng, err := NewEngine(fb, Options{SessionDir: t.TempDir(), Format: "jpg", MaxWidth: 800})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.ShotWindow(context.Background(), "Zen"); err != nil {
		t.Fatal(err)
	}
	fb.events = nil
	return eng, fb
}

var quick = WaitSpec{Until: WaitFixed, Seconds: 0.5}

func near(a, b FloatPoint) bool { return math.Hypot(a.X-b.X, a.Y-b.Y) < 1 }

func TestClickPressesThroughAccessibility(t *testing.T) {
	eng, fb := gestureEngine(t, true)
	ctx := context.Background()
	res, err := eng.Click(ctx, "%200,200", Press{}, quick)
	if err != nil || res.InputMethod != "ax_press" || !slices.Equal(fb.events, []string{"move", "ax_press"}) {
		t.Fatalf("plain click: method=%q events=%v err=%v", res.InputMethod, fb.events, err)
	}
	// A press the tree cannot give goes as mouse events, and the pointer glides there.
	fb.events, fb.points = nil, 0
	res, err = eng.Click(ctx, "%800,800", Press{Button: ButtonRight}, quick)
	if err != nil || res.InputMethod != "mouse" || !slices.Equal(fb.events, []string{"move", "right", "right"}) || fb.points == 0 {
		t.Fatalf("right click: method=%q events=%v points=%d err=%v", res.InputMethod, fb.events, fb.points, err)
	}
	fb.events = nil
	if _, err = eng.Click(ctx, "%200,200", Press{Mods: []Modifier{ModMeta}}, quick); err != nil || !slices.Equal(fb.mods, []Modifier{ModMeta}) || slices.Contains(fb.events, "ax_press") {
		t.Fatalf("cmd-click: mods=%v events=%v err=%v", fb.mods, fb.events, err)
	}
	if _, err = eng.Click(ctx, "%200,200", Press{Count: 2, Hold: time.Second}, quick); err == nil {
		t.Fatal("double click with hold accepted")
	}
}

func TestDragPassesEveryPoint(t *testing.T) {
	eng, fb := gestureEngine(t, false)
	res, err := eng.Drag(context.Background(), []string{"%100,100", "%500,100", "%500,800"}, Press{}, quick)
	if err != nil {
		t.Fatal(err)
	}
	ev := fb.events
	if ev[0] != "move" || ev[1] != "left" || ev[len(ev)-1] != "left" || !slices.Contains(ev, "drag") {
		t.Fatalf("drag events: %v", ev)
	}
	if want := (FloatPoint{X: 400, Y: 400}); !near(fb.cursor, want) || res.Action.Target2 != "%500,800" {
		t.Fatalf("drag ended at %v (%s), want %v", fb.cursor, res.Action.Target2, want)
	}
}

func TestDownMoveUpAndRelease(t *testing.T) {
	eng, fb := gestureEngine(t, false)
	ctx := context.Background()
	if _, err := eng.Up(ctx, "", quick); err == nil {
		t.Fatal("up with no button down")
	}
	if _, err := eng.Down(ctx, "%100,100", Press{Mods: []Modifier{ModAlt}}, quick); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Click(ctx, "%300,300", Press{}, quick); err == nil {
		t.Fatal("click while a button is down")
	}
	if _, err := eng.Move(ctx, "%500,500", quick); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Up(ctx, "", quick); err != nil || fb.events[len(fb.events)-1] != "left" || !near(fb.cursor, FloatPoint{X: 400, Y: 250}) {
		t.Fatalf("up: cursor=%v events=%v err=%v", fb.cursor, fb.events, err)
	}
	if eng.held != nil {
		t.Fatal("button still held after up")
	}
	// A script that ends with the button down lets it go.
	if _, err := eng.Down(ctx, "%100,100", Press{}, quick); err != nil {
		t.Fatal(err)
	}
	fb.events = nil
	eng.Release()
	if eng.held != nil || !slices.Equal(fb.events, []string{"left"}) {
		t.Fatalf("release: events=%v", fb.events)
	}
}

func TestParseModifiers(t *testing.T) {
	mods, err := ParseModifiers("cmd+Shift+cmd")
	if err != nil || !slices.Equal(mods, []Modifier{ModMeta, ModShift}) {
		t.Fatalf("mods=%v err=%v", mods, err)
	}
	if _, err := ParseModifiers("hyper"); err == nil {
		t.Fatal("unknown modifier accepted")
	}
}

type routedInput struct {
	*fakeWindowBackend
}

func (r routedInput) PressNamed(FloatPoint) (string, bool, error) { return "uia_invoke", true, nil }
func (r routedInput) ContextMenu(FloatPoint) (string, bool, error) {
	return "ax_menu", true, nil
}
func (r routedInput) TypeAt(FloatPoint, string, bool) (string, bool, error) {
	return "atspi_text", true, nil
}
func (r routedInput) ScrollNamed(FloatPoint, int, int) (string, bool, error) {
	return "uia_scroll", true, nil
}
func (r routedInput) LastInputMethod() string { return "mpx_xtest" }

type routedBackend struct{ *fakeWindowBackend }

func (rb routedBackend) Input(Window, bool) (Input, error) { return routedInput{rb.fakeWindowBackend}, nil }

func TestTransparentChannelRouting(t *testing.T) {
	frame := makeUIImage(800, 500, color.RGBA{245, 245, 245, 255}, []image.Rectangle{image.Rect(80, 100, 180, 140)})
	fb := &fakeWindowBackend{
		fakeBackend: fakeBackend{
			frames:  []image.Image{frame},
			display: Display{Index: 0, Main: true, LogicalW: 800, LogicalH: 500, PixelW: 800, PixelH: 500, Scale: 1},
		},
		wins: []Window{{ID: 7, PID: 70, App: "TestApp", OriginX: 0, OriginY: 0, LogicalW: 800, LogicalH: 500}},
	}
	eng, err := NewEngine(routedBackend{fb}, Options{SessionDir: t.TempDir(), Format: "jpg", MaxWidth: 800})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := eng.ShotWindow(ctx, "TestApp"); err != nil {
		t.Fatal(err)
	}
	if res, err := eng.Click(ctx, "%500,500", Press{}, quick); err != nil || res.InputMethod != "uia_invoke" {
		t.Fatalf("left click routing: method=%q err=%v", res.InputMethod, err)
	}
	if res, err := eng.Click(ctx, "%500,500", Press{Button: ButtonRight}, quick); err != nil || res.InputMethod != "ax_menu" {
		t.Fatalf("right click routing: method=%q err=%v", res.InputMethod, err)
	}
	if res, err := eng.Type(ctx, "hello", false, quick); err != nil || res.InputMethod != "atspi_text" {
		t.Fatalf("type routing: method=%q err=%v", res.InputMethod, err)
	}
	if res, err := eng.Scroll(ctx, "%500,500", 0, -3, quick); err != nil || res.InputMethod != "uia_scroll" {
		t.Fatalf("scroll routing: method=%q err=%v", res.InputMethod, err)
	}
	if res, err := eng.Hover(ctx, "%400,400", quick); err != nil || res.InputMethod != "mpx_xtest" {
		t.Fatalf("hover method report: method=%q err=%v", res.InputMethod, err)
	}
}

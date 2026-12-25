package icu

import (
	"bytes"
	"context"
	"image"
	"math/bits"
	"time"
)

// When an action's picture is taken is decided here alone: nobody says how long to wait.
// The numbers come of 638 scripts agents had run by 2026-12-25. Nine clicks in ten that
// changed anything did so within 1.5 s; and of the 27 times one looked again some seconds
// after Enter "settled", 11 showed another picture: a page still blank had been taken for
// a page done.

const (
	pollInterval = 100 * time.Millisecond
	firstLook    = 60 * time.Millisecond

	// Motion, as shares of the window's pixels.
	motionShare = 0.0015 // from here on the window is moving; under it a spinner, a caret, a clock
	spinPolls   = 3      // small motion in so many of the last 8 looks is a spinner; a caret has 2

	blocksX, blocksY = 16, 9 // the thumbnail in blocks of 10x10
	paleRange        = 48    // luma a block without text or controls stays within
)

// pace is how long an action's screen is watched.
type pace struct {
	react  time.Duration // no change by then: none is taken to come
	tail   time.Duration // still for so long: done
	moving time.Duration // the most, while it goes on moving
	load   time.Duration // the most, while it looks to be loading; 0: that is not looked for
	submit bool          // Enter, a reload: a page may come though nothing shows it yet
}

var (
	quickPace  = pace{react: 500 * time.Millisecond, tail: 250 * time.Millisecond, moving: 1200 * time.Millisecond}
	actPace    = pace{react: 1500 * time.Millisecond, tail: 400 * time.Millisecond, moving: 2500 * time.Millisecond, load: 6 * time.Second}
	submitPace = pace{react: 1500 * time.Millisecond, tail: 800 * time.Millisecond, moving: 3 * time.Second, load: 6 * time.Second, submit: true}
	reloadPace = pace{react: 6 * time.Second, tail: 800 * time.Millisecond, moving: 6 * time.Second, load: 6 * time.Second} // a shot of a page that was loading
)

const (
	bareTail = 1500 * time.Millisecond // a window still bare after a submit is given this long to show a page
	paleTail = 2500 * time.Millisecond // and one gone pale: grey bars, or a page with little on it
)

func paceOf(act *ActionRecord, method string) pace {
	switch act.Op {
	case "type", "scroll", "hover", "move", "down":
		return quickPace
	case "key":
		mods, key, err := ParseKeyCombo(act.Key)
		if err == nil && (key == "enter" || key == "f5" || key == "r" && len(mods) > 0) {
			return submitPace
		}
	}
	if method == "ax_focus" {
		return quickPace // the field said it has the focus; a page shows that or not
	}
	return actPace
}

// watched is the picture an action is answered with.
type watched struct {
	img      image.Image
	changed  bool
	reason   string          // settled, no_change, still_moving, still_loading
	restless image.Rectangle // what never came to rest
	ms       int64
}

// before is the window as it was when the action was sent.
type before struct {
	img      image.Image
	thumb    []byte
	roi      []byte // around at
	at       *Point
	typed    bool            // a few letters count as a change
	restless image.Rectangle // what was moving all the time already, and says nothing
}

func (b before) changed(img image.Image, thumb, roi []byte) bool {
	if len(b.thumb) == 0 || DiffRatio(b.thumb, thumb) >= reactionRatio {
		return true
	}
	if len(b.roi) > 0 && len(roi) == len(b.roi) && DiffRatio(b.roi, roi) >= roiReactionRatio {
		return true
	}
	return b.typed && b.img != nil && typedChange(b.img, img)
}

// watch takes pictures until the window has come to rest after an action.
func watch(ctx context.Context, capture func(context.Context) (image.Image, error), b before, p pace) (watched, error) {
	start := time.Now()
	if err := sleepCtx(ctx, firstLook); err != nil {
		return watched{}, err
	}
	var (
		last    image.Image
		reacted bool
		quiet   = start         // since when nothing moved
		looks   int             // since quiet
		spins   uint8           // the last 8 looks, 1 for small motion
		loaded  time.Duration   // when it last looked to be loading
		turning image.Rectangle // where the small motion is
		moving  image.Rectangle // and the rest, in the last second
		movedAt time.Time
		masked  uint8 // the last 8 looks, 1 for motion in b.restless
	)
	for {
		img, err := capture(ctx)
		if err != nil {
			return watched{}, err
		}
		now := time.Now()
		thumb, _, _ := Thumbnail(img)
		if !reacted && b.changed(img, thumb, ROIThumbnail(img, b.at)) {
			reacted, quiet, looks = true, now, 0
		}
		if last != nil {
			m := motion(last, img, b.restless)
			spins, masked = spins<<1, masked<<1
			if m.masked {
				masked |= 1
			}
			if m.share >= motionShare || b.near(m.box) {
				if now.Sub(movedAt) > time.Second {
					moving = image.Rectangle{}
				}
				moving, movedAt = moving.Union(m.box), now
				quiet, looks, spins, turning = now, 0, 0, image.Rectangle{} // a page there now has done with its spinner
			} else if !m.box.Empty() {
				spins |= 1
				turning = turning.Union(m.box)
			}
		}
		last = img
		looks++

		done := func(reason string) (watched, error) {
			r := watched{img: img, changed: reacted, reason: reason, ms: time.Since(start).Milliseconds()}
			// The part that moves all the time is known from here on, as long as it does.
			if bits.OnesCount8(masked) >= spinPolls {
				r.restless = b.restless
			}
			switch reason {
			case "still_moving":
				r.restless = r.restless.Union(moving)
			case "still_loading":
				r.restless = r.restless.Union(turning)
			}
			return r, nil
		}
		spent, still := now.Sub(start), now.Sub(quiet)
		tail, most := p.tail, p.moving
		loading, sure := false, true
		if p.load > 0 {
			// Looks come slower on a busy computer: a spinner takes some of them to tell.
			sure = looks >= 4 && spins&3 == 0
			void, pale, bare := b.look(thumb)
			if loading = void || bits.OnesCount8(spins) >= spinPolls; loading || pale {
				loaded, most = spent, p.load
			} else {
				most += loaded // the page is there now, and comes to rest
			}
			if pale {
				tail = max(tail, paleTail)
			} else if p.submit && bare {
				tail = max(tail, bareTail)
			}
		}
		switch {
		case !reacted && !loading && spent >= max(p.react, tail):
			return done("no_change")
		case reacted && !loading && sure && still >= tail:
			return done("settled")
		case spent >= most:
			if loading {
				return done("still_loading")
			}
			if !reacted {
				return done("no_change")
			}
			return done("still_moving")
		}
		if err := sleepCtx(ctx, pollInterval); err != nil {
			return watched{}, err
		}
	}
}

// near reports motion at the place acted on that is no caret: a control still answering.
func (b before) near(box image.Rectangle) bool {
	if b.at == nil {
		return false
	}
	r := image.Rect(b.at.X-roiSpanX/2, b.at.Y-roiSpanY/2, b.at.X+roiSpanX/2, b.at.Y+roiSpanY/2)
	in := box.Intersect(r)
	return float64(in.Dx()*in.Dy()) >= roiReactionRatio*roiSpanX*roiSpanY
}

// look tells a page not there yet from its thumbnail. void: what the action changed is now
// empty, a page not drawn yet; pale: or nearly so, as grey bars are, but a page with little
// on it is too. Either is a quarter of the window, or most of what there was in it. bare:
// hardly anything is in the window, and the action has changed little of it so far.
func (b before) look(thumb []byte) (void, pale, bare bool) {
	if len(thumb) != thumbW*thumbH || len(b.thumb) != len(thumb) {
		return false, false, false
	}
	const all = blocksX * blocksY
	flat, moved, movedPale, movedFlat := 0, 0, 0, 0
	for by := range blocksY {
		for bx := range blocksX {
			lo, hi, diff := byte(255), byte(0), false
			for y := by * thumbH / blocksY; y < (by+1)*thumbH/blocksY; y++ {
				for x := bx * thumbW / blocksX; x < (bx+1)*thumbW/blocksX; x++ {
					v, w := thumb[y*thumbW+x], b.thumb[y*thumbW+x]
					lo, hi = min(lo, v), max(hi, v)
					diff = diff || absInt(int(v)-int(w)) >= pixelDeltaThresh
				}
			}
			if hi-lo < paleRange {
				flat++
			}
			if !diff {
				continue
			}
			moved++
			if hi-lo < paleRange {
				movedPale++
			}
			if hi-lo < pixelDeltaThresh {
				movedFlat++
			}
		}
	}
	bare = flat*5 >= all*4
	if moved*4 >= all || bare && moved*20 >= all {
		void, pale = movedFlat*100 >= moved*97, movedPale*100 >= moved*85
	}
	return void, pale, bare && moved*10 < all
}

type moved struct {
	box    image.Rectangle
	share  float64
	masked bool // something moved in the part left out
}

// motion is what differs between two pictures of a window taken one after the other, but
// for the part left out and for a caret's blink. Every other row is read.
func motion(a, b image.Image, out image.Rectangle) moved {
	if a.Bounds() != b.Bounds() {
		return moved{box: b.Bounds(), share: 1}
	}
	x, y := asRGBA(a), asRGBA(b)
	w, h := x.Rect.Dx(), x.Rect.Dy()
	minX, maxX, minY, maxY, n := w, -1, h, -1, 0
	var m moved
	for row := 0; row < h; row += 2 {
		p, q := x.Pix[row*x.Stride:][:w*4], y.Pix[row*y.Stride:][:w*4]
		if bytes.Equal(p, q) {
			continue
		}
		cut := row >= out.Min.Y && row < out.Max.Y
		for i := 0; i < w; i++ {
			d := int(luma(p[i*4], p[i*4+1], p[i*4+2])) - int(luma(q[i*4], q[i*4+1], q[i*4+2]))
			if d < pixelDeltaThresh && -d < pixelDeltaThresh {
				continue
			}
			if cut && i >= out.Min.X && i < out.Max.X {
				m.masked = true
				continue
			}
			n++
			minX, maxX = min(minX, i), max(maxX, i)
			minY, maxY = min(minY, row), max(maxY, row)
		}
	}
	if maxX-minX < caretMaxW {
		return m
	}
	m.box = image.Rect(minX, minY, maxX+1, maxY+2)
	m.share = float64(n) / float64(max(1, w*((h+1)/2)))
	return m
}

//go:build linux

package icu

import (
	"fmt"
	"image"
	"math"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/composite"
	"github.com/jezek/xgb/render"
	"github.com/jezek/xgb/shape"
	x "github.com/jezek/xgb/xproto"
)

const (
	pointerStay     = 15 * time.Second
	pointerFade     = 250 * time.Millisecond
	pointerPressMin = 140 * time.Millisecond
	pointerPressed  = 0.82
)

// X11 runs its overlay inside the backend process; no separate AppKit-style helper is required.
func RunPointer() {}

// xPointers are the pointers' windows of the scripts running in this process, each script with
// its own backend: none is an app's window to another either.
var xPointers struct {
	sync.Mutex
	overlays []*xPointer
	markers  []x.Window
}

func xOverlays() []*xPointer {
	xPointers.Lock()
	defer xPointers.Unlock()
	return slices.Clone(xPointers.overlays)
}

func xMarkers() []x.Window {
	xPointers.Lock()
	defer xPointers.Unlock()
	return slices.Clone(xPointers.markers)
}

// ownPointer reports whether id is one of the pointers' windows.
func ownPointer(id x.Window) bool {
	return slices.Contains(xMarkers(), id) || slices.ContainsFunc(xOverlays(), func(p *xPointer) bool { return p.own(id) })
}

// xActing are the actions under way.
var xActing atomic.Int32

// act keeps the pointers' windows out of the mouse's way until the returned
// func is called: MPX input goes to whatever is on screen at the point.
func (b *xDesktop) act() (done func()) {
	xActing.Add(1)
	for _, p := range xOverlays() {
		p.letThrough()
	}
	return sync.OnceFunc(func() { xActing.Add(-1) })
}

func (b *xDesktop) closePointer() {
	xPointers.Lock()
	xPointers.overlays = slices.DeleteFunc(xPointers.overlays, func(p *xPointer) bool { return p == b.overlay })
	xPointers.markers = slices.DeleteFunc(xPointers.markers, func(w x.Window) bool { return w == b.marker })
	xPointers.Unlock()
	if b.overlay != nil {
		b.overlay.Close()
		b.overlay = nil
	}
}

// hidePointers keeps the pointers out of a picture of the screen until restore is called.
func (b *xDesktop) hidePointers() (restore func()) {
	for _, m := range xMarkers() {
		x.UnmapWindow(b.c, m)
	}
	var back []func()
	for _, p := range xOverlays() {
		back = append(back, p.hideForCapture())
	}
	return func() {
		for _, f := range back {
			f()
		}
	}
}

func (b *xDesktop) showPointer(who Cursor, rx, ry int16, pressed bool, target x.Window) {
	if !b.overlayTried {
		b.overlayTried = true
		if b.composite && b.shape && b.setup.ImageByteOrder == x.ImageOrderLSBFirst {
			if vis, ok := findARGB32Visual(b.screen, b.setup.PixmapFormats); ok && hasX11Compositor(b.c, b.screenIndex()) {
				var screens []image.Rectangle
				ds, _ := b.Displays()
				for _, d := range ds {
					at := image.Pt(int(d.OriginX), int(d.OriginY))
					screens = append(screens, image.Rectangle{Min: at, Max: at.Add(image.Pt(d.PixelW, d.PixelH))})
				}
				if b.overlay = openXPointer(b.env, vis, screens, who); b.overlay != nil {
					xPointers.Lock()
					xPointers.overlays = append(xPointers.overlays, b.overlay)
					xPointers.Unlock()
				}
			}
		}
	}
	if b.overlay != nil {
		b.overlay.send(rx, ry, pressed, target)
		return
	}

	// Uncomposited X11 fallback (e.g. Xvfb / Xtigervnc): 24-bit shaped cursor marker.
	if b.marker == 0 {
		b.marker = b.createMarker(who)
		if b.marker == 0 {
			b.shape = false
			return
		}
		xPointers.Lock()
		xPointers.markers = append(xPointers.markers, b.marker)
		xPointers.Unlock()
	}
	values := []uint32{uint32(int32(rx) - int32(pointerHotX)), uint32(int32(ry) - int32(math.Round(pointerHotY))), x.StackModeAbove}
	x.ConfigureWindow(b.c, b.marker, x.ConfigWindowX|x.ConfigWindowY|x.ConfigWindowStackMode, values)
	x.MapWindow(b.c, b.marker)
}

func (b *xDesktop) screenIndex() int {
	for i := range b.setup.Roots {
		if b.setup.Roots[i].Root == b.root {
			return i
		}
	}
	return 0
}

func findARGB32Visual(scr *x.ScreenInfo, formats []x.Format) (x.VisualInfo, bool) {
	if scr == nil {
		return x.VisualInfo{}, false
	}
	hasDepth32Bpp32 := false
	for _, f := range formats {
		if f.Depth == 32 && f.BitsPerPixel == 32 {
			hasDepth32Bpp32 = true
			break
		}
	}
	if !hasDepth32Bpp32 {
		return x.VisualInfo{}, false
	}
	for _, d := range scr.AllowedDepths {
		if d.Depth != 32 {
			continue
		}
		for _, v := range d.Visuals {
			if v.Class == x.VisualClassTrueColor &&
				v.RedMask == 0xff0000 && v.GreenMask == 0x00ff00 && v.BlueMask == 0x0000ff {
				return v, true
			}
		}
	}
	return x.VisualInfo{}, false
}

func hasX11Compositor(c *xgb.Conn, screenIdx int) bool {
	name := fmt.Sprintf("_NET_WM_CM_S%d", screenIdx)
	atom, err := x.InternAtom(c, false, uint16(len(name)), name).Reply()
	if err != nil || atom == nil || atom.Atom == 0 {
		return false
	}
	sel, err := x.GetSelectionOwner(c, atom.Atom).Reply()
	return err == nil && sel != nil && sel.Owner != x.WindowNone
}

type xPointerMove struct {
	rx, ry  int16
	pressed bool
	target  x.Window
}

// xPointer is the pointer on a composited screen: an ARGB window of its own
// connection, and the pictures shown while the person points at it or holds it
// down (pointer_peek.go).
type xPointer struct {
	mu      sync.Mutex
	c       *xgb.Conn
	root    x.Window
	screen  *x.ScreenInfo
	win     x.Window
	pix     x.Pixmap
	gc      x.Gcontext
	cmap    x.Colormap
	mapped  bool
	capHide int  // pictures of the screen being taken
	takes   bool // win takes the mouse
	normal  *image.RGBA
	pressed *image.RGBA
	moves   chan xPointerMove
	stop    chan struct{}
	done    chan struct{}

	peek     xPeek // the screen; no window: no way to draw it
	patch    xPeek // around the tip
	soft     xSoft
	screens  []image.Rectangle
	formats  map[x.Visualid]render.Pictformat
	rootPmap x.Atom
	winType  x.Atom
	typeDock x.Atom
}

// xPeek is a window with a picture of an area of the screen.
type xPeek struct {
	win x.Window
	pix x.Pixmap
	pic render.Picture
	at  image.Rectangle
	on  bool
}

// xSoft is the patch as its window shows it: its picture thinned out by the mask.
type xSoft struct {
	pix       x.Pixmap
	pic, mask render.Picture
	opacity   fader
}

func (p *xPointer) own(id x.Window) bool {
	return id == p.win || id != 0 && (id == p.peek.win || id == p.patch.win)
}

func openXPointer(env map[string]string, vis x.VisualInfo, screens []image.Rectangle, who Cursor) *xPointer {
	c, err := dialX(env)
	if err != nil {
		return nil
	}
	p := &xPointer{
		c:       c,
		screen:  x.Setup(c).DefaultScreen(c),
		normal:  pointerArt(who, 1, 1),
		pressed: pointerArt(who, 1, pointerPressed),
		screens: screens,
		moves:   make(chan xPointerMove, 64),
		stop:    make(chan struct{}),
		done:    make(chan struct{}),
	}
	p.root = p.screen.Root
	if composite.Init(c) != nil || shape.Init(c) != nil || !p.open(vis) {
		c.Close() // and with it all it made
		return nil
	}
	p.openPeek(vis)
	go p.loop()
	return p
}

// open makes the pointer's window, which starts out letting the mouse through.
func (p *xPointer) open(vis x.VisualInfo) bool {
	w, h := uint16(p.normal.Rect.Dx()), uint16(p.normal.Rect.Dy())
	var err error
	if p.cmap, err = x.NewColormapId(p.c); err != nil || x.CreateColormapChecked(p.c, x.ColormapAllocNone, p.cmap, p.root, vis.VisualId).Check() != nil {
		return false
	}
	if p.win, err = x.NewWindowId(p.c); err != nil {
		return false
	}
	// Depth-32 child of a depth-24 root requires BackPixel, BorderPixel, OverrideRedirect, and Colormap in ascending bit order.
	mask := uint32(x.CwBackPixel | x.CwBorderPixel | x.CwOverrideRedirect | x.CwEventMask | x.CwColormap)
	vals := []uint32{0, 0, 1, x.EventMaskButtonPress | x.EventMaskButtonRelease, uint32(p.cmap)}
	if x.CreateWindowChecked(p.c, 32, p.win, p.root, 0, 0, w, h, 0, x.WindowClassInputOutput, vis.VisualId, mask, vals).Check() != nil {
		return false
	}
	if shape.RectanglesChecked(p.c, shape.SoSet, shape.SkInput, x.ClipOrderingUnsorted, p.win, 0, 0, nil).Check() != nil {
		return false
	}
	if p.pix, err = x.NewPixmapId(p.c); err != nil || x.CreatePixmapChecked(p.c, 32, p.pix, x.Drawable(p.win), w, h).Check() != nil {
		return false
	}
	if p.gc, err = x.NewGcontextId(p.c); err != nil || x.CreateGCChecked(p.c, p.gc, x.Drawable(p.pix), 0, nil).Check() != nil {
		return false
	}
	return x.ChangeWindowAttributesChecked(p.c, p.win, x.CwBackPixmap, []uint32{uint32(p.pix)}).Check() == nil
}

// openPeek makes the windows for the pictures. They never take the mouse.
func (p *xPointer) openPeek(argb x.VisualInfo) {
	if render.Init(p.c) != nil {
		return
	}
	if _, err := render.QueryVersion(p.c, 0, 11).Reply(); err != nil {
		return
	}
	pf, err := render.QueryPictFormats(p.c).Reply()
	if err != nil {
		return
	}
	p.formats = map[x.Visualid]render.Pictformat{}
	for _, s := range pf.Screens {
		for _, d := range s.Depths {
			for _, v := range d.Visuals {
				p.formats[v.Visual] = v.Format
			}
		}
	}
	if p.formats[p.screen.RootVisual] == 0 {
		return
	}
	for name, a := range map[string]*x.Atom{"_XROOTPMAP_ID": &p.rootPmap, "_NET_WM_WINDOW_TYPE": &p.winType, "_NET_WM_WINDOW_TYPE_DOCK": &p.typeDock} {
		r, err := x.InternAtom(p.c, false, uint16(len(name)), name).Reply()
		if err != nil {
			return
		}
		*a = r.Atom
	}
	patch := p.pictureWindow(32, argb.VisualId, 2*xPatchR)
	if patch == 0 || !p.openSoft(patch, p.formats[argb.VisualId]) {
		return
	}
	p.patch.win = patch
	p.peek.win = p.pictureWindow(p.screen.RootDepth, p.screen.RootVisual, 1)
}

const xPatchR = int(patchRadiusPt)

func (p *xPointer) pictureWindow(depth byte, vis x.Visualid, side int) x.Window {
	win, err := x.NewWindowId(p.c)
	if err != nil {
		return 0
	}
	mask, vals := uint32(x.CwBackPixel|x.CwBorderPixel|x.CwOverrideRedirect), []uint32{0, 0, 1}
	if depth == 32 {
		mask, vals = mask|x.CwColormap, append(vals, uint32(p.cmap))
	}
	if x.CreateWindowChecked(p.c, depth, win, p.root, 0, 0, uint16(side), uint16(side), 0, x.WindowClassInputOutput, vis, mask, vals).Check() != nil {
		return 0
	}
	if shape.RectanglesChecked(p.c, shape.SoSet, shape.SkInput, x.ClipOrderingUnsorted, win, 0, 0, nil).Check() != nil {
		x.DestroyWindow(p.c, win)
		return 0
	}
	return win
}

// openSoft makes what the patch's window shows and the mask that thins it out.
func (p *xPointer) openSoft(win x.Window, format render.Pictformat) bool {
	const n = 2 * xPatchR
	picture := func() (x.Pixmap, render.Picture) {
		pix, err := x.NewPixmapId(p.c)
		if err != nil || x.CreatePixmapChecked(p.c, 32, pix, x.Drawable(win), uint16(n), uint16(n)).Check() != nil {
			return 0, 0
		}
		pic, err := render.NewPictureId(p.c)
		if err != nil || render.CreatePictureChecked(p.c, pic, x.Drawable(pix), format, 0, nil).Check() != nil {
			return 0, 0
		}
		return pix, pic
	}
	var mask x.Pixmap
	p.soft.pix, p.soft.pic = picture()
	mask, p.soft.mask = picture()
	if p.soft.pix == 0 || mask == 0 {
		return false
	}
	px := make([]byte, n*n*4)
	for i, a := range patchMask(n).Pix {
		px[4*i+3] = a
	}
	const rows = 32 // a request holds 256 KB
	for y := 0; y < n; y += rows {
		h := min(rows, n-y)
		if x.PutImageChecked(p.c, x.ImageFormatZPixmap, x.Drawable(mask), p.gc, uint16(n), uint16(h), 0, int16(y), 0, 32, px[y*n*4:(y+h)*n*4]).Check() != nil {
			return false
		}
	}
	return x.ChangeWindowAttributesChecked(p.c, win, x.CwBackPixmap, []uint32{uint32(p.soft.pix)}).Check() == nil
}

func (p *xPointer) send(rx, ry int16, pressed bool, target x.Window) {
	select {
	case p.moves <- xPointerMove{rx: rx, ry: ry, pressed: pressed, target: target}:
	default:
	}
}

func (p *xPointer) sync() { _, _ = x.GetInputFocus(p.c).Reply() }

func (p *xPointer) letThrough() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.takeMouse(false)
}

// takeMouse is called with mu held.
func (p *xPointer) takeMouse(take bool) {
	take = take && xActing.Load() == 0
	if take == p.takes {
		return
	}
	p.takes = take
	var at []x.Rectangle
	if take {
		at = []x.Rectangle{{Width: uint16(pointerSizePt), Height: uint16(pointerSizePt)}}
	}
	shape.Rectangles(p.c, shape.SoSet, shape.SkInput, x.ClipOrderingUnsorted, p.win, 0, 0, at)
	p.sync()
}

func (p *xPointer) hideForCapture() (restore func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.capHide++
	if p.mapped && p.capHide == 1 {
		x.UnmapWindow(p.c, p.win)
		for _, k := range []xPeek{p.patch, p.peek} {
			if k.on {
				x.UnmapWindow(p.c, k.win)
			}
		}
		p.sync()
	}
	return func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.capHide--
		if p.mapped && p.capHide == 0 {
			for _, k := range []xPeek{p.patch, p.peek} {
				if k.on {
					x.MapWindow(p.c, k.win)
				}
			}
			x.MapWindow(p.c, p.win)
			p.sync()
		}
	}
}

func (p *xPointer) Close() {
	close(p.stop)
	<-p.done
	p.c.Close()
}

type xLayer struct {
	win  x.Window
	area image.Rectangle // on the root, borders included
	vis  x.Visualid
	dock bool
}

// layers lists the viewable top-level windows, the lowest first, and where the
// one holding target is among them (-1 when it is not on screen).
func (p *xPointer) layers(target x.Window) (out []xLayer, at int) {
	at = -1
	tree, err := x.QueryTree(p.c, p.root).Reply()
	if err != nil {
		return nil, at
	}
	top := target
	for range 8 {
		t, err := x.QueryTree(p.c, top).Reply()
		if err != nil || t.Parent == 0 {
			return nil, at
		}
		if t.Parent == p.root {
			break
		}
		top = t.Parent
	}
	for _, w := range tree.Children {
		if ownPointer(w) {
			continue
		}
		a, ae := x.GetWindowAttributes(p.c, w).Reply()
		g, ge := x.GetGeometry(p.c, x.Drawable(w)).Reply()
		if ae != nil || ge != nil || a.MapState != x.MapStateViewable || a.Class != x.WindowClassInputOutput {
			continue
		}
		if w == top {
			at = len(out)
		}
		l := xLayer{win: w, vis: a.Visual, area: image.Rect(0, 0, int(g.Width)+2*int(g.BorderWidth), int(g.Height)+2*int(g.BorderWidth)).Add(image.Pt(int(g.X), int(g.Y)))}
		if r, err := x.GetProperty(p.c, false, w, p.winType, x.AtomAtom, 0, 8).Reply(); err == nil {
			for v := r.Value; len(v) >= 4; v = v[4:] {
				l.dock = l.dock || x.Atom(xgb.Get32(v)) == p.typeDock
			}
		}
		out = append(out, l)
	}
	return out, at
}

// covered reports whether an app's window lies over part of target's.
func (p *xPointer) covered(target x.Window) bool {
	all, at := p.layers(target)
	if at < 0 {
		return false
	}
	for _, l := range all[at+1:] {
		if !l.dock && l.area.Dx() >= 24 && l.area.Dy() >= 24 && l.area.Overlaps(all[at].area) {
			return true
		}
	}
	return false
}

// show draws the screen at pt as it would look with nothing above target but
// the panels, and brings it up the first time.
func (p *xPointer) show(target x.Window, pt image.Point) bool {
	area := image.Rect(0, 0, int(p.screen.WidthInPixels), int(p.screen.HeightInPixels))
	for _, s := range p.screens {
		if pt.In(s) {
			area = s
		}
	}
	k := &p.peek
	if k.win == 0 {
		return false
	}
	if area != k.at {
		if !p.sizePeek(k, area) {
			return k.on
		}
		x.ConfigureWindow(p.c, k.win, x.ConfigWindowWidth|x.ConfigWindowHeight, []uint32{uint32(area.Dx()), uint32(area.Dy())})
		x.ChangeWindowAttributes(p.c, k.win, x.CwBackPixmap, []uint32{uint32(k.pix)})
	}
	if !p.draw(k, target) {
		return k.on
	}
	x.ClearArea(p.c, false, k.win, 0, 0, 0, 0)
	p.raise(k)
	p.sync()
	return true
}

// showPatch draws the same around tip.
func (p *xPointer) showPatch(target x.Window, tip image.Point) bool {
	k := &p.patch
	if k.win == 0 {
		return false
	}
	r := image.Pt(xPatchR, xPatchR)
	if area := (image.Rectangle{Min: tip.Sub(r), Max: tip.Add(r)}); area != k.at {
		p.hidePatch()
		if !p.sizePeek(k, area) {
			return false
		}
	}
	return p.draw(k, target)
}

// fadePatch puts the patch's last picture on screen at the given opacity.
func (p *xPointer) fadePatch(opacity float64) {
	n := uint16(2 * xPatchR)
	render.Composite(p.c, render.PictOpSrc, p.patch.pic, p.soft.mask, p.soft.pic, 0, 0, 0, 0, 0, 0, n, n)
	if opacity < 1 {
		render.FillRectangles(p.c, render.PictOpInReverse, p.soft.pic, render.Color{Alpha: uint16(opacity * 0xffff)}, []x.Rectangle{{Width: n, Height: n}})
	}
	x.ClearArea(p.c, false, p.patch.win, 0, 0, 0, 0)
	p.raise(&p.patch)
}

func (p *xPointer) hidePatch() {
	p.hidePeek(&p.patch)
	p.soft.opacity.v = 0
}

// raise brings k up, right under the pointer.
func (p *xPointer) raise(k *xPeek) {
	if k.on {
		return
	}
	k.on = true
	for _, w := range []x.Window{k.win, p.win} {
		x.ConfigureWindow(p.c, w, x.ConfigWindowStackMode, []uint32{x.StackModeAbove})
	}
	if p.capHide == 0 {
		x.MapWindow(p.c, k.win)
	}
}

// draw makes k's picture of its area; false when target is not in it.
func (p *xPointer) draw(k *xPeek, target x.Window) bool {
	all, at := p.layers(target)
	if at < 0 {
		return false
	}
	full := x.Rectangle{Width: uint16(k.at.Dx()), Height: uint16(k.at.Dy())}
	render.FillRectangles(p.c, render.PictOpSrc, k.pic, render.Color{Alpha: 0xffff}, []x.Rectangle{full})
	if r, err := x.GetProperty(p.c, false, p.root, p.rootPmap, x.AtomPixmap, 0, 1).Reply(); err == nil && len(r.Value) == 4 {
		p.paste(k, x.Pixmap(xgb.Get32(r.Value)), p.screen.RootVisual, image.Rect(0, 0, int(p.screen.WidthInPixels), int(p.screen.HeightInPixels)))
	}
	drawn := false
	for i, l := range all {
		if i > at && !l.dock || !l.area.Overlaps(k.at) {
			continue
		}
		pix, err := x.NewPixmapId(p.c)
		if err != nil || composite.NameWindowPixmapChecked(p.c, l.win, pix).Check() != nil {
			continue
		}
		ok := p.paste(k, pix, l.vis, l.area)
		drawn = drawn || ok && i == at
		x.FreePixmap(p.c, pix)
	}
	return drawn
}

// sizePeek gives k its place and the pixmap its picture is drawn in.
func (p *xPointer) sizePeek(k *xPeek, area image.Rectangle) bool {
	p.freePeek(k)
	pix, err := x.NewPixmapId(p.c)
	if err != nil || x.CreatePixmapChecked(p.c, p.screen.RootDepth, pix, x.Drawable(p.root), uint16(area.Dx()), uint16(area.Dy())).Check() != nil {
		return false
	}
	pic, err := render.NewPictureId(p.c)
	if err != nil || render.CreatePictureChecked(p.c, pic, x.Drawable(pix), p.formats[p.screen.RootVisual], 0, nil).Check() != nil {
		x.FreePixmap(p.c, pix)
		return false
	}
	k.pix, k.pic, k.at = pix, pic, area
	x.ConfigureWindow(p.c, k.win, x.ConfigWindowX|x.ConfigWindowY, []uint32{uint32(int32(area.Min.X)), uint32(int32(area.Min.Y))})
	return true
}

func (p *xPointer) freePeek(k *xPeek) {
	if k.pix != 0 {
		render.FreePicture(p.c, k.pic)
		x.FreePixmap(p.c, k.pix)
		k.pix, k.pic, k.at = 0, 0, image.Rectangle{}
	}
}

// paste draws a pixmap of the given visual, which lies at area on the root, into k's picture.
func (p *xPointer) paste(k *xPeek, pix x.Pixmap, vis x.Visualid, area image.Rectangle) bool {
	pic, err := render.NewPictureId(p.c)
	if err != nil || p.formats[vis] == 0 || render.CreatePictureChecked(p.c, pic, x.Drawable(pix), p.formats[vis], 0, nil).Check() != nil {
		return false
	}
	at := area.Min.Sub(k.at.Min)
	err = render.CompositeChecked(p.c, render.PictOpOver, pic, 0, k.pic, 0, 0, 0, 0, int16(at.X), int16(at.Y), uint16(area.Dx()), uint16(area.Dy())).Check()
	render.FreePicture(p.c, pic)
	return err == nil
}

func (p *xPointer) hidePeek(k *xPeek) {
	if k.on {
		x.UnmapWindow(p.c, k.win)
		k.on = false
	}
	p.freePeek(k)
}

func (p *xPointer) loop() {
	defer close(p.done)
	var (
		at           image.Point
		target       x.Window
		down         bool
		downAt, last time.Time
		drawnAt      time.Time // the picture shown
		covered      bool      // the pointed-at pointer's window is, as of checked
		checked      time.Time
		held         bool
	)
	paint := func(alpha float64) {
		art := p.normal
		if down || time.Since(downAt) < pointerPressMin {
			art = p.pressed
		}
		x.PutImage(p.c, x.ImageFormatZPixmap, x.Drawable(p.pix), p.gc, uint16(art.Rect.Dx()), uint16(art.Rect.Dy()), 0, 0, 0, 32, pointerBGRA(art, alpha))
		x.ClearArea(p.c, false, p.win, 0, 0, 0, 0)
	}
	step := func(now time.Time) {
		for {
			ev, err := p.c.PollForEvent()
			if ev == nil && err == nil {
				break
			}
			if e, ok := ev.(x.ButtonPressEvent); ok && e.Event == p.win && e.Detail == 1 && !held {
				if held = p.show(target, at); held {
					drawnAt = now
				}
			}
		}
		if !p.mapped {
			return
		}
		m, err := x.QueryPointer(p.c, p.root).Reply()
		if err != nil {
			return
		}
		if held {
			last = now
			if m.Mask&x.ButtonMask1 == 0 {
				held = false
				p.hidePeek(&p.peek)
			} else if now.Sub(drawnAt) >= peekRefresh {
				p.show(target, at)
				drawnAt = now
			}
		}
		if !held {
			over := target != 0 && onPointer(float64(int(m.RootX)-at.X), float64(int(m.RootY)-at.Y))
			if !over {
				covered, checked = false, time.Time{}
			} else if now.Sub(checked) >= peekRecheck {
				covered, checked = p.peek.win != 0 && p.covered(target), now
			}
			p.takeMouse(over && covered)
			on, fresh := over && covered, false
			if on {
				last = now
				if !p.patch.on || now.Sub(drawnAt) >= peekRefresh {
					on = p.showPatch(target, at)
					drawnAt, fresh = now, on
				}
			}
			if was := p.soft.opacity.v; p.soft.opacity.step(on, now) == 0 {
				p.hidePatch()
			} else if fresh || p.soft.opacity.v != was {
				p.fadePatch(p.soft.opacity.v)
			}
		}
		age := now.Sub(last)
		switch {
		case age >= pointerStay+pointerFade:
			p.takeMouse(false)
			p.hidePatch()
			x.UnmapWindow(p.c, p.win)
			p.mapped = false
		case age > pointerStay:
			paint(1 - float64(age-pointerStay)/float64(pointerFade))
		case !down && now.Sub(downAt) < pointerPressMin+20*time.Millisecond:
			paint(1)
		}
	}
	tick := time.NewTicker(16 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-p.stop:
			return
		case m := <-p.moves:
			p.mu.Lock()
			if m.target != target {
				covered, checked = false, time.Time{}
			}
			at, target = image.Pt(int(m.rx), int(m.ry)), m.target
			if m.pressed && !down {
				downAt = time.Now()
			}
			down, last = m.pressed, time.Now()
			x.ConfigureWindow(p.c, p.win, x.ConfigWindowX|x.ConfigWindowY|x.ConfigWindowStackMode,
				[]uint32{uint32(int32(at.X) - int32(pointerHotX)), uint32(int32(at.Y) - int32(math.Round(pointerHotY))), x.StackModeAbove})
			paint(1)
			if !p.mapped {
				p.mapped = true
				if p.capHide == 0 {
					x.MapWindow(p.c, p.win)
				}
			}
			p.mu.Unlock()
		case now := <-tick.C:
			p.mu.Lock()
			step(now)
			p.mu.Unlock()
		}
	}
}

// Use an empty input shape so the marker cannot receive mouse events or
// change the target of a click. Leave other pixel formats unmodified.
func (b *xDesktop) createMarker(who Cursor) x.Window {
	if !b.shape || b.screen.RootDepth != 24 || b.setup.ImageByteOrder != x.ImageOrderLSBFirst {
		return 0
	}
	ok := false
	for _, f := range b.setup.PixmapFormats {
		if f.Depth == 24 && f.BitsPerPixel == 32 {
			ok = true
		}
	}
	if !ok {
		return 0
	}
	img := pointerArt(who, 1, 1)
	w, h := img.Rect.Dx(), img.Rect.Dy()
	pixels := make([]byte, w*h*4)
	var spans []x.Rectangle
	for row := 0; row < h; row++ {
		start := -1
		for col := 0; col <= w; col++ {
			if c := img.RGBAAt(col, row); col < w && c.A >= 128 {
				i := (row*w + col) * 4
				pixels[i], pixels[i+1], pixels[i+2] = c.B, c.G, c.R
				if start < 0 {
					start = col
				}
			} else if start >= 0 {
				spans = append(spans, x.Rectangle{X: int16(start), Y: int16(row), Width: uint16(col - start), Height: 1})
				start = -1
			}
		}
	}
	pic, err := x.NewPixmapId(b.c)
	if err != nil || x.CreatePixmapChecked(b.c, 24, pic, x.Drawable(b.root), uint16(w), uint16(h)).Check() != nil {
		return 0
	}
	defer x.FreePixmap(b.c, pic)
	gc, err := x.NewGcontextId(b.c)
	if err != nil || x.CreateGCChecked(b.c, gc, x.Drawable(pic), 0, nil).Check() != nil {
		return 0
	}
	defer x.FreeGC(b.c, gc)
	if x.PutImageChecked(b.c, x.ImageFormatZPixmap, x.Drawable(pic), gc, uint16(w), uint16(h), 0, 0, 0, 24, pixels).Check() != nil {
		return 0
	}
	id, err := x.NewWindowId(b.c)
	if err != nil {
		return 0
	}
	if err = x.CreateWindowChecked(b.c, 24, id, b.root, 0, 0, uint16(w), uint16(h), 0, x.WindowClassInputOutput, b.screen.RootVisual, x.CwBackPixmap|x.CwOverrideRedirect, []uint32{uint32(pic), 1}).Check(); err != nil {
		return 0
	}
	if shape.RectanglesChecked(b.c, shape.SoSet, shape.SkInput, x.ClipOrderingUnsorted, id, 0, 0, nil).Check() != nil ||
		shape.RectanglesChecked(b.c, shape.SoSet, shape.SkBounding, x.ClipOrderingUnsorted, id, 0, 0, spans).Check() != nil {
		x.DestroyWindow(b.c, id)
		return 0
	}
	return id
}

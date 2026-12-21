//go:build darwin

package icu

import (
	"math"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

type darwinAXAPI struct {
	elementAtPosition func(app uintptr, x, y float32, out *uintptr) int32
	actionNames       func(el uintptr, out *uintptr) int32
	performAction     func(el uintptr, action uintptr) int32
	setTimeout        func(el uintptr, seconds float32) int32
	valueGet          func(v uintptr, typ uint32, out unsafe.Pointer) bool
	isAttrSettable    func(el uintptr, attr uintptr, settable *bool) int32
}

var (
	axOnce sync.Once
	axAPI  *darwinAXAPI
	axErr  error
	// Apps already asked to build their accessibility tree.
	axAsked sync.Map
)

func loadAXAPI() (*darwinAXAPI, error) {
	axOnce.Do(func() {
		as, err := purego.Dlopen("/System/Library/Frameworks/ApplicationServices.framework/ApplicationServices", purego.RTLD_LAZY|purego.RTLD_LOCAL)
		if err != nil {
			axErr = err
			return
		}
		api := &darwinAXAPI{}
		purego.RegisterLibFunc(&api.elementAtPosition, as, "AXUIElementCopyElementAtPosition")
		purego.RegisterLibFunc(&api.actionNames, as, "AXUIElementCopyActionNames")
		purego.RegisterLibFunc(&api.performAction, as, "AXUIElementPerformAction")
		purego.RegisterLibFunc(&api.setTimeout, as, "AXUIElementSetMessagingTimeout")
		purego.RegisterLibFunc(&api.valueGet, as, "AXValueGetValue")
		if sym, err := purego.Dlsym(as, "AXUIElementIsAttributeSettable"); err == nil {
			purego.RegisterFunc(&api.isAttrSettable, sym)
		}
		axAPI = api
	})
	return axAPI, axErr
}

// axElementAt locates the accessibility element at pt inside the bound window,
// enabling lazy Chromium/Electron/Gecko accessibility trees once per PID.
//
// Some toolkits accept AXUIElementCopyElementAtPosition on a specific AXWindow,
// while Gecko (Firefox/Zen) rejects AXWindow roots with kAXErrorIllegalArgument
// (-25201) and only answers on the AXApplication element. Try the target AXWindow
// first, fall back to AXApplication, and finally fall back to a bounded geometry
// walk on the target AXWindow when another window of the same PID overlaps pt.
func (b *darwinInput) axElementAt(pt FloatPoint) (ax *darwinAXAPI, vapi *darwinVDispAPI, wapi *darwinWinAPI, el uintptr, release func()) {
	var err error
	ax, err = loadAXAPI()
	if err != nil {
		return nil, nil, nil, 0, func() {}
	}
	vapi, err = loadVDispAPI()
	if err != nil || vapi.axGetWindow == nil {
		return nil, nil, nil, 0, func() {}
	}
	wapi, err = loadWinAPI()
	if err != nil {
		return nil, nil, nil, 0, func() {}
	}
	app := vapi.axCreateApplication(b.window.PID)
	if app == 0 {
		return nil, nil, nil, 0, func() {}
	}
	var held []uintptr
	held = append(held, app)
	cleanup := func() {
		for _, r := range held {
			if r != 0 {
				b.cg.cfRelease(r)
			}
		}
	}
	ax.setTimeout(app, 1)
	str := func(s string) uintptr { return b.cfStr(wapi, s) }
	if _, asked := axAsked.LoadOrStore(b.window.PID, true); !asked {
		// Chromium, Electron, and Gecko build their full tree only once an assistant asks.
		yes := objc.ID(objc.GetClass("NSNumber")).Send(objc.RegisterName("numberWithBool:"), true)
		for _, name := range []string{"AXManualAccessibility", "AXEnhancedUserInterface"} {
			attr := str(name)
			vapi.axSetAttr(app, attr, uintptr(yes))
			b.cg.cfRelease(attr)
		}
	}
	attr := func(target uintptr, name string) uintptr {
		k := str(name)
		defer b.cg.cfRelease(k)
		var v uintptr
		if vapi.axCopyAttr(target, k, &v) != 0 || v == 0 {
			return 0
		}
		held = append(held, v)
		return v
	}

	belongs := func(cand uintptr) bool {
		if cand == 0 {
			return false
		}
		var wid uint32
		if w := attr(cand, "AXWindow"); w != 0 && vapi.axGetWindow(w, &wid) == 0 && wid != 0 {
			if wid == b.window.ID {
				return true
			}
			if b.goStr(wapi, attr(w, "AXRole")) != "AXSheet" {
				return false
			}
		}
		for cur, depth := cand, 0; cur != 0 && depth < 32; cur, depth = attr(cur, "AXParent"), depth+1 {
			if vapi.axGetWindow(cur, &wid) == 0 && wid != 0 {
				if wid == b.window.ID {
					return true
				}
				if b.goStr(wapi, attr(cur, "AXRole")) == "AXWindow" {
					return false
				}
			}
			role := b.goStr(wapi, attr(cur, "AXRole"))
			if role == "AXApplication" || role == "" {
				break
			}
			if w := attr(cur, "AXWindow"); w != 0 && vapi.axGetWindow(w, &wid) == 0 && wid == b.window.ID {
				return true
			}
		}
		return false
	}

	var targetWin uintptr
	if wins := attr(app, "AXWindows"); wins != 0 {
		for i := range wapi.cfArrayGetCount(wins) {
			w := wapi.cfArrayGetValueAtIndex(wins, i)
			var id uint32
			if w != 0 && vapi.axGetWindow(w, &id) == 0 && id == b.window.ID {
				targetWin = w
				break
			}
		}
	}

	if targetWin != 0 {
		var cand uintptr
		if ax.elementAtPosition(targetWin, float32(pt.X), float32(pt.Y), &cand) == 0 && cand != 0 {
			held = append(held, cand)
			if belongs(cand) {
				el = cand
			}
		}
	}
	if el == 0 {
		var cand uintptr
		if ax.elementAtPosition(app, float32(pt.X), float32(pt.Y), &cand) == 0 && cand != 0 {
			held = append(held, cand)
			if belongs(cand) {
				el = cand
			}
		}
	}
	if el == 0 && targetWin != 0 {
		ax.setTimeout(app, 0.25)
		el = b.axHitTestSubtree(ax, wapi, attr, targetWin, pt)
		ax.setTimeout(app, 1)
	}
	if el == 0 {
		cleanup()
		return nil, nil, nil, 0, func() {}
	}
	return ax, vapi, wapi, el, cleanup
}

// axHitTestSubtree performs a bounded geometry walk inside root when system hit-testing
// cannot target an occluded same-process window directly.
func (b *darwinInput) axHitTestSubtree(ax *darwinAXAPI, wapi *darwinWinAPI, attr func(uintptr, string) uintptr, root uintptr, pt FloatPoint) uintptr {
	const (
		maxVisited = 400
		maxDepth   = 18
	)
	visited := 0
	var (
		best      uintptr
		bestArea  = math.MaxFloat64
		bestDepth = -1
	)
	var walk func(node uintptr, depth int)
	walk = func(node uintptr, depth int) {
		if node == 0 || depth > maxDepth || visited >= maxVisited {
			return
		}
		visited++
		var at cgPoint
		var size cgSize
		hasBounds := false
		if pos, sz := attr(node, "AXPosition"), attr(node, "AXSize"); pos != 0 && sz != 0 &&
			ax.valueGet(pos, axValueCGPointType, unsafe.Pointer(&at)) &&
			ax.valueGet(sz, axValueCGSizeType, unsafe.Pointer(&size)) &&
			size.W > 0 && size.H > 0 {
			hasBounds = true
		}
		contains := hasBounds && pt.X >= at.X-1 && pt.Y >= at.Y-1 && pt.X <= at.X+size.W+1 && pt.Y <= at.Y+size.H+1
		if hasBounds && !contains {
			role := b.goStr(wapi, attr(node, "AXRole"))
			// Scrollable web containers can wrap off-origin children; prune unrelated branches.
			if role != "AXWebArea" && role != "AXScrollArea" && role != "AXGroup" && role != "AXWindow" {
				return
			}
			if pt.X < at.X-4 || pt.Y < at.Y-4 || pt.X > at.X+size.W+4 || pt.Y > at.Y+size.H+4 {
				return
			}
		}
		if contains && node != root {
			area := size.W * size.H
			if area < bestArea || (area == bestArea && depth >= bestDepth) {
				best = node
				bestArea = area
				bestDepth = depth
			}
		}
		children := attr(node, "AXChildren")
		if children == 0 {
			return
		}
		n := wapi.cfArrayGetCount(children)
		for i := range n {
			if visited >= maxVisited {
				return
			}
			walk(wapi.cfArrayGetValueAtIndex(children, i), depth+1)
		}
	}
	walk(root, 0)
	return best
}

// Press performs AXPress on the control under pt in the bound window.
func (b *darwinInput) Press(pt FloatPoint) (bool, error) {
	_, ok, err := b.PressNamed(pt)
	return ok, err
}

// PressNamed performs AXPress on the control under pt in the bound window: the
// nearest control there, else the nearest element that takes AXPress, none
// of them bigger than a quarter of the window. False: none there; the caller
// sends mouse events instead.
func (b *darwinInput) PressNamed(pt FloatPoint) (string, bool, error) {
	ax, vapi, wapi, el, cleanup := b.axElementAt(pt)
	if el == 0 {
		return "", false, nil
	}
	defer cleanup()

	var held []uintptr
	defer func() {
		for _, r := range held {
			b.cg.cfRelease(r)
		}
	}()
	str := func(s string) uintptr { return b.cfStr(wapi, s) }
	attr := func(target uintptr, name string) uintptr {
		k := str(name)
		defer b.cg.cfRelease(k)
		var v uintptr
		if vapi.axCopyAttr(target, k, &v) != 0 || v == 0 {
			return 0
		}
		held = append(held, v)
		return v
	}

	var elems []uintptr
	var nodes []axAncestorNode
	for cur, depth := el, 0; cur != 0 && depth < axMaxAscentDepth; cur, depth = attr(cur, "AXParent"), depth+1 {
		role := b.goStr(wapi, attr(cur, "AXRole"))
		node := axAncestorNode{Role: role}
		if axWholeRoles[role] || axTextRoles[role] {
			elems = append(elems, cur)
			nodes = append(nodes, node)
			break
		}
		var at cgPoint
		var size cgSize
		if pos, sz := attr(cur, "AXPosition"), attr(cur, "AXSize"); pos != 0 && sz != 0 &&
			ax.valueGet(pos, axValueCGPointType, unsafe.Pointer(&at)) &&
			ax.valueGet(sz, axValueCGSizeType, unsafe.Pointer(&size)) {
			node.HasBounds = true
			node.X, node.Y, node.W, node.H = at.X, at.Y, size.W, size.H
		}
		node.CanPress = b.axCan(ax, wapi, cur, "AXPress")
		elems = append(elems, cur)
		nodes = append(nodes, node)
		if node.HasBounds && node.CanPress && axControlRoles[role] {
			break
		}
	}

	limit := b.window.LogicalW * b.window.LogicalH / 4
	idx := pickAXPressIndex(nodes, pt, limit)
	if idx < 0 || idx >= len(elems) {
		return "", false, nil
	}
	first := elems[idx]
	if b.axCan(ax, wapi, first, "AXScrollToVisible") {
		sk := str("AXScrollToVisible")
		ax.performAction(first, sk)
		b.cg.cfRelease(sk)
	}
	k := str("AXPress")
	defer b.cg.cfRelease(k)
	if ax.performAction(first, k) != 0 {
		return "", false, nil
	}
	b.Point(pt, true)
	b.Point(pt, false)
	return "ax_press", true, nil
}

// ContextMenu performs AXShowMenu on the control under pt when it advertises
// one, letting plain right clicks open menus in background windows without
// raising them. Returns false if no element offers AXShowMenu.
func (b *darwinInput) ContextMenu(pt FloatPoint) (string, bool, error) {
	ax, vapi, wapi, el, cleanup := b.axElementAt(pt)
	if el == 0 {
		return "", false, nil
	}
	defer cleanup()

	var held []uintptr
	defer func() {
		for _, r := range held {
			b.cg.cfRelease(r)
		}
	}()
	str := func(s string) uintptr { return b.cfStr(wapi, s) }
	attr := func(target uintptr, name string) uintptr {
		k := str(name)
		defer b.cg.cfRelease(k)
		var v uintptr
		if vapi.axCopyAttr(target, k, &v) != 0 || v == 0 {
			return 0
		}
		held = append(held, v)
		return v
	}

	for cur, depth := el, 0; cur != 0 && depth < axMaxAscentDepth; cur, depth = attr(cur, "AXParent"), depth+1 {
		role := b.goStr(wapi, attr(cur, "AXRole"))
		if axWholeRoles[role] {
			break
		}
		if b.axCan(ax, wapi, cur, "AXShowMenu") {
			k := str("AXShowMenu")
			defer b.cg.cfRelease(k)
			if ax.performAction(cur, k) == 0 {
				b.Point(pt, true)
				b.Point(pt, false)
				return "ax_menu", true, nil
			}
			break
		}
	}
	return "", false, nil
}

// TypeAt writes text directly into an editable AX control under pt when the
// bound window cannot receive PID-routed keyboard events (e.g. a non-front
// window of a multi-window app). Prefers AXSelectedText to insert at the caret
// without clobbering existing content, falling back to AXValue.
func (b *darwinInput) TypeAt(pt FloatPoint, text string, paste bool) (string, bool, error) {
	if paste || text == "" || b.checkKeyboard() == nil {
		return "", false, nil
	}
	ax, vapi, wapi, el, cleanup := b.axElementAt(pt)
	if el == 0 {
		return "", false, nil
	}
	defer cleanup()

	var held []uintptr
	defer func() {
		for _, r := range held {
			b.cg.cfRelease(r)
		}
	}()
	str := func(s string) uintptr { return b.cfStr(wapi, s) }
	attr := func(target uintptr, name string) uintptr {
		k := str(name)
		defer b.cg.cfRelease(k)
		var v uintptr
		if vapi.axCopyAttr(target, k, &v) != 0 || v == 0 {
			return 0
		}
		held = append(held, v)
		return v
	}
	settable := func(target uintptr, name string) bool {
		if ax.isAttrSettable == nil {
			return true
		}
		k := str(name)
		defer b.cg.cfRelease(k)
		var ok bool
		return ax.isAttrSettable(target, k, &ok) == 0 && ok
	}

	var field uintptr
	for cur, depth := el, 0; cur != 0 && depth < axMaxAscentDepth; cur, depth = attr(cur, "AXParent"), depth+1 {
		role := b.goStr(wapi, attr(cur, "AXRole"))
		if axTextRoles[role] {
			field = cur
			break
		}
		if axWholeRoles[role] {
			break
		}
	}
	if field == 0 {
		return "", false, nil
	}
	val := str(text)
	defer b.cg.cfRelease(val)
	if settable(field, "AXSelectedText") {
		k := str("AXSelectedText")
		rc := vapi.axSetAttr(field, k, val)
		b.cg.cfRelease(k)
		if rc == 0 {
			return "ax_value", true, nil
		}
	}
	if settable(field, "AXValue") {
		k := str("AXValue")
		rc := vapi.axSetAttr(field, k, val)
		b.cg.cfRelease(k)
		if rc == 0 {
			return "ax_value", true, nil
		}
	}
	return "", false, nil
}

func (b *darwinInput) axCan(ax *darwinAXAPI, wapi *darwinWinAPI, el uintptr, action string) bool {
	var names uintptr
	if ax.actionNames(el, &names) != 0 || names == 0 {
		return false
	}
	defer b.cg.cfRelease(names)
	for i := range wapi.cfArrayGetCount(names) {
		if b.goStr(wapi, wapi.cfArrayGetValueAtIndex(names, i)) == action {
			return true
		}
	}
	return false
}

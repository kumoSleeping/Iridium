//go:build darwin

package icu

import (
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

// A click on a point never means pressing the page or window around it.
var axWholeRoles = map[string]bool{
	"AXApplication": true, "AXWindow": true, "AXSheet": true, "AXDrawer": true,
	"AXWebArea": true, "AXScrollArea": true, "AXSplitGroup": true, "AXBrowser": true,
	"AXLayoutArea": true, "AXTable": true, "AXOutline": true, "AXList": true,
}

// A click in a text field puts the caret where it lands: only a mouse event does that.
var axTextRoles = map[string]bool{"AXTextField": true, "AXTextArea": true, "AXComboBox": true}

// Controls a click means. Text inside one, or an image, says AXPress too,
// but the control is what the page listens on.
var axControlRoles = map[string]bool{
	"AXLink": true, "AXButton": true, "AXMenuItem": true, "AXMenuBarItem": true, "AXMenuButton": true,
	"AXCheckBox": true, "AXRadioButton": true, "AXPopUpButton": true, "AXDisclosureTriangle": true,
	"AXTab": true, "AXCell": true, "AXRow": true,
}

// axElementAt locates the accessibility element at pt inside the bound window,
// enabling lazy Chromium/Electron/Gecko accessibility trees once per PID.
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
	// Hit-test the bound window itself: Gecko answers an app-wide hit test
	// from whichever of its windows has the point, covered or not.
	scope := app
	if wins := attr(app, "AXWindows"); wins != 0 {
		for i := range wapi.cfArrayGetCount(wins) {
			w := wapi.cfArrayGetValueAtIndex(wins, i)
			var id uint32
			if w != 0 && vapi.axGetWindow(w, &id) == 0 && id == b.window.ID {
				scope = w
				break
			}
		}
	}
	if ax.elementAtPosition(scope, float32(pt.X), float32(pt.Y), &el) != 0 || el == 0 {
		cleanup()
		return nil, nil, nil, 0, func() {}
	}
	held = append(held, el)
	// The element must be in the bound window, not another window of the app.
	var wid uint32
	if w := attr(el, "AXWindow"); w == 0 || vapi.axGetWindow(w, &wid) != 0 || wid != b.window.ID {
		cleanup()
		return nil, nil, nil, 0, func() {}
	}
	return ax, vapi, wapi, el, cleanup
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

	limit := b.window.LogicalW * b.window.LogicalH / 4
	var first uintptr
	for cur, depth := el, 0; cur != 0 && depth < 5; cur, depth = attr(cur, "AXParent"), depth+1 {
		role := b.goStr(wapi, attr(cur, "AXRole"))
		if axWholeRoles[role] || axTextRoles[role] {
			break
		}
		var at cgPoint
		var size cgSize
		pos, sz := attr(cur, "AXPosition"), attr(cur, "AXSize")
		if pos == 0 || sz == 0 || !ax.valueGet(pos, axValueCGPointType, unsafe.Pointer(&at)) || !ax.valueGet(sz, axValueCGSizeType, unsafe.Pointer(&size)) {
			return "", false, nil
		}
		if size.W*size.H > limit || pt.X < at.X-1 || pt.Y < at.Y-1 || pt.X > at.X+size.W+1 || pt.Y > at.Y+size.H+1 {
			break
		}
		if !b.axCan(ax, wapi, cur, "AXPress") {
			continue
		}
		if axControlRoles[role] {
			first = cur
			break
		}
		if first == 0 {
			first = cur
		}
	}
	if first == 0 {
		return "", false, nil
	}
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

	for cur, depth := el, 0; cur != 0 && depth < 5; cur, depth = attr(cur, "AXParent"), depth+1 {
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
	for cur, depth := el, 0; cur != 0 && depth < 5; cur, depth = attr(cur, "AXParent"), depth+1 {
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

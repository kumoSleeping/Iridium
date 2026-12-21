//go:build windows

package icu

import (
	"math"
	"sync"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	procCoCreateInstance   = ole32.NewProc("CoCreateInstance")
	procSysAllocString     = oleaut32.NewProc("SysAllocString")
	procSendMessageTimeout = user32.NewProc("SendMessageTimeoutW")
	procGetClassNameW      = user32.NewProc("GetClassNameW")
)

var (
	// CLSID_CUIAutomation {ff48dba4-60ef-4201-aa87-54103eef594e}
	clsidCUIAutomation = windows.GUID{Data1: 0xff48dba4, Data2: 0x60ef, Data3: 0x4201, Data4: [8]byte{0xaa, 0x87, 0x54, 0x10, 0x3e, 0xef, 0x59, 0x4e}}
	// IID_IUIAutomation {30cbe57d-d9d0-452a-ab13-7ac5ac4825ee}
	iidIUIAutomation = windows.GUID{Data1: 0x30cbe57d, Data2: 0xd9d0, Data3: 0x452a, Data4: [8]byte{0xab, 0x13, 0x7a, 0xc5, 0xac, 0x48, 0x25, 0xee}}
	// IID_IUIAutomationInvokePattern {fb377fbe-8ea6-46d5-9c73-6499642d3059}
	iidUIAInvoke = windows.GUID{Data1: 0xfb377fbe, Data2: 0x8ea6, Data3: 0x46d5, Data4: [8]byte{0x9c, 0x73, 0x64, 0x99, 0x64, 0x2d, 0x30, 0x59}}
	// IID_IUIAutomationTogglePattern {94cf8058-9b8d-4ab9-8bfd-4cd0a33c8c70}
	iidUIAToggle = windows.GUID{Data1: 0x94cf8058, Data2: 0x9b8d, Data3: 0x4ab9, Data4: [8]byte{0x8b, 0xfd, 0x4c, 0xd0, 0xa3, 0x3c, 0x8c, 0x70}}
	// IID_IUIAutomationSelectionItemPattern {a8efa66a-0fda-421a-9194-38021f3578ea}
	iidUIASelectionItem = windows.GUID{Data1: 0xa8efa66a, Data2: 0x0fda, Data3: 0x421a, Data4: [8]byte{0x91, 0x94, 0x38, 0x02, 0x1f, 0x35, 0x78, 0xea}}
	// IID_IUIAutomationExpandCollapsePattern {619be086-1f4e-4ee4-bafa-210128738730}
	iidUIAExpandCollapse = windows.GUID{Data1: 0x619be086, Data2: 0x1f4e, Data3: 0x4ee4, Data4: [8]byte{0xba, 0xfa, 0x21, 0x01, 0x28, 0x73, 0x87, 0x30}}
	// IID_IUIAutomationValuePattern {a94cd8b1-0844-4cd6-9d2d-640537ab39e9}
	iidUIAValue = windows.GUID{Data1: 0xa94cd8b1, Data2: 0x0844, Data3: 0x4cd6, Data4: [8]byte{0x9d, 0x2d, 0x64, 0x05, 0x37, 0xab, 0x39, 0xe9}}
	// IID_IUIAutomationScrollPattern {88f4d42a-e881-459d-a77c-73bbbb7e02dc}
	iidUIAScroll = windows.GUID{Data1: 0x88f4d42a, Data2: 0xe881, Data3: 0x459d, Data4: [8]byte{0xa7, 0x7c, 0x73, 0xbb, 0xbb, 0x7e, 0x02, 0xdc}}
	// IID_IUIAutomationScrollItemPattern {b488300f-d015-4f19-9c29-bb595e3645ef}
	iidUIAScrollItem = windows.GUID{Data1: 0xb488300f, Data2: 0xd015, Data3: 0x4f19, Data4: [8]byte{0x9c, 0x29, 0xbb, 0x59, 0x5e, 0x36, 0x45, 0xef}}
)

const (
	clsctxInprocServer = 0x1
	wmGetObject        = 0x003D
	smtoAbortIfHung    = 0x0002

	uiaAddRef = 1

	// IUIAutomation vtable slots.
	uiaElementFromHandle    = 6
	uiaElementFromPoint     = 7
	uiaGetControlViewWalker = 14

	// IUIAutomationTreeWalker vtable slots.
	walkerGetParent      = 3
	walkerGetFirstChild  = 4
	walkerGetNextSibling = 5

	// IUIAutomationElement vtable slots.
	uiaElGetCurrentPatternAs = 14
	uiaElCurrentProcessID    = 20
	uiaElCurrentControlType  = 21
	uiaElCurrentNativeHWND   = 36
	uiaElCurrentBoundingRect = 43

	// Pattern IDs.
	uiaPatternInvoke         = 10000
	uiaPatternValue          = 10002
	uiaPatternScroll         = 10004
	uiaPatternExpandCollapse = 10005
	uiaPatternSelectionItem  = 10010
	uiaPatternToggle         = 10015
	uiaPatternScrollItem     = 10017

	// Pattern vtable slots (IUnknown occupies 0..2).
	uiaInvokeCall           = 3
	uiaToggleCall           = 3
	uiaSelectionItemSelect  = 3
	uiaExpandCall           = 3
	uiaCollapseCall         = 4
	uiaExpandCollapseState  = 5
	uiaValueSetValue        = 3
	uiaValueGetCurrentValue = 4
	uiaValueGetIsReadOnly   = 5
	uiaScrollCall           = 3
	uiaScrollItemIntoView   = 3

	// ScrollAmount enum values.
	uiaScrollLargeDecrement = 0
	uiaScrollSmallDecrement = 1
	uiaScrollNoAmount       = 2
	uiaScrollLargeIncrement = 3
	uiaScrollSmallIncrement = 4

	// ControlType IDs.
	uiaCtrlButton      = 50000
	uiaCtrlCheckBox    = 50002
	uiaCtrlComboBox    = 50003
	uiaCtrlEdit        = 50004
	uiaCtrlHyperlink   = 50005
	uiaCtrlListItem    = 50007
	uiaCtrlMenuItem    = 50011
	uiaCtrlRadioButton = 50013
	uiaCtrlTabItem     = 50019
	uiaCtrlTreeItem    = 50024
	uiaCtrlCustom      = 50025
	uiaCtrlGroup       = 50026
	uiaCtrlDocument    = 50030
	uiaCtrlSplitButton = 50031
	uiaCtrlWindow      = 50032
	uiaCtrlPane        = 50033
)

// uiaObj is a COM interface pointer with a larger vtable table (IUIAutomationElement has >44 slots).
type uiaObj = *struct{ vtbl *[64]uintptr }

func callUIA(o uiaObj, slot int, args ...uintptr) uintptr {
	r, _, _ := syscall.SyscallN(o.vtbl[slot], append([]uintptr{uintptr(unsafe.Pointer(o))}, args...)...)
	return r
}

func releaseUIA(o uiaObj) {
	if o != nil {
		callUIA(o, accRelease)
	}
}

var uiaWoken sync.Map

func wakeUIATree(h windows.HWND) {
	if h == 0 {
		return
	}
	if _, loaded := uiaWoken.LoadOrStore(h, true); loaded {
		return
	}
	var out uintptr
	procSendMessageTimeout.Call(uintptr(h), wmGetObject, 0, objidClient, smtoAbortIfHung, 250, uintptr(unsafe.Pointer(&out)))
}

// isModernWindow reports whether the window class belongs to Chromium, Electron,
// Edge, UWP/WinUI, WPF, Gecko, or Qt, where Win32 PostMessage(WM_CHAR/WM_LBUTTONDOWN)
// is commonly ignored and UIA3 patterns are preferred.
func isModernWindow(h windows.HWND) bool {
	return isModernWindowClass(winClassName(h))
}

func packPoint(x, y int32) uintptr {
	return uintptr(uint32(x)) | uintptr(uint32(y))<<32
}

// uiaElementAt locates the deepest UIA element at screen point pt that belongs
// to in.hwnd (or an owned popup/context menu). When in.hwnd is covered by another
// window so global ElementFromPoint hits the covering app, it falls back to
// ElementFromHandle on the target HWND and performs a bounded subtree geometry walk.
func (in *winInput) uiaElementAt(pt FloatPoint) (auto, walker, el uiaObj, cleanup func()) {
	cleanup = func() {}
	wakeUIATree(in.hwnd)

	var a uiaObj
	hr, _, _ := procCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsidCUIAutomation)),
		0,
		clsctxInprocServer,
		uintptr(unsafe.Pointer(&iidIUIAutomation)),
		uintptr(unsafe.Pointer(&a)),
	)
	if hr != 0 || a == nil {
		return nil, nil, nil, cleanup
	}
	var w uiaObj
	if callUIA(a, uiaGetControlViewWalker, uintptr(unsafe.Pointer(&w))) != 0 || w == nil {
		releaseUIA(a)
		return nil, nil, nil, cleanup
	}

	var found uiaObj
	if callUIA(a, uiaElementFromPoint, packPoint(int32(pt.X+0.5), int32(pt.Y+0.5)), uintptr(unsafe.Pointer(&found))) == 0 && found != nil {
		var pid int32
		if callUIA(found, uiaElCurrentProcessID, uintptr(unsafe.Pointer(&pid))) != 0 || pid != in.window.PID || !in.uiaOwnedByBound(w, found) {
			releaseUIA(found)
			found = nil
		}
	}

	// Fallback for occluded windows: ElementFromPoint performs a global Z-order hit-test
	// and hits whichever window covers in.hwnd. Walk the target HWND's own UIA subtree.
	if found == nil {
		targetH := in.hwnd
		if ch, _, _, cerr := in.childAt(pt); cerr == nil && ch != 0 {
			targetH = ch
		}
		wakeUIATree(targetH)
		var rootEl uiaObj
		if callUIA(a, uiaElementFromHandle, uintptr(targetH), uintptr(unsafe.Pointer(&rootEl))) == 0 && rootEl != nil {
			found = uiaHitTestSubtree(w, rootEl, pt)
			releaseUIA(rootEl)
		}
		if found == nil && targetH != in.hwnd {
			var topEl uiaObj
			if callUIA(a, uiaElementFromHandle, uintptr(in.hwnd), uintptr(unsafe.Pointer(&topEl))) == 0 && topEl != nil {
				found = uiaHitTestSubtree(w, topEl, pt)
				releaseUIA(topEl)
			}
		}
	}

	if found == nil {
		releaseUIA(w)
		releaseUIA(a)
		return nil, nil, nil, cleanup
	}

	cleanup = func() {
		releaseUIA(found)
		releaseUIA(w)
		releaseUIA(a)
	}
	return a, w, found, cleanup
}

// uiaHitTestSubtree performs a bounded ControlView geometry walk under rootEl,
// returning a +1 retained reference to the smallest-area deepest element covering pt.
func uiaHitTestSubtree(walker, rootEl uiaObj, pt FloatPoint) uiaObj {
	const (
		maxVisited = 400
		maxDepth   = 18
	)
	visited := 0
	var (
		best      uiaObj
		bestArea  = math.MaxFloat64
		bestDepth = -1
	)
	var walk func(node uiaObj, depth int)
	walk = func(node uiaObj, depth int) {
		if node == nil || depth > maxDepth || visited >= maxVisited {
			return
		}
		visited++
		var r winRect
		hasBounds := false
		if callUIA(node, uiaElCurrentBoundingRect, uintptr(unsafe.Pointer(&r))) == 0 && r.w() > 0 && r.h() > 0 {
			hasBounds = true
		}
		contains := hasBounds &&
			pt.X >= float64(r.Left)-1 && pt.Y >= float64(r.Top)-1 &&
			pt.X <= float64(r.Right)+1 && pt.Y <= float64(r.Bottom)+1
		if hasBounds && !contains && node != rootEl {
			var ct int32
			_ = callUIA(node, uiaElCurrentControlType, uintptr(unsafe.Pointer(&ct)))
			if ct != uiaCtrlWindow && ct != uiaCtrlPane && ct != uiaCtrlDocument && ct != uiaCtrlGroup && ct != uiaCtrlCustom {
				return
			}
			if pt.X < float64(r.Left)-4 || pt.Y < float64(r.Top)-4 || pt.X > float64(r.Right)+4 || pt.Y > float64(r.Bottom)+4 {
				return
			}
		}
		if contains && node != rootEl {
			area := float64(r.w()) * float64(r.h())
			if area < bestArea || (area == bestArea && depth >= bestDepth) {
				if best != nil {
					releaseUIA(best)
				}
				callUIA(node, uiaAddRef)
				best = node
				bestArea = area
				bestDepth = depth
			}
		}
		var child uiaObj
		if callUIA(walker, walkerGetFirstChild, uintptr(unsafe.Pointer(node)), uintptr(unsafe.Pointer(&child))) != 0 || child == nil {
			return
		}
		for child != nil {
			if visited < maxVisited {
				walk(child, depth+1)
			}
			var next uiaObj
			if visited < maxVisited {
				_ = callUIA(walker, walkerGetNextSibling, uintptr(unsafe.Pointer(child)), uintptr(unsafe.Pointer(&next)))
			}
			releaseUIA(child)
			child = next
		}
	}
	walk(rootEl, 0)
	return best
}

func (in *winInput) uiaOwnedByBound(walker, el uiaObj) bool {
	cur := el
	var owned []uiaObj
	defer func() {
		for _, o := range owned {
			releaseUIA(o)
		}
	}()
	for depth := 0; cur != nil && depth < 24; depth++ {
		var hwnd uintptr
		if callUIA(cur, uiaElCurrentNativeHWND, uintptr(unsafe.Pointer(&hwnd))) == 0 && hwnd != 0 {
			return isBoundOrOwnedPopup(windows.HWND(hwnd), in.hwnd, in.window.PID)
		}
		var parent uiaObj
		if callUIA(walker, walkerGetParent, uintptr(unsafe.Pointer(cur)), uintptr(unsafe.Pointer(&parent))) != 0 || parent == nil {
			break
		}
		owned = append(owned, parent)
		cur = parent
	}
	return true
}

var uiaWholeControls = map[int32]bool{
	uiaCtrlWindow: true, uiaCtrlPane: true, uiaCtrlDocument: true,
}

var uiaActionControls = map[int32]bool{
	uiaCtrlButton: true, uiaCtrlCheckBox: true, uiaCtrlComboBox: true,
	uiaCtrlHyperlink: true, uiaCtrlListItem: true, uiaCtrlMenuItem: true,
	uiaCtrlRadioButton: true, uiaCtrlSplitButton: true, uiaCtrlTabItem: true,
	uiaCtrlTreeItem: true,
}

// PressNamed tries native UIA3 first (Invoke/Toggle/SelectionItem/ExpandCollapse),
// then falls back to MSAA for legacy Win32 controls.
func (in *winInput) PressNamed(pt FloatPoint) (string, bool, error) {
	if method, ok := in.pressUIA(pt); ok {
		return method, true, nil
	}
	ok, err := in.pressMSAA(pt)
	if err != nil || !ok {
		return "", false, err
	}
	return "msaa_action", true, nil
}

func (in *winInput) pressUIA(pt FloatPoint) (method string, ok bool) {
	physical(func() {
		if hr, _, _ := procCoInitializeEx.Call(0, 0); hr == 0 || hr == 1 {
			defer procCoUninitialize.Call()
		}
		_, walker, el, cleanup := in.uiaElementAt(pt)
		if el == nil {
			return
		}
		defer cleanup()

		limit := in.window.LogicalW * in.window.LogicalH / 4
		var parents []uiaObj
		defer func() {
			for _, p := range parents {
				releaseUIA(p)
			}
		}()

		var elems []uiaObj
		var nodes []uiaAncestorNode
		cur := el
		for depth := 0; cur != nil && depth < uiaMaxAscentDepth; depth++ {
			var ct int32
			_ = callUIA(cur, uiaElCurrentControlType, uintptr(unsafe.Pointer(&ct)))
			node := uiaAncestorNode{
				ControlType:   ct,
				IsWhole:       uiaWholeControls[ct],
				IsEdit:        ct == uiaCtrlEdit,
				IsKnownAction: uiaActionControls[ct],
			}
			if node.IsWhole || node.IsEdit {
				elems = append(elems, cur)
				nodes = append(nodes, node)
				break
			}
			var r winRect
			if callUIA(cur, uiaElCurrentBoundingRect, uintptr(unsafe.Pointer(&r))) == 0 && r.w() > 0 && r.h() > 0 {
				node.HasBounds = true
				node.X, node.Y, node.W, node.H = float64(r.Left), float64(r.Top), float64(r.w()), float64(r.h())
			}
			node.ActionMethod = probeUIAPressPattern(cur, node.IsKnownAction)
			elems = append(elems, cur)
			nodes = append(nodes, node)
			if node.ActionMethod != "" && node.IsKnownAction {
				break
			}
			var parent uiaObj
			if callUIA(walker, walkerGetParent, uintptr(unsafe.Pointer(cur)), uintptr(unsafe.Pointer(&parent))) != 0 || parent == nil {
				break
			}
			parents = append(parents, parent)
			cur = parent
		}

		idx := pickUIAPressIndex(nodes, pt, limit)
		if idx < 0 || idx >= len(elems) {
			return
		}
		chosen := elems[idx]
		// Scroll virtualized/off-viewport items into view before invoking, matching macOS AXScrollToVisible.
		var scrollItem uiaObj
		if callUIA(chosen, uiaElGetCurrentPatternAs, uiaPatternScrollItem, uintptr(unsafe.Pointer(&iidUIAScrollItem)), uintptr(unsafe.Pointer(&scrollItem))) == 0 && scrollItem != nil {
			_ = callUIA(scrollItem, uiaScrollItemIntoView)
			releaseUIA(scrollItem)
		}
		if m, fired := fireUIAPressPatterns(chosen, nodes[idx].IsKnownAction); fired {
			method, ok = m, true
			in.Point(pt, true)
			in.Point(pt, false)
		}
	})
	return method, ok
}

func probeUIAPressPattern(el uiaObj, isKnownControl bool) string {
	var pat uiaObj
	if callUIA(el, uiaElGetCurrentPatternAs, uiaPatternInvoke, uintptr(unsafe.Pointer(&iidUIAInvoke)), uintptr(unsafe.Pointer(&pat))) == 0 && pat != nil {
		releaseUIA(pat)
		return "uia_invoke"
	}
	pat = nil
	if callUIA(el, uiaElGetCurrentPatternAs, uiaPatternToggle, uintptr(unsafe.Pointer(&iidUIAToggle)), uintptr(unsafe.Pointer(&pat))) == 0 && pat != nil {
		releaseUIA(pat)
		return "uia_toggle"
	}
	pat = nil
	if callUIA(el, uiaElGetCurrentPatternAs, uiaPatternSelectionItem, uintptr(unsafe.Pointer(&iidUIASelectionItem)), uintptr(unsafe.Pointer(&pat))) == 0 && pat != nil {
		releaseUIA(pat)
		return "uia_select"
	}
	if isKnownControl {
		pat = nil
		if callUIA(el, uiaElGetCurrentPatternAs, uiaPatternExpandCollapse, uintptr(unsafe.Pointer(&iidUIAExpandCollapse)), uintptr(unsafe.Pointer(&pat))) == 0 && pat != nil {
			releaseUIA(pat)
			return "uia_expand"
		}
	}
	return ""
}

func fireUIAPressPatterns(el uiaObj, isKnownControl bool) (string, bool) {
	var pat uiaObj
	if callUIA(el, uiaElGetCurrentPatternAs, uiaPatternInvoke, uintptr(unsafe.Pointer(&iidUIAInvoke)), uintptr(unsafe.Pointer(&pat))) == 0 && pat != nil {
		defer releaseUIA(pat)
		if callUIA(pat, uiaInvokeCall) == 0 {
			return "uia_invoke", true
		}
	}
	pat = nil
	if callUIA(el, uiaElGetCurrentPatternAs, uiaPatternToggle, uintptr(unsafe.Pointer(&iidUIAToggle)), uintptr(unsafe.Pointer(&pat))) == 0 && pat != nil {
		defer releaseUIA(pat)
		if callUIA(pat, uiaToggleCall) == 0 {
			return "uia_toggle", true
		}
	}
	pat = nil
	if callUIA(el, uiaElGetCurrentPatternAs, uiaPatternSelectionItem, uintptr(unsafe.Pointer(&iidUIASelectionItem)), uintptr(unsafe.Pointer(&pat))) == 0 && pat != nil {
		defer releaseUIA(pat)
		if callUIA(pat, uiaSelectionItemSelect) == 0 {
			return "uia_select", true
		}
	}
	if isKnownControl {
		pat = nil
		if callUIA(el, uiaElGetCurrentPatternAs, uiaPatternExpandCollapse, uintptr(unsafe.Pointer(&iidUIAExpandCollapse)), uintptr(unsafe.Pointer(&pat))) == 0 && pat != nil {
			defer releaseUIA(pat)
			var state int32
			callUIA(pat, uiaExpandCollapseState, uintptr(unsafe.Pointer(&state)))
			slot := uiaExpandCall
			if state == 1 { // ExpandCollapseState_Expanded
				slot = uiaCollapseCall
			}
			if callUIA(pat, slot) == 0 {
				return "uia_expand", true
			}
		}
	}
	return "", false
}

// TypeAt writes text via UIA ValuePattern when the bound window is a modern
// toolkit (Chromium/Electron/UWP/WinUI3/WPF/Gecko/Qt) where PostMessage(WM_CHAR)
// is ignored. Classic Win32 apps continue using WM_CHAR/WM_PASTE.
func (in *winInput) TypeAt(pt FloatPoint, text string, paste bool) (method string, ok bool, err error) {
	if text == "" || paste || !isModernWindow(in.hwnd) {
		return "", false, nil
	}
	physical(func() {
		if hr, _, _ := procCoInitializeEx.Call(0, 0); hr == 0 || hr == 1 {
			defer procCoUninitialize.Call()
		}
		_, walker, el, cleanup := in.uiaElementAt(pt)
		if el == nil {
			return
		}
		defer cleanup()

		var parents []uiaObj
		defer func() {
			for _, p := range parents {
				releaseUIA(p)
			}
		}()

		cur := el
		for depth := 0; cur != nil && depth < uiaMaxAscentDepth; depth++ {
			var pat uiaObj
			if callUIA(cur, uiaElGetCurrentPatternAs, uiaPatternValue, uintptr(unsafe.Pointer(&iidUIAValue)), uintptr(unsafe.Pointer(&pat))) == 0 && pat != nil {
				var ro int32
				callUIA(pat, uiaValueGetIsReadOnly, uintptr(unsafe.Pointer(&ro)))
				if ro == 0 {
					// Preserve existing text by appending unless empty, matching typing semantics.
					var curBSTR unsafe.Pointer
					existing := ""
					if callUIA(pat, uiaValueGetCurrentValue, uintptr(unsafe.Pointer(&curBSTR))) == 0 && curBSTR != nil {
						existing = bstrString(curBSTR)
						procSysFreeString.Call(uintptr(curBSTR))
					}
					u := utf16.Encode([]rune(existing + text + "\x00"))
					bstr, _, _ := procSysAllocString.Call(uintptr(unsafe.Pointer(&u[0])))
					if bstr != 0 {
						hr := callUIA(pat, uiaValueSetValue, bstr)
						procSysFreeString.Call(bstr)
						if hr == 0 {
							method, ok = "uia_value", true
						}
					}
				}
				releaseUIA(pat)
				if ok {
					return
				}
			}
			var parent uiaObj
			if callUIA(walker, walkerGetParent, uintptr(unsafe.Pointer(cur)), uintptr(unsafe.Pointer(&parent))) != 0 || parent == nil {
				break
			}
			parents = append(parents, parent)
			cur = parent
		}
	})
	return method, ok, nil
}

// ScrollNamed uses UIA ScrollPattern on modern windows when a scrollable
// container is found under pt, falling back to WM_MOUSEWHEEL otherwise.
func (in *winInput) ScrollNamed(pt FloatPoint, dx, dy int) (method string, ok bool, err error) {
	if !isModernWindow(in.hwnd) {
		return "", false, nil
	}
	physical(func() {
		if hr, _, _ := procCoInitializeEx.Call(0, 0); hr == 0 || hr == 1 {
			defer procCoUninitialize.Call()
		}
		_, walker, el, cleanup := in.uiaElementAt(pt)
		if el == nil {
			return
		}
		defer cleanup()

		var parents []uiaObj
		defer func() {
			for _, p := range parents {
				releaseUIA(p)
			}
		}()

		hAmt := uintptr(uiaScrollNoAmount)
		if dx > 0 {
			hAmt = uiaScrollSmallIncrement
		} else if dx < 0 {
			hAmt = uiaScrollSmallDecrement
		}
		vAmt := uintptr(uiaScrollNoAmount)
		if dy < 0 {
			vAmt = uiaScrollSmallIncrement // negative dy = scroll down
		} else if dy > 0 {
			vAmt = uiaScrollSmallDecrement
		}
		steps := max(absInt(dx), absInt(dy))
		if steps > 20 {
			steps = 20
		}

		cur := el
		for depth := 0; cur != nil && depth < uiaMaxAscentDepth; depth++ {
			var pat uiaObj
			if callUIA(cur, uiaElGetCurrentPatternAs, uiaPatternScroll, uintptr(unsafe.Pointer(&iidUIAScroll)), uintptr(unsafe.Pointer(&pat))) == 0 && pat != nil {
				fired := false
				for i := 0; i < steps; i++ {
					if callUIA(pat, uiaScrollCall, hAmt, vAmt) != 0 {
						break
					}
					fired = true
				}
				releaseUIA(pat)
				if fired {
					method, ok = "uia_scroll", true
					return
				}
			}
			var parent uiaObj
			if callUIA(walker, walkerGetParent, uintptr(unsafe.Pointer(cur)), uintptr(unsafe.Pointer(&parent))) != 0 || parent == nil {
				break
			}
			parents = append(parents, parent)
			cur = parent
		}
	})
	return method, ok, nil
}

func bstrString(p unsafe.Pointer) string {
	if p == nil {
		return ""
	}
	n, _, _ := procSysStringLen.Call(uintptr(p))
	if n == 0 || n > 1<<20 {
		return ""
	}
	return windows.UTF16ToString(unsafe.Slice((*uint16)(p), int(n)))
}

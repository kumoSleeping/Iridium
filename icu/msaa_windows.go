//go:build windows

package icu

import (
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	ole32    = windows.NewLazySystemDLL("ole32.dll")
	oleacc   = windows.NewLazySystemDLL("oleacc.dll")
	oleaut32 = windows.NewLazySystemDLL("oleaut32.dll")

	procCoInitializeEx             = ole32.NewProc("CoInitializeEx")
	procCoUninitialize             = ole32.NewProc("CoUninitialize")
	procAccessibleObjectFromWindow = oleacc.NewProc("AccessibleObjectFromWindow")
	procWindowFromAccessibleObject = oleacc.NewProc("WindowFromAccessibleObject")
	procSysFreeString              = oleaut32.NewProc("SysFreeString")
	procSysStringLen               = oleaut32.NewProc("SysStringLen")
)

// IID_IAccessible {618736E0-3C3D-11CF-810C-00AA00389B71}
var iidIAccessible = windows.GUID{Data1: 0x618736E0, Data2: 0x3C3D, Data3: 0x11CF, Data4: [8]byte{0x81, 0x0C, 0x00, 0xAA, 0x00, 0x38, 0x9B, 0x71}}

const (
	objidClient = 0xFFFFFFFC
	vtEmpty     = 0
	vtI4        = 3
	vtDispatch  = 9

	accRelease       = 2
	accParent        = 7
	accRole          = 13
	accDefaultAction = 20
	accLocation      = 22
	accHitTest       = 24
	accDoDefault     = 25
)

// variant is a VARIANT holding VT_I4 or VT_DISPATCH; 24 bytes on 64-bit Windows.
type variant struct {
	VT  uint16
	_   [3]uint16
	Val unsafe.Pointer
	_   uintptr
}

func i4(n int32) variant {
	v := variant{VT: vtI4}
	*(*int32)(unsafe.Pointer(&v.Val)) = n
	return v
}

func (v *variant) i4() int32 { return *(*int32)(unsafe.Pointer(&v.Val)) }

// comObj is a COM interface pointer: its first word is the method table.
type comObj = *struct{ vtbl *[32]uintptr }

func call(o comObj, slot int, args ...uintptr) uintptr {
	r, _, _ := syscall.SyscallN(o.vtbl[slot], append([]uintptr{uintptr(unsafe.Pointer(o))}, args...)...)
	return r
}

// accElem is one MSAA element: an object, or a simple child of it.
type accElem struct {
	obj   comObj
	child int32
}

func (e accElem) v() variant { return i4(e.child) }

// MSAA roles a click means: the control, not text or an image inside it.
var msaaControlRoles = map[int32]bool{
	12: true, 29: true, 30: true, 34: true, 36: true, 37: true, 43: true, 44: true, 45: true,
	56: true, 57: true, 62: true,
}

// A click never means pressing the window, page or pane around a point; one in
// editable text places the caret, which only a mouse message does.
var msaaWholeRoles = map[int32]bool{9: true, 10: true, 14: true, 15: true, 16: true, 42: true}

// Press performs the default action of the control under pt via UIA3 first,
// falling back to MSAA. Implements Presser for backward compatibility.
func (in *winInput) Press(pt FloatPoint) (bool, error) {
	_, ok, err := in.PressNamed(pt)
	return ok, err
}

// pressMSAA performs the MSAA default action of the control under pt in the
// bound window, hit-testing the window's own accessible object (covered or not).
func (in *winInput) pressMSAA(pt FloatPoint) (pressed bool, err error) {
	physical(func() {
		if hr, _, _ := procCoInitializeEx.Call(0, 0); hr == 0 || hr == 1 {
			defer procCoUninitialize.Call()
		}
		h, _, _, cerr := in.childAt(pt)
		if cerr != nil {
			err = cerr
			return
		}
		var root comObj
		if hr, _, _ := procAccessibleObjectFromWindow.Call(uintptr(h), objidClient, uintptr(unsafe.Pointer(&iidIAccessible)), uintptr(unsafe.Pointer(&root))); hr != 0 || root == nil {
			return
		}
		held := []comObj{root}
		defer func() {
			for _, o := range held {
				call(o, accRelease)
			}
		}()
		var hit variant
		x, y := int32(pt.X), int32(pt.Y)
		if call(root, accHitTest, uintptr(x), uintptr(y), uintptr(unsafe.Pointer(&hit))) != 0 {
			return
		}
		cur, ok := elemOf(root, hit, &held)
		if !ok {
			return
		}
		limit := in.window.LogicalW * in.window.LogicalH / 4
		var chosen *accElem
		for depth := 0; depth < uiaMaxAscentDepth; depth++ {
			v := cur.v()
			var role variant
			if call(cur.obj, accRole, uintptr(unsafe.Pointer(&v)), uintptr(unsafe.Pointer(&role))) != 0 || role.VT != vtI4 || msaaWholeRoles[role.i4()] {
				break
			}
			var lx, ly, lw, lh int32
			call(cur.obj, accLocation, uintptr(unsafe.Pointer(&lx)), uintptr(unsafe.Pointer(&ly)), uintptr(unsafe.Pointer(&lw)), uintptr(unsafe.Pointer(&lh)), uintptr(unsafe.Pointer(&v)))
			if float64(lw)*float64(lh) > limit || x < lx-1 || y < ly-1 || x > lx+lw+1 || y > ly+lh+1 {
				break
			}
			var action uintptr
			if call(cur.obj, accDefaultAction, uintptr(unsafe.Pointer(&v)), uintptr(unsafe.Pointer(&action))) == 0 && action != 0 {
				n, _, _ := procSysStringLen.Call(action)
				procSysFreeString.Call(action)
				if n > 0 {
					e := cur
					if msaaControlRoles[role.i4()] {
						chosen = &e
						break
					}
					if chosen == nil {
						chosen = &e
					}
				}
			}
			next, ok := parentOf(cur, &held)
			if !ok {
				break
			}
			cur = next
		}
		if chosen == nil {
			return
		}
		// The control must belong to the bound window or an owned popup/context menu of it.
		var owner windows.HWND
		procWindowFromAccessibleObject.Call(uintptr(unsafe.Pointer(chosen.obj)), uintptr(unsafe.Pointer(&owner)))
		if owner != 0 && !isBoundOrOwnedPopup(owner, in.hwnd, in.window.PID) {
			return
		}
		v := chosen.v()
		pressed = call(chosen.obj, accDoDefault, uintptr(unsafe.Pointer(&v))) == 0
	})
	if pressed {
		in.Point(pt, true)
		in.Point(pt, false)
	}
	return pressed, err
}

// elemOf turns a hit-test or child answer into an element of base.
func elemOf(base comObj, v variant, held *[]comObj) (accElem, bool) {
	switch v.VT {
	case vtI4:
		return accElem{obj: base, child: v.i4()}, true
	case vtDispatch:
		if v.Val == nil {
			return accElem{}, false
		}
		disp := comObj(v.Val)
		*held = append(*held, disp)
		var acc comObj
		if call(disp, 0, uintptr(unsafe.Pointer(&iidIAccessible)), uintptr(unsafe.Pointer(&acc))) != 0 || acc == nil {
			return accElem{}, false
		}
		*held = append(*held, acc)
		return accElem{obj: acc}, true
	}
	return accElem{}, false
}

// parentOf is a simple child's object, or an object's accessible parent.
func parentOf(e accElem, held *[]comObj) (accElem, bool) {
	if e.child != 0 {
		return accElem{obj: e.obj}, true
	}
	var disp unsafe.Pointer
	if call(e.obj, accParent, uintptr(unsafe.Pointer(&disp))) != 0 || disp == nil {
		return accElem{}, false
	}
	return elemOf(nil, variant{VT: vtDispatch, Val: disp}, held)
}

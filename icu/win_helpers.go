package icu

import "strings"

const (
	winStylePopup     = 0x80000000
	winExToolWindow   = 0x00000080
	winExAppWindow    = 0x00040000
	winExNoActivate   = 0x08000000
	winPointerClsName = "IridiumICUPointer"
	uiaMaxAscentDepth = 10
)

// isModernWindowClass reports whether a Win32 class name belongs to Chromium,
// Electron, Edge, UWP/WinUI3, WPF, Gecko, or Qt, where background WM_CHAR /
// WM_LBUTTONDOWN messages are commonly ignored and UIA3 patterns are preferred.
func isModernWindowClass(cls string) bool {
	switch cls {
	case "Chrome_WidgetWin_0", "Chrome_WidgetWin_1", "Chrome_RenderWidgetHostHWND",
		"ApplicationFrameWindow", "Windows.UI.Core.CoreWindow", "WinUIDesktopWin32WindowClass",
		"MozillaWindowClass":
		return true
	}
	if strings.HasPrefix(cls, "HwndWrapper[") || (len(cls) >= 6 && cls[:6] == "HwndWr") {
		return true
	}
	if strings.HasPrefix(cls, "Qt") && strings.Contains(cls, "QWindow") {
		return true
	}
	return false
}

// isWinPopupCandidate reports whether a visible top-level HWND belongs to a bound
// window as an owned popup, context menu (#32768), or dropdown rather than an
// unrelated top-level application window.
func isWinPopupCandidate(cls string, ownedByBound, samePID bool, style, exStyle uintptr) bool {
	if cls == winPointerClsName {
		return false
	}
	if ownedByBound {
		return true
	}
	if !samePID {
		return false
	}
	switch cls {
	case "#32768", "ComboLBox", "DropDown", " SysShadow":
		return cls != " SysShadow"
	}
	if style&winStylePopup != 0 && exStyle&winExAppWindow == 0 &&
		(exStyle&winExToolWindow != 0 || exStyle&winExNoActivate != 0 || strings.HasPrefix(cls, "HwndWrapper[") || strings.HasPrefix(cls, "Chrome_WidgetWin_")) {
		return true
	}
	return false
}

type uiaAncestorNode struct {
	ControlType   int32
	IsWhole       bool
	IsEdit        bool
	IsKnownAction bool
	HasBounds     bool
	X, Y, W, H    float64
	ActionMethod  string
}

// pickUIAPressIndex selects the best ancestor in a UIA parent chain (0 = hit leaf),
// preferring an explicit interactive control (Button, Hyperlink, MenuItem, TabItem, ...)
// over a leaf text/image child while stopping at window/document/edit boundaries or
// oversized containers.
func pickUIAPressIndex(chain []uiaAncestorNode, pt FloatPoint, areaLimit float64) int {
	first := -1
	for i, n := range chain {
		if i >= uiaMaxAscentDepth {
			break
		}
		if n.IsWhole || n.IsEdit {
			break
		}
		if n.HasBounds && n.W > 0 && n.H > 0 {
			if n.W*n.H > areaLimit || pt.X < n.X-1 || pt.Y < n.Y-1 || pt.X > n.X+n.W+1 || pt.Y > n.Y+n.H+1 {
				break
			}
		}
		if n.ActionMethod == "" {
			continue
		}
		if n.IsKnownAction {
			return i
		}
		if first < 0 {
			first = i
		}
	}
	return first
}

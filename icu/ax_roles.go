package icu

const axMaxAscentDepth = 12

// A click on a point never means pressing the page, container, or window around it.
var axWholeRoles = map[string]bool{
	"AXApplication": true, "AXWindow": true, "AXSheet": true, "AXDrawer": true,
	"AXWebArea": true, "AXScrollArea": true, "AXSplitGroup": true, "AXBrowser": true,
	"AXLayoutArea": true, "AXTable": true, "AXOutline": true, "AXList": true,
	"AXToolbar": true, "AXTabGroup": true,
}

// A click in a text field puts the caret where it lands: only a mouse event does that.
var axTextRoles = map[string]bool{
	"AXTextField": true, "AXTextArea": true, "AXComboBox": true,
	"AXSearchField": true, "AXSecureTextField": true,
}

// Controls a click means. Text inside one, or an image, says AXPress too,
// but the control is what the page listens on.
var axControlRoles = map[string]bool{
	"AXLink": true, "AXButton": true, "AXMenuItem": true, "AXMenuBarItem": true, "AXMenuButton": true,
	"AXCheckBox": true, "AXRadioButton": true, "AXPopUpButton": true, "AXDisclosureTriangle": true,
	"AXTab": true, "AXCell": true, "AXRow": true,
}

type axAncestorNode struct {
	Role      string
	HasBounds bool
	X, Y      float64
	W, H      float64
	CanPress  bool
}

// pickAXPressIndex chooses which ancestor in an AXParent chain (starting at the
// hit-tested leaf at index 0) should receive AXPress for a click at pt.
// Returns -1 when no suitable bounded control or pressable leaf exists.
func pickAXPressIndex(chain []axAncestorNode, pt FloatPoint, areaLimit float64) int {
	first := -1
	for i, n := range chain {
		if i >= axMaxAscentDepth {
			break
		}
		if axWholeRoles[n.Role] || axTextRoles[n.Role] {
			break
		}
		if n.HasBounds {
			if n.W*n.H > areaLimit || pt.X < n.X-1 || pt.Y < n.Y-1 || pt.X > n.X+n.W+1 || pt.Y > n.Y+n.H+1 {
				break
			}
		}
		if !n.CanPress || !n.HasBounds {
			continue
		}
		if axControlRoles[n.Role] {
			return i
		}
		if first < 0 {
			first = i
		}
	}
	return first
}

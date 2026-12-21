package icu

import "testing"

func TestPickAXPressIndex(t *testing.T) {
	pt := FloatPoint{X: 200, Y: 300}
	const limit = 250000.0

	cases := []struct {
		name  string
		chain []axAncestorNode
		want  int
	}{
		{
			name: "prefers enclosing AXLink over leaf AXStaticText",
			chain: []axAncestorNode{
				{Role: "AXStaticText", HasBounds: true, X: 190, Y: 292, W: 60, H: 18, CanPress: true},
				{Role: "AXLink", HasBounds: true, X: 185, Y: 288, W: 90, H: 24, CanPress: true},
			},
			want: 1,
		},
		{
			name: "skips geometry-less leaf to reach bounded AXButton parent",
			chain: []axAncestorNode{
				{Role: "AXStaticText", HasBounds: false, CanPress: false},
				{Role: "AXGroup", HasBounds: false, CanPress: false},
				{Role: "AXButton", HasBounds: true, X: 180, Y: 280, W: 80, H: 36, CanPress: true},
			},
			want: 2,
		},
		{
			name: "reaches deeply nested control past 5 wrappers",
			chain: []axAncestorNode{
				{Role: "AXStaticText", HasBounds: true, X: 195, Y: 295, W: 20, H: 14, CanPress: false},
				{Role: "AXGroup", HasBounds: true, X: 190, Y: 290, W: 50, H: 22, CanPress: false},
				{Role: "AXGroup", HasBounds: true, X: 188, Y: 288, W: 60, H: 26, CanPress: false},
				{Role: "AXGroup", HasBounds: true, X: 186, Y: 286, W: 70, H: 30, CanPress: false},
				{Role: "AXGroup", HasBounds: true, X: 184, Y: 284, W: 80, H: 32, CanPress: false},
				{Role: "AXGroup", HasBounds: true, X: 182, Y: 282, W: 90, H: 34, CanPress: false},
				{Role: "AXRadioButton", HasBounds: true, X: 180, Y: 280, W: 120, H: 38, CanPress: true},
			},
			want: 6,
		},
		{
			name: "rejects empty AXToolbar and AXTabGroup background even when advertising AXPress",
			chain: []axAncestorNode{
				{Role: "AXToolbar", HasBounds: true, X: 78, Y: 80, W: 206, H: 788, CanPress: true},
				{Role: "AXWindow", HasBounds: true, X: 72, Y: 38, W: 1329, H: 836, CanPress: false},
			},
			want: -1,
		},
		{
			name: "rejects text entry fields so mouse click places caret",
			chain: []axAncestorNode{
				{Role: "AXSearchField", HasBounds: true, X: 150, Y: 285, W: 240, H: 30, CanPress: true},
			},
			want: -1,
		},
		{
			name: "stops when ancestor exceeds quarter-window area limit",
			chain: []axAncestorNode{
				{Role: "AXStaticText", HasBounds: true, X: 195, Y: 295, W: 40, H: 16, CanPress: false},
				{Role: "AXGroup", HasBounds: true, X: 0, Y: 0, W: 800, H: 600, CanPress: true},
				{Role: "AXButton", HasBounds: true, X: 180, Y: 280, W: 80, H: 36, CanPress: true},
			},
			want: -1,
		},
	}

	for _, tc := range cases {
		if got := pickAXPressIndex(tc.chain, pt, limit); got != tc.want {
			t.Errorf("%s: pickAXPressIndex() = %d, want %d", tc.name, got, tc.want)
		}
	}
}

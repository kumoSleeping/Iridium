//go:build darwin

package icu

import "testing"

func TestVDisplayNeedsConfig(t *testing.T) {
	main := cgRect{X: 0, Y: 0, W: 1440, H: 900}
	cases := []struct {
		name     string
		mirrored bool
		cur      cgRect
		want     bool
	}{
		{"already extended right", false, cgRect{X: 1440, Y: 0, W: 1600, H: 1000}, false},
		{"already extended left", false, cgRect{X: -1600, Y: 0, W: 1600, H: 1000}, false},
		{"mirrored even if non-overlapping", true, cgRect{X: 1440, Y: 0, W: 1600, H: 1000}, true},
		{"overlapping main origin", false, cgRect{X: 0, Y: 0, W: 1600, H: 1000}, true},
		{"partially overlapping main", false, cgRect{X: 1000, Y: 0, W: 1600, H: 1000}, true},
		{"zero bounds", false, cgRect{}, true},
	}
	for _, tc := range cases {
		if got := vdisplayNeedsConfig(tc.mirrored, tc.cur, main); got != tc.want {
			t.Errorf("%s: vdisplayNeedsConfig(%v, %+v, %+v) = %v, want %v", tc.name, tc.mirrored, tc.cur, main, got, tc.want)
		}
	}
}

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

func TestPickVirtualDisplaySerial(t *testing.T) {
	v, m := virtualDisplayVendorID, virtualDisplayProductID
	s1 := virtualDisplaySerialBase
	cases := []struct {
		name   string
		active []displayIdentity
		want   uint32
	}{
		{"empty active list", nil, s1},
		{"other vendor ignores slot 1", []displayIdentity{{Vendor: 0x0610, Model: 0xa042, Serial: s1}}, s1},
		{"other model ignores slot 1", []displayIdentity{{Vendor: v, Model: 0x9999, Serial: s1}}, s1},
		{"slot 1 taken returns slot 2", []displayIdentity{{Vendor: v, Model: m, Serial: s1}}, s1 + 1},
		{"fills lowest gap", []displayIdentity{{Vendor: v, Model: m, Serial: s1}, {Vendor: v, Model: m, Serial: s1 + 2}}, s1 + 1},
		{"slots 1 and 2 taken returns slot 3", []displayIdentity{{Vendor: v, Model: m, Serial: s1}, {Vendor: v, Model: m, Serial: s1 + 1}}, s1 + 2},
	}
	for _, tc := range cases {
		if got := pickVirtualDisplaySerial(tc.active, m); got != tc.want {
			t.Errorf("%s: pickVirtualDisplaySerial(%+v, %#x) = %#x, want %#x", tc.name, tc.active, m, got, tc.want)
		}
	}
}

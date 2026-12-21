package icu

import "testing"

func TestResolveVirtualDisplaySpec(t *testing.T) {
	retinaMain := mainDisplayMode{
		LogicalW:    1710,
		LogicalH:    1112,
		PixelW:      3420,
		PixelH:      2224,
		RefreshRate: 60,
		SizeMMW:     290.5,
		SizeMMH:     188.9,
	}
	nonRetinaMain := mainDisplayMode{
		LogicalW:    1920,
		LogicalH:    1080,
		PixelW:      1920,
		PixelH:      1080,
		RefreshRate: 120,
		SizeMMW:     527,
		SizeMMH:     296,
	}

	cases := []struct {
		name     string
		reqW     int
		reqH     int
		reqHiDPI bool
		main     mainDisplayMode
		want     virtualDisplaySpec
	}{
		{
			name: "omitted size matches Retina main display",
			main: retinaMain,
			want: virtualDisplaySpec{
				ModeW: 1710, ModeH: 1112,
				MaxPixelW: 3420, MaxPixelH: 2224,
				HiDPI: true, RefreshRate: 60,
				SizeMMW: 290.5, SizeMMH: 188.9,
			},
		},
		{
			name: "omitted size matches 1x main display and refresh rate",
			main: nonRetinaMain,
			want: virtualDisplaySpec{
				ModeW: 1920, ModeH: 1080,
				MaxPixelW: 1920, MaxPixelH: 1080,
				HiDPI: false, RefreshRate: 120,
				SizeMMW: 527, SizeMMH: 296,
			},
		},
		{
			name:     "omitted size with explicit hidpi upgrades 1x main backing to 2x",
			reqHiDPI: true,
			main:     nonRetinaMain,
			want: virtualDisplaySpec{
				ModeW: 1920, ModeH: 1080,
				MaxPixelW: 3840, MaxPixelH: 2160,
				HiDPI: true, RefreshRate: 120,
				SizeMMW: 527, SizeMMH: 296,
			},
		},
		{
			name: "omitted size with zero refresh and zero mm falls back to 60Hz and 0.35mm",
			main: mainDisplayMode{LogicalW: 1440, LogicalH: 900, PixelW: 2880, PixelH: 1800},
			want: virtualDisplaySpec{
				ModeW: 1440, ModeH: 900,
				MaxPixelW: 2880, MaxPixelH: 1800,
				HiDPI: true, RefreshRate: 60,
				SizeMMW: 504, SizeMMH: 315,
			},
		},
		{
			name: "omitted size falls back to 1600x1000 when main mode unavailable",
			main: mainDisplayMode{},
			want: virtualDisplaySpec{
				ModeW: 1600, ModeH: 1000,
				MaxPixelW: 1600, MaxPixelH: 1000,
				HiDPI: false, RefreshRate: 60,
				SizeMMW: 560, SizeMMH: 350,
			},
		},
		{
			name: "explicit width and height keep requested 1x mode",
			reqW: 1600, reqH: 1000, reqHiDPI: false,
			main: retinaMain,
			want: virtualDisplaySpec{
				ModeW: 1600, ModeH: 1000,
				MaxPixelW: 1600, MaxPixelH: 1000,
				HiDPI: false, RefreshRate: 60,
				SizeMMW: 560, SizeMMH: 350,
			},
		},
		{
			name: "explicit width, height, and hidpi double max pixels",
			reqW: 1600, reqH: 1000, reqHiDPI: true,
			main: retinaMain,
			want: virtualDisplaySpec{
				ModeW: 1600, ModeH: 1000,
				MaxPixelW: 3200, MaxPixelH: 2000,
				HiDPI: true, RefreshRate: 60,
				SizeMMW: 560, SizeMMH: 350,
			},
		},
		{
			name: "only width passed fills default height without matching main",
			reqW: 1280, reqH: 0, reqHiDPI: false,
			main: retinaMain,
			want: virtualDisplaySpec{
				ModeW: 1280, ModeH: 1000,
				MaxPixelW: 1280, MaxPixelH: 1000,
				HiDPI: false, RefreshRate: 60,
				SizeMMW: 448, SizeMMH: 350,
			},
		},
	}

	for _, tc := range cases {
		got := resolveVirtualDisplaySpec(tc.reqW, tc.reqH, tc.reqHiDPI, tc.main)
		if got != tc.want {
			t.Errorf("%s: resolveVirtualDisplaySpec(%d, %d, %v, %+v) = %+v, want %+v",
				tc.name, tc.reqW, tc.reqH, tc.reqHiDPI, tc.main, got, tc.want)
		}
	}
}

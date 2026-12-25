package icu

import (
	"math"
	"slices"
)

type area struct{ x1, y1, x2, y2 float64 }

func (a area) and(b area) (area, bool) {
	c := area{math.Max(a.x1, b.x1), math.Max(a.y1, b.y1), math.Min(a.x2, b.x2), math.Min(a.y2, b.y2)}
	return c, c.x1 < c.x2 && c.y1 < c.y2
}

// minus is what of a lies outside b, in up to four parts.
func (a area) minus(b area) []area {
	in, ok := a.and(b)
	if !ok {
		return []area{a}
	}
	var out []area
	for _, p := range []area{
		{a.x1, a.y1, a.x2, in.y1},
		{a.x1, in.y2, a.x2, a.y2},
		{a.x1, in.y1, in.x1, in.y2},
		{in.x2, in.y1, a.x2, in.y2},
	} {
		if p.x1 < p.x2 && p.y1 < p.y2 {
			out = append(out, p)
		}
	}
	return out
}

func windowArea(w Window) area {
	return area{w.OriginX, w.OriginY, w.OriginX + w.LogicalW, w.OriginY + w.LogicalH}
}

// covered reports whether nothing of w shows on displays: the windows in front of
// it take up all its room there. wins are the windows on the screen, front first.
func covered(wins []Window, w Window, displays []Display) bool {
	var left []area
	for _, d := range displays {
		if a, ok := windowArea(w).and(area{d.OriginX, d.OriginY, d.OriginX + d.LogicalW, d.OriginY + d.LogicalH}); ok {
			left = append(left, a)
		}
	}
	for _, front := range wins {
		if front.ID == w.ID {
			return len(displays) > 0 && len(left) == 0
		}
		var rest []area
		for _, a := range left {
			rest = append(rest, a.minus(windowArea(front))...)
		}
		left = rest
	}
	return false
}

// passed are those of above, the windows once in front of w, that w has come before since
// and covers in part, front first. now are the windows on the screen, front first.
func passed(above, now []Window, w Window) []Window {
	at := slices.IndexFunc(now, func(n Window) bool { return n.ID == w.ID })
	if at < 0 {
		return nil
	}
	var out []Window
	for _, a := range above {
		i := slices.IndexFunc(now, func(n Window) bool { return n.ID == a.ID && n.PID == a.PID })
		if i < at || a.PID == w.PID {
			continue // gone, or still in front, or the app's own business
		}
		if _, over := windowArea(now[i]).and(windowArea(now[at])); over {
			out = append(out, now[i])
		}
	}
	return out
}

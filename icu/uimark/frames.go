package uimark

import "image"

// Pair near-horizontal runs, then check both vertical sides. This works
// even when a compressed or rounded corner breaks the outline.
func (m mask) frames() []candidate {
	type run struct{ x, end, y int }
	var runs []run
	var frames []candidate
	s := m.stride
	for y := 0; y < len(m.pix)/s-2; y++ {
		line := m.pix[(y+1)*s+1 : (y+2)*s-1]
		for i := 0; i < len(line); i++ {
			if line[i]&horizontal == 0 {
				continue
			}
			x := i
			for j := i + 1; j < len(line) && (j == i+1 || i-x >= 30 && j-i <= 4); j++ {
				if line[j]&horizontal != 0 {
					i = j
				}
			}
			if i-x < 14 {
				continue
			}
			mid := (y+1)*s + (x+i)/2 + 1
			if m.pix[mid-s]&horizontal != 0 && i-x < 80 {
				continue
			}
			// Bound matching work even on heavily patterned images.
			for j := len(runs) - 1; j >= max(0, len(runs)-512); j-- {
				top := runs[j]
				height := y - top.y
				if height > min(250, (i-x)*2) {
					break
				}
				if height < 13 || abs(top.x-x) > 9 || abs(top.end-i) > 9 {
					continue
				}
				left := m.wall(min(x, top.x), top.y, y, -1)
				right := m.wall(max(i, top.end), top.y, y, 1)
				// A compressed input can lose one of its short sides.
				if i-x >= 6*height {
					if left < 0 && right >= 0 {
						left = min(x, top.x)
					}
					if right < 0 && left >= 0 {
						right = max(i, top.end)
					}
				}
				if left < 0 || right-left < 13 {
					continue
				}
				r := image.Rect(left, top.y, right+1, y+1)
				if m.fits(r) && (m.flat(r.Inset(-2), 7) || m.flat(r.Inset(-4), 8) || m.flat(r.Inset(-8), 8)) && (m.flat(r.Inset(3), 5) || m.noStrong(r.Inset(3), 8)) {
					frames = append(frames, candidate{r, 100 + min(r.Dy(), 32)})
					break
				}
			}
			runs = append(runs, run{x, i, y})
		}
	}
	return frames
}

func abs(x int) int { return max(x, -x) }

// A rounded corner moves the end of the horizontal run inwards.
func (m mask) wall(x, top, bot, dir int) int {
	pad := min(8, (bot-top)/5)
	for d := -2; d <= 12; d++ {
		col := x + d*dir
		if col < 0 || col >= m.stride-2 {
			continue
		}
		n := 0
		for y := top + pad; y <= bot-pad; y++ {
			if m.pix[(y+1)*m.stride+col+1]&vertical != 0 {
				n++
			}
		}
		if n*5 >= (bot-top+1-2*pad)*3 {
			return col
		}
	}
	return -1
}

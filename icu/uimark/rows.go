package uimark

import (
	"cmp"
	"slices"
)

// A dense table can use up the entire budget on small numeric cells.
// Treat repeated aligned text columns as one target per row. Framed controls
// are handled separately.
func compactRows(boxes []candidate) []candidate {
	var cells []candidate
	out := boxes[:0]
	for _, b := range boxes {
		if b.Dy() <= 18 {
			cells = append(cells, b)
		} else {
			out = append(out, b)
		}
	}
	mid := func(b candidate) int { return b.Min.Y + b.Dy()/2 }
	slices.SortStableFunc(cells, func(a, b candidate) int { return cmp.Compare(mid(a), mid(b)) })
	var rows [][]candidate
	for len(cells) > 0 {
		n := 1
		for n < len(cells) && mid(cells[n])-mid(cells[0]) <= 4 {
			n++
		}
		row := cells[:n]
		cells = cells[n:]
		slices.SortStableFunc(row, func(a, b candidate) int { return cmp.Compare(a.Min.X, b.Min.X) })
		for len(row) > 0 {
			n := 1
			for n < len(row) && row[n].Min.X-row[n-1].Max.X < 104 {
				n++
			}
			if n >= 3 && row[n-1].Max.X-row[0].Min.X >= 128 {
				rows = append(rows, row[:n])
			} else {
				out = append(out, row[:n]...)
			}
			row = row[n:]
		}
	}
	for i, row := range rows {
		// Dense paragraphs and terminal output are more useful by line.
		span := row[len(row)-1].Max.X - row[0].Min.X
		width, widestGap := 0, 0
		for j, c := range row {
			width += c.Dx()
			if j > 0 {
				widestGap = max(widestGap, c.Min.X-row[j-1].Max.X)
			}
		}
		combine := width*3 >= span*2 && widestGap < 32
		for j := max(i-2, 0); j < min(i+3, len(rows)); j++ {
			dy := mid(row[0]) - mid(rows[j][0])
			if i == j || abs(dy) > 30 {
				continue
			}
			hits := 0
			for _, a := range row {
				for _, b := range rows[j] {
					if abs(a.Min.X-b.Min.X) <= 3 || abs(a.Max.X-b.Max.X) <= 3 {
						hits++
						break
					}
				}
			}
			if hits >= 4 {
				combine = true
				break
			}
		}
		if !combine {
			out = append(out, row...)
			continue
		}
		r := row[0].Rectangle
		for _, c := range row[1:] {
			r = r.Union(c.Rectangle)
		}
		out = append(out, candidate{r, 54})
	}
	return out
}

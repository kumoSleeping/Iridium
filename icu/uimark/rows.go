package uimark

import (
	"cmp"
	"slices"
)

// Of the rows of a table without frames, only the first cell has a mark, and what looks like
// something to press (innards.cells): the numbers beside it would drown them.
func compactRows(boxes []candidate, in innards, m mask) []candidate {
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
			if n >= 2 && row[n-1].Max.X-row[0].Min.X >= 96 {
				rows = append(rows, row[:n])
			} else {
				out = append(out, row[:n]...)
			}
			row = row[n:]
		}
	}
	for i, row := range rows {
		span := row[len(row)-1].Max.X - row[0].Min.X
		widestGap := 0
		for j, c := range row[1:] {
			widestGap = max(widestGap, c.Min.X-row[j].Max.X)
		}
		combine := false
		alignedRows := 0
		for j := max(i-3, 0); j < min(i+4, len(rows)); j++ {
			dy := mid(row[0]) - mid(rows[j][0])
			if i == j || abs(dy) > 76 {
				continue
			}
			hits := 0
			for _, a := range row {
				for _, b := range rows[j] {
					if abs(a.Min.X-b.Min.X) <= 4 || abs(a.Max.X-b.Max.X) <= 4 {
						hits++
						break
					}
				}
			}
			if len(row) >= 3 && span >= 128 && abs(dy) <= 30 && hits >= 4 {
				combine = true
				break
			}
			if widestGap < 96 && abs(dy) >= 8 && hits >= 2 && abs(row[0].Min.X-rows[j][0].Min.X) <= 28 {
				alignedRows++
				if alignedRows >= 2 {
					combine = true
					break
				}
			}
		}
		if !combine {
			out = append(out, row...)
			continue
		}
		for _, k := range in.cells(rects(row), nil, m) {
			out = append(out, candidate{k, 54})
		}
	}
	return out
}

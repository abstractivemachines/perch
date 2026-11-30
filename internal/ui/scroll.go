package ui

import "slices"

// Scroll in visible steps. Pinned headers can make several source offsets
// display exactly the same viewport; those offsets must not consume input.
func (m *model) scrollDiff(delta int) {
	if delta == 0 {
		return
	}
	_, height := m.paneHeights()
	direction, steps := 1, delta
	if steps < 0 {
		direction, steps = -1, -steps
	}
	limit := m.diffRowCount()
	origin := 0
	var rows []diffRow
	if len(m.stream) == 0 {
		rows = m.renderRows()
	} else {
		// At most three pinned rows can be skipped per visible step. Restrict
		// formatting to nearby sections even when many distant previews are cached.
		rows, origin = m.streamWindow(max(0, m.scroll-4*steps), m.scroll+4*steps+height+3)
	}
	for range steps {
		previous := m.scroll
		for {
			next := m.scroll + direction
			if next < 0 || next >= limit {
				return
			}
			m.scroll = next
			if !sameDiffViewport(rows, previous-origin, next-origin, height) {
				break
			}
		}
	}
}

func sameDiffViewport(rows []diffRow, a, b, height int) bool {
	startA, pinnedA := diffViewport(rows, a, height)
	startB, pinnedB := diffViewport(rows, b, height)
	rowAt := func(start int, pinned []diffRow, line int) (diffRow, bool) {
		if line < len(pinned) {
			return pinned[line], true
		}
		i := start + line - len(pinned)
		if i >= len(rows) {
			return diffRow{}, false
		}
		return rows[i], true
	}
	for line := 0; line < height; line++ {
		left, hasLeft := rowAt(startA, pinnedA, line)
		right, hasRight := rowAt(startB, pinnedB, line)
		if hasLeft != hasRight || left != right {
			return false
		}
	}
	return true
}

func (m model) displayedDiffRows(scroll, height int) []diffRow {
	m.scroll = scroll
	rows, local := m.diffViewportRows(height)
	start, pinned := diffViewport(rows, local, height)
	shown := append([]diffRow{}, pinned...)
	shown = append(shown, rows[start:min(len(rows), start+max(0, height-len(shown)))]...)
	return shown
}

// Hunk/file positions are indexed during preparation; distant cached files
// need no formatting to locate the next destination.
func (m *model) jumpDiffHunk(direction int) {
	_, height := m.paneHeights()
	before := m.displayedDiffRows(m.scroll, height)
	jump := func(at int) bool {
		if (direction > 0 && at <= m.scroll) || (direction < 0 && at >= m.scroll) {
			return false
		}
		if slices.Equal(before, m.displayedDiffRows(at, height)) {
			return false
		}
		m.scroll = at
		return true
	}
	if len(m.stream) == 0 {
		rows := m.renderRows()
		for i := m.scroll + direction; i >= 0 && i < len(rows); i += direction {
			if rows[i].hunk && jump(i) {
				return
			}
		}
		return
	}
	first, _ := m.streamLocation(m.scroll)
	base := 0
	for i := 0; i < first; i++ {
		base += m.streamSectionHeight(i)
	}
	for i := first; i >= 0 && i < len(m.stream); i += direction {
		section := m.stream[i]
		candidates := []int{base}
		if section.ready && section.err == "" && section.prepared != nil {
			for _, offset := range section.prepared.plans[m.streamShape()].hunks {
				candidates = append(candidates, base+1+offset)
			}
		}
		if direction < 0 {
			slices.Reverse(candidates)
		}
		for _, at := range candidates {
			if jump(at) {
				return
			}
		}
		if direction > 0 {
			base += m.streamSectionHeight(i)
		} else if i > 0 {
			base -= m.streamSectionHeight(i - 1)
		}
	}
}

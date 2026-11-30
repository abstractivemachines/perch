package ui

import (
	tea "charm.land/bubbletea/v2"
	"strings"
	"testing"
)

func TestDiffScrollMovesOnFirstInput(t *testing.T) {
	for _, input := range []string{"down", "wheel"} {
		t.Run(input, func(t *testing.T) {
			m := streamModel()
			m.focus = 2
			before := strings.Join(m.diffLines(12), "\n")
			var msg tea.Msg = tea.KeyPressMsg{Code: tea.KeyDown}
			if input == "wheel" {
				p := m.geometry()[2]
				msg = tea.MouseWheelMsg{X: p.x + 2, Y: p.y + 2, Button: tea.MouseWheelDown}
			}
			next, _ := m.Update(msg)
			got := next.(model)
			if before == strings.Join(got.diffLines(12), "\n") {
				t.Fatal("first scroll input was consumed by pinned headers without moving the visible diff")
			}
		})
	}
}

func TestDiffScrollSkipsDuplicatePinnedViewsInBothDirections(t *testing.T) {
	for _, split := range []bool{false, true} {
		for _, height := range []int{2, 3, 4, 12, 25} {
			m := streamModel()
			m.split = split
			m.stacked = false
			m.height = height + 8
			for at := 0; at < m.diffRowCount(); at++ {
				for _, step := range []int{-1, 1} {
					before := m
					m.scroll = at
					before.scroll = at
					old := strings.Join(before.diffLines(height), "\n")
					edge := before
					if step < 0 {
						edge.scroll = 0
					} else {
						edge.scroll = m.diffRowCount() - 1
					}
					edgeView := strings.Join(edge.diffLines(height), "\n")
					m.scrollDiff(step)
					if old == strings.Join(m.diffLines(height), "\n") && old != edgeView {
						t.Fatalf("stuck: split=%v height=%d scroll=%d step=%d -> %d", split, height, at, step, m.scroll)
					}
				}
			}
		}
	}
}

func TestStreamFileDividersShareNavigationGeometry(t *testing.T) {
	m := streamModel()
	for shape := 0; shape < 4; shape++ {
		m.split = shape&1 != 0
		m.unfold = shape&2 != 0
		rows := m.renderRows()
		if len(rows) != m.diffRowCount() {
			t.Fatal("file spacing differs between rendering and navigation")
		}
		dividers := 0
		for i, row := range rows {
			if !row.fileDivider {
				continue
			}
			dividers++
			if i == 0 || i+2 >= len(rows) || !rows[i-1].fileSpacer || !rows[i+1].fileSpacer || !rows[i+2].fileHeader {
				t.Fatal("file divider is missing its surrounding spacing")
			}
			for _, width := range []int{1, 65, 160} {
				line := renderDiffRow(row, width)
				if strings.Count(line, "─") != width {
					t.Fatal("divider did not fill pane width")
				}
			}
		}
		if dividers != len(m.stream)-1 {
			t.Fatal("unexpected divider before first file or after last file")
		}
		for index := range m.stream {
			m.jumpToDiffFile(index)
			if !rows[m.scroll].fileHeader || rows[m.scroll].fileIndex != index {
				t.Fatal("file link landed on spacer rather than its header")
			}
		}
	}
}

func TestVirtualDiffWindowMatchesCompleteStream(t *testing.T) {
	m := streamModel()
	for _, split := range []bool{false, true} {
		for _, unfold := range []bool{false, true} {
			m.split, m.unfold = split, unfold
			full := m.renderRows()
			for _, height := range []int{1, 2, 3, 4, 12, 30} {
				for scroll := range full {
					start, pinned := diffViewport(full, scroll, height)
					expected := append([]diffRow{}, pinned...)
					expected = append(expected, full[start:min(len(full), start+max(0, height-len(expected)))]...)
					actual := m.displayedDiffRows(scroll, height)
					if len(actual) != len(expected) {
						t.Fatalf("viewport length: split=%v unfold=%v height=%d scroll=%d", split, unfold, height, scroll)
					}
					for i := range actual {
						// Gutter widths included: the window must size the gutter
						// like the complete stream so columns stay put while scrolling.
						a, b := actual[i], expected[i]
						if a != b {
							t.Fatalf("virtual viewport differs at scroll=%d row=%d height=%d", scroll, i, height)
						}
					}
				}
			}
		}
	}
}

package ui

import (
	tea "charm.land/bubbletea/v2"
	"github.com/abstractivemachines/branchwatch/internal/monitor"
	"path/filepath"
	"strings"
	"testing"
)

func TestReviewExplicitOtherHistory(t *testing.T) {
	m := historyFixture(t)
	root := m.current().Path
	m.opts.Paths = []string{root}
	m.snapshot.Repositories[0].Ownership.Group = "other"
	m.snapshot.Repositories[0].InventoryOnly = false
	m.recordActivity([]string{filepath.Join(root, "file.txt")})
	if len(m.historyRecords) == 0 {
		t.Fatal("fixture missing records")
	}
	if len(m.historyRows()) == 0 {
		t.Fatal("explicitly monitored repository has recorded activity, but its history is hidden")
	}
}
func TestReviewWorktreeHistoryAction(t *testing.T) {
	m := historyFixture(t)
	m.recordActivity([]string{filepath.Join(m.current().Path, "file.txt")})
	seen := map[string]bool{}
	for i := 0; i < 200; i++ {
		rows := m.historyRows()
		if len(rows) < 2 {
			t.Fatal("fixture missing tree")
		}
		seen[rows[1].record.Action] = true
	}
	if len(seen) != 1 || !seen["updated"] {
		t.Fatalf("worktree action is chosen nondeterministically from file actions: %v", seen)
	}
}
func TestReviewEndBeforeLastFileLoad(t *testing.T) {
	m := streamModel()
	m.focus = 2
	m.stream[2].ready = false
	m.stream[2].diff = monitor.Diff{}
	m.stream[2].prepared = nil
	m.stream[2].heights = [4]int{}
	next, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyEnd})
	m = next.(model)
	defer cancelModel(m)
	text := "@@ -1,100 +1,100 @@\n" + strings.Repeat("-old\n", 100) + strings.Repeat("+new\n", 100)
	p := prepareDiff(text, "sub/c.txt")
	heights := [4]int{}
	for shape := range heights {
		heights[shape] = len(p.rows(shape&1 != 0, 0, shape&2 == 0))
	}
	next, _ = m.Update(diffMsg{generation: m.generation, key: m.loadingKey, diff: monitor.Diff{Text: text}, prepared: p, heights: heights})
	m = next.(model)
	if m.scroll != m.diffRowCount()-1 {
		t.Fatalf("End landed near start after lazy read: scroll=%d total=%d anchor=%+v", m.scroll, m.diffRowCount(), m.diffAnchor())
	}
}

func TestReviewEvictedPlaceholderScroll(t *testing.T) {
	m := streamModel()
	m.focus = 2
	m.stream[1].ready = false
	m.stream[1].diff = monitor.Diff{}
	m.stream[1].prepared = nil
	m.stream[1].heights = [4]int{1000, 1000, 1000, 1000}
	m.file = 1
	m.jumpToDiffFile(1)
	m.syncDiffSelection()
	before := m.scroll
	m.scrollDiff(1)
	if m.scroll-before > 4 {
		t.Fatalf("single Down skipped unknown cached content: before=%d after=%d delta=%d", before, m.scroll, m.scroll-before)
	}
}

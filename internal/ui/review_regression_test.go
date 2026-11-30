package ui

import (
	tea "charm.land/bubbletea/v2"
	"github.com/abstractivemachines/branchwatch/internal/monitor"
	"github.com/charmbracelet/x/ansi"
	"strings"
	"testing"
)

func TestAdversarialResizeKeepsDiffVisible(t *testing.T) {
	m := testModel()
	m.width = 100
	m.paused = true
	m.focus = 2
	m.diff.Text = "@@ -1,40 +1,40 @@\n" + strings.Repeat("-old\n", 40) + strings.Repeat("+new\n", 40)
	m.scroll = len(m.renderRows()) - 1
	next, _ := m.Update(tea.WindowSizeMsg{Width: 160, Height: 30})
	m = next.(model)
	if len(m.diffLines(20)) == 0 {
		t.Fatalf("diff disappears after resize: scroll=%d rows=%d", m.scroll, len(m.renderRows()))
	}
}
func TestAdversarialExpandKeepsDiffVisible(t *testing.T) {
	m := testModel()
	m.width = 100
	m.paused = true
	m.focus = 2
	m.diff.Text = "@@ -1,40 +1,40 @@\n" + strings.Repeat("-old\n", 40) + strings.Repeat("+new\n", 40)
	m.scroll = len(m.renderRows()) - 1
	next, _ := m.Update(tea.KeyPressMsg{Code: 'f'})
	m = next.(model)
	if len(m.diffLines(20)) == 0 {
		t.Fatalf("diff disappears after expand: scroll=%d rows=%d", m.scroll, len(m.renderRows()))
	}
}
func TestAdversarialPageDownDoesNotSkipStackedDiffRows(t *testing.T) {
	m := testModel()
	m.stacked = true
	m.focus = 2
	m.split = false
	m.unfold = true
	m.diff.Text = "@@ -1,100 +1,100 @@\n" + strings.Repeat(" context\n", 100)
	lines := strings.Split(ansi.Strip(m.View().Content), "\n")
	visible := 0
	for _, line := range lines {
		if strings.Contains(line, "context") {
			visible++
		}
	}
	next, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyPgDown})
	m = next.(model)
	if m.scroll > visible+1 {
		t.Fatalf("PageDown skips unseen rows: step=%d visible including heading=%d", m.scroll, visible+1)
	}
}
func TestAdversarialTabRevealsFocusedPane(t *testing.T) {
	m := testModel()
	m.full = true
	m.focus = 2
	next, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	m = next.(model)
	if m.focus == 0 && !strings.Contains(ansi.Strip(m.View().Content), "1 WORKTREES") {
		t.Fatal("Tab focuses hidden worktrees while full diff remains on screen")
	}
}
func TestAdversarialHelpDoesNotChangeHiddenSelection(t *testing.T) {
	m := testModel()
	m.help = true
	m.focus = 1
	m.snapshot.Repositories[0].Worktrees[0].Status.Changes = append(m.changes(), monitor.Change{Path: "next.txt", Index: ".", Worktree: "M"})
	next, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	m = next.(model)
	if m.file != 0 {
		t.Fatal("Down while help is open changed hidden file selection")
	}
}
func TestHelpCanScrollToLastBindingInSmallTerminal(t *testing.T) {
	m := testModel()
	m.height, m.help = 12, true
	next, _ := m.Update(tea.KeyPressMsg{Code: 'G'})
	m = next.(model)
	if !strings.Contains(ansi.Strip(m.View().Content), "Upstream comparisons use cached refs") {
		t.Fatal("bottom of help is inaccessible")
	}
}

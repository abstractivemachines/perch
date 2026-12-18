package ui

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/abstractivemachines/perch/internal/monitor"
	"github.com/charmbracelet/x/ansi"
)

func testModel() model {
	status := &monitor.Status{Unstaged: 1, Changes: []monitor.Change{{Path: "file.txt", Index: ".", Worktree: "M", Kind: "tracked"}}}
	worktree := monitor.Worktree{Path: "/repo", Branch: "main", Status: status}
	repo := monitor.Repository{Path: "/repo", Worktrees: []monitor.Worktree{worktree}}
	return model{
		ctx: context.Background(), opts: Options{Interval: time.Second},
		width: 160, height: 30, split: true,
		snapshot:   monitor.Snapshot{Complete: true, ObservedAt: time.Now(), Repositories: []monitor.Repository{repo}},
		rows:       []worktreeRow{{0, 0}},
		changeMemo: &changesMemo{},
		diff:       monitor.Diff{Text: "--- a/file\n+++ b/file\n@@ -1,2 +1,2 @@\n-old\n+new\n context\n"},
	}
}

func TestLayoutAndTerminalEscaping(t *testing.T) {
	for _, width := range []int{60, 80, 110, 160, 220} {
		for _, height := range []int{12, 30} {
			for _, layout := range []string{"columns", "stacked", "expanded"} {
				for _, busy := range []bool{false, true} {
					t.Run(fmt.Sprintf("%dx%d/%s/busy=%t", width, height, layout, busy), func(t *testing.T) {
						m := testModel()
						m.width, m.height, m.busy, m.busyRevealed = width, height, busy, busy
						m.stacked, m.full = layout != "columns", layout == "expanded"
						m.snapshot.Repositories[0].Worktrees[0].Branch = "bad\x1b]52;clipboard\a\u202e"
						m.diff.Text += "+bad\x1b[2J\a\n"
						output := m.View().Content
						lines := strings.Split(output, "\n")
						if len(lines) != m.height {
							t.Fatalf("width %d height %d", width, len(lines))
						}
						for _, line := range lines {
							if ansi.StringWidth(line) > width {
								t.Fatalf("overflow width=%d: %q", width, line)
							}
						}
						if strings.Contains(output, "\x1b]52;") || strings.Contains(output, "\x1b[2J") || strings.ContainsRune(output, '\u202e') {
							t.Fatal("untrusted terminal control sequence")
						}
					})
				}
			}
		}
	}
}

func TestStackedLayoutKeepsNavigationVisibleAndUsesFullDiffWidth(t *testing.T) {
	m := testModel()
	m.rows = nil
	m.snapshot.Repositories[0].Worktrees = nil
	status := &monitor.Status{}
	for i := 0; i < 30; i++ {
		status.Changes = append(status.Changes, monitor.Change{Path: fmt.Sprintf("file-%02d.txt", i), Index: ".", Worktree: "M"})
		m.snapshot.Repositories[0].Worktrees = append(m.snapshot.Repositories[0].Worktrees, monitor.Worktree{Path: fmt.Sprintf("/tree-%d", i), Branch: fmt.Sprintf("feature-%02d", i), Status: status})
		m.rows = append(m.rows, worktreeRow{0, i})
	}
	m.worktree, m.file, m.focus, m.scroll = 20, 20, 1, 1
	m.split = false
	m.diff.Text = "@@ -1 +1 @@\n-" + strings.Repeat("a", 105) + "FULL-WIDTH-END\n+replacement\n"
	if strings.Contains(ansi.Strip(m.View().Content), "FULL-WIDTH-END") {
		t.Fatal("fixture should exceed the original diff pane width")
	}
	next, cmd := m.Update(tea.KeyPressMsg{Code: 'L'})
	m = next.(model)
	if cmd != nil || m.worktree != 20 || m.file != 20 || m.focus != 1 || m.scroll != 1 {
		t.Fatal("changing layout should preserve selection and existing diff without reloading")
	}
	view := ansi.Strip(m.View().Content)
	navigation, diff, found := strings.Cut(view, "3 DIFF")
	if !found || !strings.Contains(navigation, "1 WORKTREES") || !strings.Contains(navigation, "2 FILES") || !strings.Contains(navigation, "▌       "+worktreeIcon+" [linked] "+branchIcon+" feature-20") || !strings.Contains(navigation, "▌   "+statusGlyph(".")+" "+statusGlyph("M")+" "+fileTypeIcon("file-20.txt").glyph+" file-20.txt") {
		t.Fatalf("navigation or selected rows are missing above the diff:\n%s", view)
	}
	if !strings.Contains(diff, "FULL-WIDTH-END") {
		t.Fatal("stacked diff does not use the available terminal width")
	}
	// Expanding and returning should restore the same top navigation layout.
	next, _ = m.Update(tea.KeyPressMsg{Code: 'f'})
	expanded := next.(model)
	if strings.Contains(ansi.Strip(expanded.View().Content), "1 WORKTREES") {
		t.Fatal("expanded diff still shows navigation")
	}
	next, _ = expanded.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = next.(model)
	if !m.stacked || !strings.Contains(ansi.Strip(m.View().Content), "1 WORKTREES") {
		t.Fatal("returning from expanded diff lost the chosen layout")
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: 'L'})
	m = next.(model)
	if m.stacked || strings.Contains(ansi.Strip(m.View().Content), "FULL-WIDTH-END") {
		t.Fatal("second toggle did not restore columns")
	}
}

func TestFileSelectionGenerationAndStaleResults(t *testing.T) {
	m := testModel()
	next, _ := m.Update(tea.KeyPressMsg{Code: 's'})
	updated := next.(model)
	if updated.generation != 1 || !updated.diffBusy || !updated.staged {
		t.Fatalf("diff selection not retained: %+v", updated)
	}
	next, _ = updated.Update(diffMsg{generation: 0, diff: monitor.Diff{Text: "stale"}})
	if next.(model).diff.Text == "stale" {
		t.Fatal("stale diff replaced selection")
	}
	next, _ = updated.Update(diffMsg{generation: 1, key: updated.loadingKey, diff: monitor.Diff{Text: "fresh"}})
	if next.(model).diff.Text != "fresh" {
		t.Fatal("current diff dropped")
	}
	if updated.cancelDiff != nil {
		updated.cancelDiff()
	}
}

func TestSplitDiffPairsChangedLines(t *testing.T) {
	rows := diffRows("@@ -1,2 +1,2 @@\n-old\n+new\n context\n", true, 100, 0)
	if len(rows) != 4 || !rows[0].hunk || !rows[1].hunkDetails || !strings.Contains(rows[2].left, "old") || !strings.Contains(rows[2].right, "new") {
		t.Fatalf("split rows: %+v", rows)
	}
}

func TestWorktreeSelectionRemainsVisibleWhenScrolling(t *testing.T) {
	m := testModel()
	for i := 0; i < 30; i++ {
		m.snapshot.Repositories[0].Worktrees = append(m.snapshot.Repositories[0].Worktrees, monitor.Worktree{Path: fmt.Sprintf("/worktrees/%d", i), Branch: fmt.Sprintf("topic-%d", i), Kind: "linked"})
	}
	m.rebuildRows()
	m.worktree = 20
	lines := m.worktreeLines(12)
	visible := strings.Join(lines[:min(12, len(lines))], "\n")
	if !strings.Contains(visible, "▌") {
		t.Fatal("selected worktree scrolled out of view")
	}
}

func TestLongPathKeepsFilenameVisible(t *testing.T) {
	m := testModel()
	m.snapshot.Repositories[0].Worktrees[0].Status.Changes[0].Path = "fresh-directory/newfile.txt"
	if !strings.Contains(strings.Join(m.fileLines(10, 27), "\n"), "newfile.txt") {
		t.Fatal("path truncation hides filename")
	}
}

func TestOwnershipListsAndCachedStartup(t *testing.T) {
	m := testModel()
	m.snapshot.Repositories = nil
	for _, group := range []string{"owned", "other", "uncertain"} {
		m.snapshot.Repositories = append(m.snapshot.Repositories, monitor.Repository{Path: "/" + group, Ownership: monitor.Ownership{Group: group}, Worktrees: []monitor.Worktree{{Path: "/" + group, Branch: group}}})
	}
	m.scope = "owned"
	m.rebuildRows()
	if len(m.rows) != 1 || m.current().Path != "/owned" {
		t.Fatal("owned list includes other repositories")
	}
	next, _ := m.Update(tea.KeyPressMsg{Code: 'o'})
	m = next.(model)
	if m.scope != "other" || len(m.rows) != 1 || m.current().Path != "/other" {
		t.Fatal("other list selection failed")
	}
	m.snapshot.Cached = true
	m.busy = true
	m.progress = monitor.Progress{Phase: "Reading worktrees", Completed: 2, Total: 4}
	view := ansi.Strip(m.View().Content)
	if !strings.Contains(view, "CACHED INVENTORY") || !strings.Contains(view, "2/4") || !strings.Contains(view, "Live changes loading") {
		t.Fatal("startup hides cache or progress state")
	}
}

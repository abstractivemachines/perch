package ui

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/abstractivemachines/branchwatch/internal/monitor"
	"github.com/charmbracelet/x/ansi"
)

func press(m model, key rune) model {
	next, _ := m.Update(tea.KeyPressMsg{Code: key})
	return next.(model)
}
func TestLinkedOnlyWithinSelectedListExplainsKinds(t *testing.T) {
	m := testModel()
	m.scope, m.scopeSelected = "uncertain", true
	m.snapshot.Repositories = append(m.snapshot.Repositories, monitor.Repository{Path: "/repo2", Ownership: monitor.Ownership{Group: "uncertain"}, Worktrees: []monitor.Worktree{{Path: "/repo2", Branch: "main", Kind: "main"}, {Path: "/src/.worktrees/task", Branch: "task", Kind: "linked"}}})
	m.snapshot.Repositories[0].Ownership.Group = "owned"
	m.rebuildRows()
	m = press(m, 'w')
	if len(m.rows) != 1 || m.current().Path != "/src/.worktrees/task" || m.scope != "uncertain" {
		t.Fatalf("linked worktree remains hidden: %+v", m.rows)
	}
	view := ansi.Strip(m.View().Content)
	for _, s := range []string{"[linked] " + branchIcon + " task", "→ linked ·", "/src/.worktrees/task", "linked 1/1"} {
		if !strings.Contains(view, s) {
			t.Fatalf("missing %q:\n%s", s, view)
		}
	}
	m = press(m, 'a')
	if len(m.rows) != 3 || m.linkedOnly {
		t.Fatal("reset did not restore all entries")
	}
	m = press(m, 'z')
	if !m.collapsed["/repo"] {
		t.Fatal("repository did not collapse")
	}
	m = press(m, 'z')
	if m.collapsed["/repo"] {
		t.Fatal("repository did not expand")
	}
}

func TestSearchFindsHiddenBranchWorktreeAndFile(t *testing.T) {
	m := testModel()
	m.scope = "owned"
	m.filter = "conflicts"
	m.rebuildRows()
	m.snapshot.Repositories[0].Branches = []monitor.Branch{{Name: "unattached-topic"}}
	m = press(m, '/')
	for _, r := range "ftxt" {
		m = press(m, r)
	}
	if len(m.searchResults) != 1 || m.searchResults[0].path != "file.txt" {
		t.Fatalf("file query: %+v", m.searchResults)
	}
	next, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(model)
	if m.search || m.current() == nil || m.focus != 1 || m.filter != "" || m.scope != "all" {
		t.Fatal("search did not reveal hidden file")
	}
	m = press(m, '/')
	for _, r := range "unattached" {
		m = press(m, r)
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(model)
	if !m.branches || !strings.Contains(strings.Join(m.infoLines(), "\n"), "unattached-topic") {
		t.Fatal("branch without worktree is inaccessible")
	}
	// Printable shortcuts belong to search text, including q and space.
	m = press(m, '/')
	m = press(m, 'q')
	m = press(m, ' ')
	if m.query != "q " || m.paused {
		t.Fatalf("search swallowed printable input: %q", m.query)
	}
}

func TestFiltersAndSelectionSurviveRefresh(t *testing.T) {
	m := testModel()
	m.scopeSelected = true
	m.snapshot.Repositories[0].Worktrees[0].Status = &monitor.Status{Staged: 1, Unstaged: 1, Untracked: 1, Conflicts: 1, Changes: []monitor.Change{
		{Path: "a.go", Index: "M", Worktree: ".", Kind: "tracked"}, {Path: "b.go", Index: ".", Worktree: "M", Kind: "tracked"}, {Path: "c.go", Index: "?", Worktree: "?", Kind: "untracked"}, {Path: "d.go", Index: "U", Worktree: "U", Kind: "conflict"},
	}}
	for _, expect := range []struct {
		filter string
		count  int
	}{{"dirty", 4}, {"conflicts", 1}, {"staged", 1}, {"untracked", 1}, {"", 4}} {
		m = press(m, 't')
		if m.filter != expect.filter || len(m.changes()) != expect.count {
			t.Fatalf("filter %q: %d", m.filter, len(m.changes()))
		}
	}
	m.file = 2
	m.pickFile()
	m.scroll++
	before := m.scroll
	next, _ := m.Update(snapshotMsg(m.snapshot))
	updated := next.(model)
	if updated.changes()[updated.file].Path != "c.go" || updated.scroll != before {
		t.Fatal("refresh moved file or scroll")
	}
}

func TestMouseHitTestingScrollAndDragPersistence(t *testing.T) {
	for _, stacked := range []bool{false, true} {
		m := testModel()
		m.stacked = stacked
		m.statePath = filepath.Join(t.TempDir(), "ui.json")
		for i := 1; i < 30; i++ {
			m.snapshot.Repositories[0].Worktrees = append(m.snapshot.Repositories[0].Worktrees, monitor.Worktree{Path: fmt.Sprintf("/worktrees/%d", i), Branch: fmt.Sprintf("branch-%d", i), Kind: "linked"})
		}
		m.rebuildRows()
		p := m.geometry()
		before := m.worktree
		focus := m.focus
		next, _ := m.Update(tea.MouseWheelMsg{X: p[0].x + 2, Y: p[0].y + 1, Button: tea.MouseWheelDown})
		m = next.(model)
		if m.worktree != before || m.focus != focus || !m.navManual || m.navTop == 0 {
			t.Fatal("wheel changed selection/focus instead of viewport")
		}
		entries := m.navigationLines()
		want := entries[m.navTop+1].index
		next, _ = m.Update(tea.MouseClickMsg{X: p[0].x + 2, Y: p[0].y + 1, Button: tea.MouseLeft})
		m = next.(model)
		if m.worktree != want {
			t.Fatalf("click selected %d instead of %d", m.worktree, want)
		}
		next, _ = m.Update(tea.MouseClickMsg{X: p[1].x - 1, Y: p[1].y + 1, Button: tea.MouseLeft})
		m = next.(model)
		if m.drag != 2 {
			t.Fatal("divider not draggable")
		}
		next, _ = m.Update(tea.MouseMotionMsg{X: p[1].x + 10, Y: p[1].y + 1, Button: tea.MouseLeft})
		m = next.(model)
		next, _ = m.Update(tea.MouseReleaseMsg{Button: tea.MouseLeft})
		m = next.(model)
		m = finishUIStateSaves(t, m)
		saved, err := loadUIState(m.statePath)
		if err != nil || saved.WorktreePercent != m.worktreePercent || saved.WorktreePercent == 0 {
			t.Fatalf("drag not persisted: %+v %v", saved, err)
		}
	}
}

func TestSyntaxIntralineFoldAndPinnedHunk(t *testing.T) {
	text := "diff --git a/main.go b/main.go\n--- a/main.go\n+++ b/main.go\n@@ -1,10 +1,10 @@\n-func oldName() {\n+func newName() {\n" + strings.Repeat(" context\n", 8)
	p := prepareDiff(text, "main.go")
	rows := p.rows(true, 0, true)
	all := ""
	fold := false
	for _, r := range rows {
		all += renderDiffRow(r, 140)
		fold = fold || r.fold
	}
	if !strings.Contains(all, "\x1b[95m") || !strings.Contains(all, "\x1b[48;5;88m") || !strings.Contains(all, "\x1b[48;5;28m") {
		t.Fatal("syntax or intraline colors missing")
	}
	if !fold || len(p.rows(true, 0, false)) <= len(rows) {
		t.Fatal("context did not fold")
	}
	if !strings.Contains(ansi.Strip(all), "oldName") || !strings.Contains(ansi.Strip(all), "newName") {
		t.Fatal("highlight lost text")
	}
	m := testModel()
	m.diff.Text = text
	m.prepared = p
	m.scroll = 5
	lines := m.diffLines(6)
	if !strings.Contains(ansi.Strip(lines[0]), "@@ -1,10") {
		t.Fatal("scrolled hunk header not pinned")
	}
	hostile := prepareDiff("@@ -0,0 +1 @@\n+\x1b]52;steal\a\u202e\n", "evil.go")
	for _, r := range hostile.rows(false, 0, false) {
		s := renderDiffRow(r, 150)
		if strings.Contains(s, "\x1b]52") || strings.ContainsRune(s, '\u202e') {
			t.Fatal("unsafe syntax output")
		}
	}
}

func TestActivityClockDoesNotScanAndIgnoresUnrelatedWrites(t *testing.T) {
	m := testModel()
	m.opts.Interval = 0
	m.recordActivity([]string{"/elsewhere/file", "/repo/.git/index"})
	if len(m.activity) != 0 {
		t.Fatal("unrelated or metadata write presented as source activity")
	}
	m.recordActivity([]string{"/repo/file.txt"})
	if len(m.activity) != 2 {
		t.Fatal("source activity not recorded")
	}
	next, cmd := m.Update(ageMsg(m.clock.Add(8 * time.Second)))
	m = next.(model)
	if m.busy || cmd == nil || !strings.Contains(m.activityLabel("/repo"), "8s ago") {
		t.Fatal("activity clock triggered scan or lost age")
	}
	if _, ok := cmd().(timedAgeMsg); !ok {
		t.Fatal("clock scheduled Git work")
	}
}

func TestPaneGeometryExtremesAndSettings(t *testing.T) {
	for _, width := range []int{60, 80, 110, 160, 220} {
		for _, height := range []int{12, 24, 40} {
			for _, stacked := range []bool{false, true} {
				for _, size := range []int{15, 75} {
					m := testModel()
					m.width, m.height, m.stacked = width, height, stacked
					m.worktreePercent, m.filePercent, m.navigationPercent = size, size, size
					p := m.geometry()
					for i, r := range p {
						if r.w == 0 {
							continue
						}
						if r.x < 0 || r.y < 0 || r.x+r.w > width || r.y+r.h > height-2 {
							t.Fatalf("invalid pane %d: %+v at %dx%d", i, r, width, height)
						}
					}
					view := strings.Split(m.View().Content, "\n")
					if len(view) != height {
						t.Fatal("wrong height")
					}
					for _, l := range view {
						if ansi.StringWidth(l) != width {
							t.Fatal("wrong width")
						}
					}
					for i, r := range p {
						if r.w == 0 {
							continue
						}
						bottom := ansi.Strip(ansi.Cut(view[r.y+r.h], r.x-1, r.x+r.w))
						if bottom != "╰"+strings.Repeat("─", r.w) {
							t.Fatalf("missing bottom border for pane %d at %dx%d stacked=%t size=%d: %q", i, width, height, stacked, size, bottom)
						}
					}
					if stacked && !strings.Contains(ansi.Strip(view[p[0].y+p[0].h+1]), "3 DIFF") {
						t.Fatal("diff heading must follow the navigation borders")
					}
				}
			}
		}
	}
	m := testModel()
	m.statePath = filepath.Join(t.TempDir(), "ui.json")
	m = press(m, 't')
	m = press(m, 'e')
	next, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyRight, Mod: tea.ModCtrl})
	m = next.(model)
	m = finishUIStateSaves(t, m)
	s, err := loadUIState(m.statePath)
	if err != nil || s.Filter != "dirty" || !s.Unfold || s.WorktreePercent == 0 {
		t.Fatalf("new settings not saved: %+v %v", s, err)
	}
}

func TestSyntaxPreservesSourceAcrossLexers(t *testing.T) {
	for _, name := range []string{"sample.go", "sample.rs", "sample.py", "sample.html", "sample.json", "unknown.xyz"} {
		for _, source := range []string{"\tconst message = \"héllo 世界\";", "/* multiline comment", "</script> & \"quoted\"", "invalid\x1b[2J\u202e"} {
			p := prepareDiff("@@ -0,0 +1 @@\n+"+source+"\n", name)
			if got := ansi.Strip(p.lines[1].color); got != safe(source) {
				t.Fatalf("%s corrupted source: %q != %q", name, got, safe(source))
			}
		}
	}
}

func TestStagedFilterUsesIndexDiffAndDropsStaleCounts(t *testing.T) {
	m := testModel()
	m.filter = "staged"
	m.snapshot.Repositories[0].Worktrees[0].Status.Changes[0].Index = "M"
	m.pickFile()
	if !m.staged || !m.statsStaged {
		t.Fatal("staged filter showed working changes for a file with both kinds")
	}
	next, _ := m.Update(statsMsg{generation: m.statsGeneration - 1, stats: map[string]monitor.FileStat{"stale": {Added: 99}}})
	if len(next.(model).stats) != 0 {
		t.Fatal("stale counts replaced current worktree")
	}
	m = press(m, '/')
	next, _ = m.Update(tea.PasteMsg{Content: "file.txt\n"})
	m = next.(model)
	if m.query != "file.txt" || len(m.searchResults) != 1 {
		t.Fatal("pasted query was not bounded plain text")
	}
}

func TestSearchBranchJumpDisambiguatesRepositories(t *testing.T) {
	m := testModel()
	m.snapshot.Repositories[0].Branches = []monitor.Branch{{Name: "topic"}}
	r := m.snapshot.Repositories[0]
	r.Path = "/another"
	m.snapshot.Repositories = append(m.snapshot.Repositories, r)
	m.search = true
	m.searchResults = []searchResult{{repo: 1, tree: -1, branch: "topic"}}
	m.jumpResult()
	if m.infoScroll != 4 {
		t.Fatalf("jumped to wrong repository's branch: row %d", m.infoScroll)
	}
}

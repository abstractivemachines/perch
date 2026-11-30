package ui

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/abstractivemachines/branchwatch/internal/monitor"
	"github.com/charmbracelet/x/ansi"
)

func TestHistoryNestedDirectoriesRollUpFiles(t *testing.T) {
	m := groupedHistoryFixture(t)
	var base activityRecord
	for _, r := range m.historyRecords {
		if r.RepoName == "alpha" && r.TreeKind == "main" {
			base = r
		}
	}
	m.historyRecords = map[string]activityRecord{}
	for i, path := range []string{"internal/ui/new.go", "README.md", "internal/monitor/scan.go", "internal/ui/old.go"} {
		r := base
		r.File, r.At = filepath.FromSlash(path), m.clock.Add(-time.Duration(i+1)*time.Minute)
		m.historyRecords[r.key()] = r
	}
	rows := m.historyRows()
	if len(rows) != 4 {
		t.Fatalf("expected repo and three directories, got %d rows", len(rows))
	}
	for i, path := range []string{"internal/ui", ".", "internal/monitor"} {
		row := rows[i+1]
		if row.directory != filepath.FromSlash(path) || row.record.File != "" || !row.record.At.Equal(m.clock.Add(-time.Duration(i+1)*time.Minute)) {
			t.Fatalf("incorrect directory summary: %+v", row)
		}
	}
	if !strings.Contains(ansi.Strip(m.historyEntryText(rows[1])), "internal/ui/") || !strings.Contains(ansi.Strip(m.historyEntryText(rows[2])), "./") {
		t.Fatal("directory labels lost their relative location")
	}
	before := m.historyDetail()
	m.historyIndex = 1
	m.openHistoryRow()
	rows = m.historyRows()
	if len(rows) != 6 || rows[2].record.File != filepath.FromSlash("internal/ui/new.go") || rows[3].record.File != filepath.FromSlash("internal/ui/old.go") {
		t.Fatal("directory did not reveal its own files in recency order")
	}
	if m.historyDetail() != before || !strings.Contains(before, "4 files · 1 worktrees") {
		t.Fatal("expansion changed totals")
	}
	text := ansi.Strip(m.historyEntryText(rows[2]))
	if !strings.Contains(text, "new.go") || strings.Contains(text, "internal/ui/") {
		t.Fatal("file label repeats its parent directory")
	}
}

func TestHistoryDirectoryKeyboardAndMouseToggle(t *testing.T) {
	for _, input := range []string{"enter", "z", "mouse", "footer"} {
		t.Run(input, func(t *testing.T) {
			m := groupedHistoryFixture(t)
			m.width = 180
			m.historyIndex = 1
			m.snapshot.Cached = true // Expanding saved history does not need live Git.
			m.cacheHistoryRows()
			before := m.historyRows()
			key := before[1].key()
			toggle := func(m model) model {
				var next tea.Model
				switch input {
				case "mouse":
					next, _ = m.Update(tea.MouseClickMsg{X: 20, Y: 6, Button: tea.MouseLeft})
				case "footer":
					label := "Enter expand"
					if m.historyExpanded[key] {
						label = "Enter collapse"
					}
					controls := m.footerControls()
					text := ansi.Strip(controlText(controls, " · "))
					offset := strings.Index(text, label)
					if offset < 0 {
						t.Fatal("directory action missing from footer")
					}
					x := 1 + ansi.StringWidth(text[:offset])
					next, _ = m.Update(tea.MouseClickMsg{X: x, Y: m.height - 1, Button: tea.MouseLeft})
				default:
					code := tea.KeyEnter
					if input == "z" {
						code = 'z'
					}
					next, _ = m.Update(tea.KeyPressMsg{Code: code})
				}
				return next.(model)
			}
			got := toggle(m)
			defer cancelModel(got)
			if !got.history || !got.historyExpanded[key] || len(got.historyRows()) != len(before)+2 || got.historyRows()[got.historyIndex].key() != key {
				t.Fatal("directory did not expand in place")
			}
			if m.historyExpanded[key] || len(m.historyRows()) != len(before) {
				t.Fatal("expansion mutated the previous model")
			}
			got = toggle(got)
			if got.historyExpanded[key] || len(got.historyRows()) != len(before) || got.historyRows()[got.historyIndex].key() != key {
				t.Fatal("directory did not collapse in place")
			}
		})
	}
}

func TestHistoryCollapseFromFileKeepsParentSelected(t *testing.T) {
	m := groupedHistoryFixture(t)
	m.historyIndex = 1
	m.openHistoryRow()
	key := m.historyRows()[1].key()
	m.historyIndex = 3 // Older file in the expanded directory.
	next, _ := m.Update(tea.KeyPressMsg{Code: 'z'})
	got := next.(model)
	defer cancelModel(got)
	if !got.history || got.historyExpanded[key] || got.historyIndex != 1 || got.historyRows()[1].key() != key {
		t.Fatal("collapsing from a file did not focus its directory")
	}
}

func TestHistoryDirectoryCacheExpiresHiddenFiles(t *testing.T) {
	m := groupedHistoryFixture(t)
	for key, r := range m.historyRecords {
		if r.File == "older.txt" {
			r.At = m.clock.Add(-12*time.Hour + time.Second)
			m.historyRecords[key] = r
		}
	}
	m.cacheHistoryRows()
	if m.historyRows()[1].files != 2 || !strings.Contains(m.historyDetail(), "5 files") {
		t.Fatal("fixture missing hidden file")
	}
	m.clock = m.clock.Add(time.Second)
	if m.validHistoryCache() {
		t.Fatal("hidden file expiry kept stale directory count")
	}
	m.cacheHistoryRows()
	if m.historyRows()[1].files != 1 || !strings.Contains(m.historyDetail(), "4 files") {
		t.Fatal("expired hidden file still counted")
	}
}

func TestHistoryDirectorySelectionSurvivesNewLatestFile(t *testing.T) {
	m := groupedHistoryFixture(t)
	m.historyIndex = 1
	m.cacheHistoryRows()
	key := m.historyRows()[1].key()
	tree := m.snapshot.Repositories[0].Worktrees[1].Path
	path := filepath.Join(tree, "older.txt")
	next, _ := m.Update(filesystemMsg{open: true, notice: monitor.Notice{Refresh: true, Paths: []string{path}, Request: monitor.RefreshRequest{Worktrees: []string{tree}, Files: []string{path}}}})
	got := next.(model)
	defer cancelModel(got)
	row := got.historyRows()[got.historyIndex]
	if row.key() != key || row.directory != "." || !row.record.At.After(m.historyRows()[1].record.At) || got.historyIndex == m.historyIndex {
		t.Fatal("directory identity depended on which file was newest")
	}
}

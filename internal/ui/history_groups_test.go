package ui

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/abstractivemachines/branchwatch/internal/monitor"
	"github.com/charmbracelet/x/ansi"
)

func groupedHistoryFixture(t *testing.T) model {
	t.Helper()
	m := testModel()
	m.opts.Interval = 0
	m.history = true
	m.scope = "all"
	m.scopeSelected = true
	m.height = 35
	m.clock = time.Now().Truncate(time.Second)
	m.historyRecords = map[string]activityRecord{}
	m.snapshot = monitor.Snapshot{SchemaVersion: 1, Complete: true, ObservedAt: m.clock}
	parent := t.TempDir()
	for _, name := range []string{"alpha", "beta"} {
		repo := monitor.Repository{Path: filepath.Join(parent, name), CommonDir: filepath.Join(parent, name, ".git"), Ownership: monitor.Ownership{Group: "owned"}}
		for _, kind := range []string{"main", "linked"} {
			path := repo.Path
			if kind == "linked" {
				path = filepath.Join(parent, name+"-linked")
			}
			if err := os.MkdirAll(path, 0700); err != nil {
				t.Fatal(err)
			}
			for _, file := range []string{"same.txt", "older.txt"} {
				if err := os.WriteFile(filepath.Join(path, file), []byte("edited\n"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			branch := "main"
			if kind == "linked" {
				branch = "feature"
			}
			repo.Worktrees = append(repo.Worktrees, monitor.Worktree{Path: path, Branch: branch, Kind: kind, Status: &monitor.Status{Unstaged: 2, Changes: []monitor.Change{{Path: "same.txt", Index: ".", Worktree: "M", Kind: "tracked"}, {Path: "older.txt", Index: ".", Worktree: "M", Kind: "tracked"}}}})
		}
		m.snapshot.Repositories = append(m.snapshot.Repositories, repo)
	}
	add := func(ri, wi int, file string, age time.Duration) {
		repo := m.snapshot.Repositories[ri]
		tree := repo.Worktrees[wi]
		r := activityRecord{RepoKey: repoKey(repo), RepoPath: repo.Path, RepoName: filepath.Base(repo.Path), Group: "owned", Worktree: tree.Path, Branch: tree.Branch, TreeKind: tree.Kind, File: file, Action: "edited", At: m.clock.Add(-age)}
		m.historyRecords[r.key()] = r
	}
	add(0, 1, "same.txt", time.Minute)
	add(0, 0, "same.txt", 3*time.Minute)
	add(0, 1, "older.txt", 20*time.Minute)
	add(1, 0, "same.txt", 2*time.Minute)
	add(1, 1, "same.txt", 5*time.Minute)
	m.rebuildRows()
	return m
}

func expandHistoryDirectories(m *model) {
	m.historyExpanded = map[string]bool{}
	for _, row := range m.historyRows() {
		if row.directory != "" {
			m.historyExpanded[row.key()] = true
		}
	}
	m.historyCache = nil
}

func TestHistoryDirectoryRecencyAcrossWorktrees(t *testing.T) {
	m := groupedHistoryFixture(t)
	rows := m.historyRows()
	if len(rows) != 6 {
		t.Fatalf("expected two repos and four collapsed directories, got %d rows", len(rows))
	}
	want := []string{"alpha/", "alpha/.", "alpha/.", "beta/", "beta/.", "beta/."}
	var got []string
	for _, row := range rows {
		got = append(got, row.record.RepoName+"/"+row.directory)
		if row.record.File != "" {
			t.Fatal("file visible before expanding a directory")
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("repo blocks/order: %v", got)
	}
	if rows[1].record.TreeKind != "linked" || rows[2].record.TreeKind != "main" || rows[1].files != 2 || rows[2].files != 1 {
		t.Fatal("directories lost their worktree identity or file counts")
	}
	if !rows[0].record.At.Equal(rows[1].record.At) || !rows[3].record.At.Equal(rows[4].record.At) {
		t.Fatal("repository timestamp is not its newest observation")
	}
	for _, span := range [][2]int{{1, 3}, {4, 6}} {
		for i := span[0] + 1; i < span[1]; i++ {
			if rows[i].record.At.After(rows[i-1].record.At) {
				t.Fatal("repository activity is not newest-first")
			}
		}
	}
	expandHistoryDirectories(&m)
	rows = m.historyRows()
	if len(rows) != 11 || rows[2].record.File != "same.txt" || rows[3].record.File != "older.txt" || rows[5].record.TreeKind != "main" {
		t.Fatal("expanded files did not stay newest-first within their directory")
	}
}

func TestHistoryRepoOnlyAndWorktreeEventsSortInTheirOwnLevel(t *testing.T) {
	m := groupedHistoryFixture(t)
	repo := m.snapshot.Repositories[1]
	root := activityRecord{RepoKey: repoKey(repo), RepoPath: repo.Path, RepoName: "beta", Group: "owned", Action: "Git state changed", At: m.clock.Add(-10 * time.Second)}
	m.historyRecords[root.key()] = root
	tree := root
	tree.Worktree = repo.Worktrees[1].Path
	tree.Branch = "feature"
	tree.TreeKind = "linked"
	tree.Action = "created"
	tree.At = m.clock.Add(-4 * time.Minute)
	m.historyRecords[tree.key()] = tree
	rows := m.historyRows()
	if rows[0].record.RepoName != "beta" || !rows[0].record.At.Equal(root.At) {
		t.Fatal("repo-only observation did not move repository first")
	}
	if rows[1].directory != "." || rows[2].record.Action != "created" || rows[2].directory != "" || rows[3].directory != "." {
		t.Fatal("worktree event forced a subgroup or lost its own time")
	}
}

func TestHistoryGroupTiesStableAndReposUseIdentity(t *testing.T) {
	m := groupedHistoryFixture(t)
	for key, r := range m.historyRecords {
		r.RepoName = "same-name"
		r.At = m.clock.Add(-time.Minute)
		m.historyRecords[key] = r
	}
	keys := func() []string {
		var out []string
		for _, row := range m.buildHistoryRows() {
			out = append(out, row.key())
		}
		return out
	}
	want := keys()
	if len(want) != 6 {
		t.Fatal("different repositories with same name were merged")
	}
	for range 40 {
		if !slices.Equal(keys(), want) {
			t.Fatal("ties depended on map iteration order")
		}
	}
}

func TestHistoryLiveRegroupKeepsSelectedObservation(t *testing.T) {
	m := groupedHistoryFixture(t)
	expandHistoryDirectories(&m)
	m.historyIndex = 2
	m.cacheHistoryRows()
	selected := m.historyRows()[m.historyIndex].key()
	repo := m.snapshot.Repositories[1]
	path := filepath.Join(repo.Worktrees[0].Path, "same.txt")
	next, _ := m.Update(filesystemMsg{open: true, notice: monitor.Notice{Refresh: true, Paths: []string{path}, Request: monitor.RefreshRequest{Worktrees: []string{repo.Worktrees[0].Path}, Files: []string{path}}}})
	got := next.(model)
	defer cancelModel(got)
	rows := got.historyRows()
	if rows[0].record.RepoName != "beta" || rows[got.historyIndex].key() != selected {
		t.Fatalf("live regroup: first=%+v selected=%q actual=%q index=%d", rows[0].record, selected, rows[got.historyIndex].key(), got.historyIndex)
	}
	if got.historyIndex == 2 {
		t.Fatal("fixture did not reorder repository groups")
	}
}

func TestHistoryGroupedFileLinksKeepWorktreeIdentity(t *testing.T) {
	for _, mouse := range []bool{false, true} {
		m := groupedHistoryFixture(t)
		expandHistoryDirectories(&m)
		m.historyIndex = 2
		target := m.historyRows()[m.historyIndex].record
		var next tea.Model
		if mouse {
			next, _ = m.Update(tea.MouseClickMsg{X: 20, Y: 5 + m.historyIndex, Button: tea.MouseLeft})
		} else {
			next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		}
		got := next.(model)
		defer cancelModel(got)
		if !got.history || got.historyPreview.section.key.worktree != target.Worktree || got.historyPreview.section.key.path != target.File || !got.historyPreview.focused {
			t.Fatalf("mouse=%v opened wrong worktree/file", mouse)
		}
	}
}

func TestHistoryGroupsShowTwoAgesAndBranchContext(t *testing.T) {
	m := groupedHistoryFixture(t)
	rows := m.historyRows()
	for _, row := range rows {
		if row.record.Worktree == "" {
			continue
		}
		text := ansi.Strip(m.historyEntryText(row))
		if !strings.Contains(text, "["+row.record.TreeKind+"]") || !strings.Contains(text, row.record.Branch) {
			t.Fatal("directory row lost its worktree context")
		}
	}
	lines := m.historyLines()
	if !strings.Contains(ansi.Strip(lines[1]), "updated 1m ago") || !strings.Contains(ansi.Strip(lines[3]), "3m ago") {
		t.Fatal("repository and item ages not distinct")
	}
	active := lines[1]
	start := strings.Index(active, listSelected)
	if start < 0 || strings.Contains(active[start+len(listSelected):len(active)-len(reset)], reset) {
		t.Fatal("repository styles interrupted selected row highlight")
	}
	for _, width := range []int{60, 80, 160} {
		m.width = width
		for _, line := range strings.Split(m.View().Content, "\n") {
			if ansi.StringWidth(line) > width {
				t.Fatal("grouped history overflows terminal")
			}
		}
	}
}

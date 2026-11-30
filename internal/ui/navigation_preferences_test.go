package ui

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/abstractivemachines/branchwatch/internal/monitor"
)

func sortingModel() model {
	m := testModel()
	m.scope, m.scopeSelected = "all", true
	older := time.Now().Add(-time.Hour)
	status := m.snapshot.Repositories[0].Worktrees[0].Status
	m.snapshot.Repositories = []monitor.Repository{
		{Path: "/alpha", CommonDir: "/alpha/.git", Ownership: monitor.Ownership{Group: "owned"}, Worktrees: []monitor.Worktree{
			{Path: "/alpha", Branch: "main", UpdatedAt: older, Status: status},
			{Path: "/worktrees/topic", Branch: "topic", Kind: "linked", UpdatedAt: older.Add(time.Minute), Status: status},
		}},
		{Path: "/beta", CommonDir: "/beta/.git", Ownership: monitor.Ownership{Group: "uncertain"}, Worktrees: []monitor.Worktree{
			{Path: "/beta", Branch: "main", UpdatedAt: older.Add(2 * time.Minute), Status: status},
		}},
	}
	m.rebuildRows()
	return m
}

func TestSortModesKeepGroupingSelectionAndDiff(t *testing.T) {
	m := sortingModel()
	if !reflect.DeepEqual(m.rows, []worktreeRow{{1, 0}, {0, 0}, {0, 1}}) {
		t.Fatalf("newest group is not first or its main header is out of order: %+v", m.rows)
	}
	m.worktree, m.scroll = 2, 7
	path, diff := m.current().Path, m.diff.Text
	for _, mode := range []string{"name", "path", "updated"} {
		next, cmd := m.Update(tea.KeyPressMsg{Code: 'S'})
		m = next.(model)
		if m.sortMode() != mode || m.current().Path != path || m.scroll != 7 || m.diff.Text != diff || cmd != nil {
			t.Fatalf("sort %s changed selection or reloaded diff", mode)
		}
	}
	if m.snapshot.Repositories[0].Worktrees[0].Path != "/alpha" {
		t.Fatal("sorting mutated Git's main-worktree inventory order")
	}
	m = press(m, 'z')
	m = press(m, 'S')
	if m.current().Path != path {
		t.Fatal("sorting a collapsed group changed its selected worktree")
	}
}

func TestUpdatedSortRespondsToEventsWithoutClockReordering(t *testing.T) {
	m := sortingModel()
	m.worktree = 0
	before := append([]worktreeRow{}, m.rows...)
	m.recordActivity([]string{"/alpha/new.txt"})
	next, _ := m.Update(ageMsg(time.Now().Add(time.Second)))
	m = next.(model)
	if !reflect.DeepEqual(before, m.rows) {
		t.Fatal("presentation clock reordered entries")
	}
	next, _ = m.Update(snapshotMsg(m.snapshot))
	m = next.(model)
	if m.rows[0] != (worktreeRow{0, 0}) || m.current().Path != "/beta" {
		t.Fatal("event refresh lost newest order or selected worktree")
	}
	if m.cancelDiff != nil {
		m.cancelDiff()
	}
	if m.cancelStats != nil {
		m.cancelStats()
	}
}

func TestSortingFilteredCollapsedGroupKeepsItsRepresentative(t *testing.T) {
	m := sortingModel()
	m.snapshot.Repositories[0].Worktrees = append(m.snapshot.Repositories[0].Worktrees, monitor.Worktree{Path: "/worktrees/aaa", Branch: "aaa", Kind: "linked"})
	m.rebuildRows()
	m.worktree = 1 // Main worktree in alpha; collapsing remembers it.
	m = press(press(m, 'z'), 'w')
	path := m.current().Path // Linked-only has to choose a visible replacement.
	m = press(m, 'S')
	if m.current().Path != path {
		t.Fatal("sort changed a collapsed group's replacement after filtering")
	}
	if m.cancelDiff != nil {
		m.cancelDiff()
	}
	if m.cancelStats != nil {
		m.cancelStats()
	}
}

func TestWorktreeExclusionAndSortSurviveRestart(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	m := sortingModel()
	m.restoreUIState()
	m.scope, m.savedScope = "owned", "owned"
	m.rebuildRows()
	path := m.current().Path
	m = press(m, 'x')
	if len(m.rows) != 1 || m.current().Path == path || m.scope != "owned" {
		t.Fatal("excluding one worktree changed the list or hid its sibling")
	}
	m = press(m, 'S')
	m = finishUIStateSaves(t, m)
	data, err := os.ReadFile(m.statePath)
	if err != nil || strings.Contains(string(data), "/alpha") || strings.Contains(string(data), path) {
		t.Fatal("saved preference missing or exposes filesystem paths")
	}
	restarted := sortingModel()
	restarted.restoreUIState()
	restarted.scope = "excluded"
	restarted.rebuildRows()
	if restarted.sortMode() != "name" || len(restarted.rows) != 1 || restarted.current().Path != path {
		t.Fatal("excluded worktree or sort did not survive restart")
	}
	restarted = press(restarted, 'x')
	if len(restarted.rows) != 0 || restarted.scope != "excluded" {
		t.Fatal("restore widened the current list")
	}
	restarted.scope = "owned"
	restarted.rebuildRows()
	if len(restarted.rows) != 2 {
		t.Fatal("restored worktree did not return to Yours")
	}
	for _, model := range []model{m, restarted} {
		if model.cancelDiff != nil {
			model.cancelDiff()
		}
		if model.cancelStats != nil {
			model.cancelStats()
		}
	}
}

func TestManualYoursPersistsAndCanBeUndone(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	m := sortingModel()
	m.restoreUIState()
	m.scope, m.savedScope, m.busy = "uncertain", "uncertain", true
	m.rebuildRows()
	repo := m.snapshot.Repositories[1]
	before := m
	m = press(m, 'y')
	if m.scope != "uncertain" || len(m.rows) != 0 || !m.pending || m.repositoryGroup(repo) != "owned" || before.repositoryGroup(repo) != "uncertain" {
		t.Fatal("manual ownership failed or mutated a pending model's preference map")
	}
	m = finishUIStateSaves(t, m)
	restarted := sortingModel()
	restarted.restoreUIState()
	restarted.scope = "owned"
	restarted.rebuildRows()
	if len(restarted.rows) != 3 || restarted.repositoryGroup(repo) != "owned" || repo.Ownership.Group != "uncertain" {
		t.Fatal("manual ownership did not survive independently of inferred ownership")
	}
	restarted.worktree, restarted.busy = 0, true
	restarted = press(restarted, 'y')
	if restarted.repositoryGroup(repo) != "uncertain" || len(restarted.rows) != 2 {
		t.Fatal("undo did not restore automatic ownership")
	}
}

func TestNavigationPreferencesRespectFocusAndSearch(t *testing.T) {
	m := sortingModel()
	m.focus = 1
	m = press(press(m, 'x'), 'y')
	if len(m.excludedWorktrees) != 0 || len(m.ownedRepositories) != 0 {
		t.Fatal("hidden selection modified")
	}
	m.focus, m.help = 0, true
	m = press(press(press(m, 'x'), 'y'), 'S')
	if m.sortMode() != "updated" || len(m.excludedWorktrees) != 0 || len(m.ownedRepositories) != 0 {
		t.Fatal("help modified hidden navigation")
	}
	m = press(m, '/')
	for _, key := range "Sxy" {
		m = press(m, key)
	}
	if m.query != "Sxy" || m.sortMode() != "updated" {
		t.Fatal("search text executed shortcuts")
	}
}

func TestNavigationStateValidationAndBackwardCompatibility(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "ui.json")
	for _, data := range []string{`{"version":1,"sort":"invalid"}`, `{"version":1,"excluded_worktrees":["/a/path"]}`, strings.Repeat(" ", maxUIStateBytes+1)} {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadUIState(path); err == nil {
			t.Fatal("invalid preference accepted")
		}
	}
	if err := os.WriteFile(path, []byte(`{"version":1,"scope":"owned","stacked":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	state, err := loadUIState(path)
	if err != nil || !state.Stacked || state.Scope != "owned" {
		t.Fatal("existing settings became incompatible")
	}
}

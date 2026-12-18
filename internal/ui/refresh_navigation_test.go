package ui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/abstractivemachines/perch/internal/monitor"
	"github.com/charmbracelet/x/ansi"
)

func TestRefreshKeepsPaneGeometryAndSelectionsStationary(t *testing.T) {
	for _, width := range []int{80, 160} {
		for _, height := range []int{12, 24, 30} {
			for _, layout := range []string{"columns", "stacked", "expanded"} {
				t.Run(fmt.Sprintf("%dx%d/%s", width, height, layout), func(t *testing.T) {
					m := testModel()
					m.width, m.height, m.scopeSelected = width, height, true
					m.stacked, m.full = layout != "columns", layout == "expanded"
					m.worktree = 20
					for i := 1; i < 25; i++ {
						m.rows = append(m.rows, worktreeRow{0, 0})
					}
					before := strings.Split(ansi.Strip(m.View().Content), "\n")
					navHeight, diffHeight := m.paneHeights()
					m.busy, m.busyRevealed = true, true
					m.progress = monitor.Progress{Phase: "Reading worktrees", Completed: 2, Total: 4}
					during := strings.Split(ansi.Strip(m.View().Content), "\n")
					nextNav, nextDiff := m.paneHeights()
					if navHeight != nextNav || diffHeight != nextDiff {
						t.Fatal("refresh resized the viewports")
					}
					// Only the title and reserved progress row may change while scanning.
					for i := 3; i < len(before); i++ {
						if before[i] != during[i] {
							t.Fatalf("refresh moved content on row %d:\nbefore %q\nduring %q", i, before[i], during[i])
						}
					}
				})
			}
		}
	}
}

func TestStackedNavigationShowsSeveralWorktreesAndPagesThroughThem(t *testing.T) {
	m := testModel()
	m.height, m.stacked, m.focus = 24, true, 0
	m.rows, m.snapshot.Repositories[0].Worktrees = nil, nil
	for i := 0; i < 12; i++ {
		m.snapshot.Repositories[0].Worktrees = append(m.snapshot.Repositories[0].Worktrees, monitor.Worktree{Path: fmt.Sprintf("/tree-%d", i), Branch: fmt.Sprintf("branch-%02d", i)})
		m.rows = append(m.rows, worktreeRow{0, i})
	}
	view := ansi.Strip(m.View().Content)
	for _, name := range []string{"branch-00", "branch-01", "branch-02", "branch-03"} {
		if !strings.Contains(view, name) {
			t.Fatalf("compact navigation hides %s:\n%s", name, view)
		}
	}
	if !strings.Contains(view, "WORKTREES 1/12 ↑↓") {
		t.Fatal("missing selection count or navigation hint")
	}
	next, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyPgDown})
	m = next.(model)
	if m.worktree != 4 || !strings.Contains(ansi.Strip(m.View().Content), "▌       "+worktreeIcon+" [linked] "+branchIcon+" branch-04") {
		t.Fatal("page navigation skipped or hid the next worktree")
	}
}

func TestAllShortcutRevealsWorktreesHiddenBySavedFilter(t *testing.T) {
	m := testModel()
	m.snapshot.Repositories = nil
	for _, group := range []string{"owned", "other", "uncertain"} {
		m.snapshot.Repositories = append(m.snapshot.Repositories, monitor.Repository{
			Path: "/" + group, Ownership: monitor.Ownership{Group: group},
			Worktrees: []monitor.Worktree{{Path: "/" + group, Branch: group}},
		})
	}
	m.scope, m.savedScope, m.scopeSelected = "other", "other", true
	m.focus = 1
	m.rebuildRows()
	m.full, m.help = true, true
	next, _ := m.Update(tea.KeyPressMsg{Code: 'a'})
	m = next.(model)
	if len(m.rows) != 3 || m.scope != "all" || m.savedScope != "all" || m.focus != 0 || m.full || m.help {
		t.Fatal("show all did not reveal every discovered worktree")
	}
}

func TestLinkedCheckoutDiscoveredFirstKeepsRepositoryName(t *testing.T) {
	m := testModel()
	m.stacked = true
	m.snapshot.Repositories[0].Path = "/worktrees/feature"
	m.snapshot.Repositories[0].Worktrees = []monitor.Worktree{
		{Path: "/src/project", Branch: "main"},
		{Path: "/worktrees/feature", Branch: "feature"},
	}
	m.rows = []worktreeRow{{0, 0}, {0, 1}}
	view := ansi.Strip(m.View().Content)
	if !strings.Contains(view, "− "+repoIcon+" project  /src/") || !strings.Contains(view, "[main] "+branchIcon+" main") || !strings.Contains(view, "[linked] "+branchIcon+" feature") {
		t.Fatal("linked checkout name replaced the repository name")
	}
}

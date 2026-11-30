package ui

import (
	"path/filepath"
	"testing"

	"github.com/abstractivemachines/branchwatch/internal/monitor"
)

func TestLinkedToggleKeepsOtherFiltersAndPersistsThem(t *testing.T) {
	for _, scope := range []string{"owned", "other", "uncertain", "all"} {
		for _, filter := range []string{"", "dirty", "conflicts", "staged", "untracked"} {
			t.Run(scope+"/"+filter, func(t *testing.T) {
				m := testModel()
				m.statePath = filepath.Join(t.TempDir(), "ui.json")
				m.scope, m.savedScope, m.scopeSelected, m.filter = scope, scope, true, filter
				m.snapshot.Repositories = nil
				for _, group := range []string{"owned", "other", "uncertain"} {
					status := &monitor.Status{Staged: 1, Unstaged: 1, Untracked: 1, Conflicts: 1}
					m.snapshot.Repositories = append(m.snapshot.Repositories, monitor.Repository{
						Path: "/" + group, Ownership: monitor.Ownership{Group: group},
						Worktrees: []monitor.Worktree{
							{Path: "/" + group, Branch: "main", Kind: "main", Status: status},
							{Path: "/worktrees/" + group, Branch: "topic", Kind: "linked", Status: status},
						},
					})
				}
				m.rebuildRows()
				originalCount := len(m.rows)
				for _, linked := range []bool{true, false} {
					m = press(m, 'w')
					if m.scope != scope || m.savedScope != scope || !m.scopeSelected || m.filter != filter || m.linkedOnly != linked {
						t.Fatalf("toggle changed another filter: %+v", m.uiState())
					}
					want := originalCount
					if linked {
						want /= 2
					}
					if len(m.rows) != want {
						t.Fatalf("visible entries=%d, want %d", len(m.rows), want)
					}
					for _, row := range m.rows {
						repo := m.snapshot.Repositories[row.repo]
						if scope != "all" && repoGroup(repo) != scope {
							t.Fatal("toggle included another ownership list")
						}
						if linked && worktreeKind(repo, row.tree) != "linked" {
							t.Fatal("linked-only includes a main worktree")
						}
					}
					m = finishUIStateSaves(t, m)
					saved, err := loadUIState(m.statePath)
					if err != nil || saved.Scope != scope || saved.Filter != filter || saved.LinkedOnly != linked {
						t.Fatalf("saved filters=%+v, err=%v", saved, err)
					}
				}
			})
		}
	}
}

func TestLinkedToggleWithNoMatchesKeepsListAndStartupPreference(t *testing.T) {
	m := testModel()
	m.scope, m.scopeSelected = "owned", true // Automatically chosen, not an explicit saved preference.
	m.snapshot.Repositories[0].Ownership.Group = "owned"
	m.rebuildRows()
	m = press(m, 'w')
	if len(m.rows) != 0 || m.scope != "owned" || m.savedScope != "" || m.worktreeToggleHint() != "w main+linked" {
		t.Fatal("empty linked-only result widened or saved the ownership scope")
	}
	m = press(m, 'w')
	if len(m.rows) != 1 || m.scope != "owned" || m.savedScope != "" || m.current().Path != "/repo" || m.worktreeToggleHint() != "w linked only" {
		t.Fatal("toggle off failed to return to the original list")
	}
}

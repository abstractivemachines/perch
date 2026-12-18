package ui

import (
	"fmt"
	"maps"
	"strings"
	"testing"

	"github.com/abstractivemachines/perch/internal/monitor"
	"github.com/charmbracelet/x/ansi"
)

// scopeLabels returns each list tab's text without styling, keyed by its list.
func scopeLabels(m model) map[string]string {
	labels := map[string]string{}
	for _, control := range m.scopeControls() {
		if key, ok := strings.CutPrefix(control.action, "scope:"); ok {
			labels[key] = strings.TrimSpace(ansi.Strip(control.text))
		}
	}
	return labels
}

// countsModel is sortingModel plus an inventory-only Other repository, whose
// worktree has no status, as Perch never reads one for Other repositories.
func countsModel() model {
	m := sortingModel() // alpha (Yours): main + linked; beta (Uncertain): main
	m.snapshot.Repositories = append(m.snapshot.Repositories, monitor.Repository{
		Path: "/gamma", CommonDir: "/gamma/.git", InventoryOnly: true, Ownership: monitor.Ownership{Group: "other"},
		Worktrees: []monitor.Worktree{{Path: "/gamma", Branch: "main"}},
	})
	m.rebuildRows()
	return m
}

func TestScopeTabsCountWorktrees(t *testing.T) {
	m := sortingModel()
	want := map[string]string{"owned": "Yours 2", "other": "Other 0", "uncertain": "Uncertain 1", "excluded": "Excluded 0", "all": "All 3"}
	if got := scopeLabels(m); !maps.Equal(got, want) {
		t.Fatalf("tabs = %v, want %v", got, want)
	}
	alpha := m.snapshot.Repositories[0]
	m.excludedWorktrees = map[string]bool{monitor.WorktreeID(alpha, alpha.Worktrees[0]): true}
	want = map[string]string{"owned": "Yours 1", "other": "Other 0", "uncertain": "Uncertain 1", "excluded": "Excluded 1", "all": "All 3"}
	if got := scopeLabels(m); !maps.Equal(got, want) {
		t.Fatalf("with alpha's main excluded, tabs = %v, want %v", got, want)
	}
}

func TestSelectedScopeTabShowsFilteredCount(t *testing.T) {
	m := sortingModel() // the All list is selected
	m.linkedOnly = true
	want := map[string]string{"owned": "Yours 2", "other": "Other 0", "uncertain": "Uncertain 1", "excluded": "Excluded 0", "all": "All 1/3"}
	if got := scopeLabels(m); !maps.Equal(got, want) {
		t.Fatalf("linked only: tabs = %v, want %v", got, want)
	}
	m.linkedOnly = false
	m.filter, m.scope = "dirty", "uncertain"
	m.snapshot.Repositories[1].Worktrees[0].Status = &monitor.Status{}
	want = map[string]string{"owned": "Yours 2", "other": "Other 0", "uncertain": "Uncertain 0/1", "excluded": "Excluded 0", "all": "All 3"}
	if got := scopeLabels(m); !maps.Equal(got, want) {
		t.Fatalf("dirty filter: tabs = %v, want %v", got, want)
	}
	m.scope = "owned" // nothing hidden here, so no fraction
	want = map[string]string{"owned": "Yours 2", "other": "Other 0", "uncertain": "Uncertain 1", "excluded": "Excluded 0", "all": "All 3"}
	if got := scopeLabels(m); !maps.Equal(got, want) {
		t.Fatalf("nothing hidden in Yours, but tabs = %v, want %v", got, want)
	}
	m.scope, m.history = "uncertain", true
	if got := scopeLabels(m); !maps.Equal(got, want) {
		t.Fatalf("history ignores the change filter, but tabs = %v, want %v", got, want)
	}
}

func TestEveryScopeTabStaysClickableAtMinimumWidth(t *testing.T) {
	m := testModel()
	m.width = 60
	m.filter = "dirty"
	clean := &monitor.Status{}
	m.snapshot.Repositories = nil
	for i := range 120 { // three-digit counts in Yours and All
		status := clean
		if i%3 == 0 {
			status = &monitor.Status{Unstaged: 1}
		}
		group := "owned"
		if i >= 100 {
			group = "other"
		}
		path := fmt.Sprintf("/repo%d", i)
		m.snapshot.Repositories = append(m.snapshot.Repositories, monitor.Repository{
			Path: path, CommonDir: path + "/.git", Ownership: monitor.Ownership{Group: group},
			Worktrees: []monitor.Worktree{{Path: path, Branch: "main", Status: status}},
		})
	}
	for _, tab := range scopeTabs {
		m.scope = tab.key
		m.rebuildRows()
		reachable := map[string]bool{}
		for x := range m.width {
			reachable[m.chromeAction(x, 1)] = true
		}
		for _, other := range scopeTabs {
			if !reachable["scope:"+other.key] {
				t.Errorf("with %s selected and a filter on, %s cannot be clicked at 60 columns: %q", tab.label, other.label, ansi.Strip(m.scopeLine()))
			}
		}
	}
}

func TestSelectedScopeTabMatchesWorktreePane(t *testing.T) {
	m := countsModel()
	alpha := m.snapshot.Repositories[0]
	m.excludedWorktrees = map[string]bool{monitor.WorktreeID(alpha, alpha.Worktrees[1]): true}
	m.snapshot.Repositories[1].Worktrees[0].Status = &monitor.Status{}
	for _, filter := range []string{"", "dirty", "untracked"} {
		for _, linked := range []bool{false, true} {
			for _, tab := range scopeTabs {
				m.filter, m.linkedOnly, m.scope = filter, linked, tab.key
				m.rebuildRows()
				if shown, _ := m.scopeCounts(); shown[tab.key] != len(m.rows) {
					t.Errorf("filter %q linked=%t: %s tab counts %d, pane lists %d", filter, linked, tab.label, shown[tab.key], len(m.rows))
				}
			}
		}
	}
}

func TestCollapsingKeepsScopeTabCounts(t *testing.T) {
	m := sortingModel()
	m.scope = "owned"
	m.rebuildRows()
	before := scopeLabels(m)
	m.collapsed = map[string]bool{repoKey(m.snapshot.Repositories[0]): true}
	m.rebuildRows()
	if len(m.rows) != 1 {
		t.Fatalf("collapsed alpha lists %d rows, want 1", len(m.rows))
	}
	if got := scopeLabels(m); !maps.Equal(got, before) {
		t.Fatalf("collapsing changed the tabs from %v to %v", before, got)
	}
}

func TestEmptyWorktreePaneNamesTheFilter(t *testing.T) {
	m := countsModel()
	m.snapshot.Repositories[1].Worktrees[0].Status = &monitor.Status{}
	for _, c := range []struct {
		scope, filter string
		linked        bool
		want          string
	}{
		{"uncertain", "dirty", false, "No dirty worktrees in Uncertain · 1 hidden · a resets"},
		{"uncertain", "", true, "No linked worktrees in Uncertain · 1 hidden · a resets"},
		{"owned", "conflicts", true, "No linked worktrees with conflicts in Yours · 2 hidden · a resets"},
		{"all", "staged", false, "No worktrees with staged changes · 4 hidden · a resets"},
		{"other", "dirty", false, "Status isn't read for Other · change filters hide all 1 · a resets"},
		{"excluded", "", false, "No worktrees in this list · press o to switch lists"},
	} {
		m.scope, m.filter, m.linkedOnly = c.scope, c.filter, c.linked
		m.rebuildRows()
		if len(m.rows) != 0 {
			t.Fatalf("%+v: expected an empty pane, got %d rows", c, len(m.rows))
		}
		if got := m.emptyListDetail(); got != c.want {
			t.Errorf("%+v:\n got %q\nwant %q", c, got, c.want)
		}
	}
	m.scope, m.filter, m.linkedOnly = "uncertain", "dirty", false
	m.rebuildRows()
	m.worktree = 0
	if view := ansi.Strip(m.View().Content); !strings.Contains(view, "No dirty worktrees in Uncertain") {
		t.Fatalf("empty pane does not name the filter:\n%s", view)
	}
}

func TestEmptyWorktreePaneWaitsForCachedStatus(t *testing.T) {
	m := countsModel()
	m.snapshot.Cached = true
	for _, repo := range m.snapshot.Repositories {
		for i := range repo.Worktrees {
			repo.Worktrees[i].Status = nil
		}
	}
	m.scope, m.filter = "owned", "dirty"
	m.rebuildRows()
	if len(m.rows) != 0 {
		t.Fatalf("expected an empty pane, got %d rows", len(m.rows))
	}
	if got, want := m.emptyListDetail(), "Reading status · dirty worktrees appear when it finishes"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

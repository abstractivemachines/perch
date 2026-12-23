package ui

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/abstractivemachines/perch/internal/monitor"
	"github.com/charmbracelet/x/ansi"
)

func openMenu(m model) model {
	next, _ := m.Update(tea.MouseClickMsg{X: 3, Y: 7, Button: tea.MouseRight})
	return next.(model)
}

func menuIndexOf(t *testing.T, m model, action string) int {
	t.Helper()
	index := slices.IndexFunc(m.menuItems(), func(i menuItem) bool { return i.action == action })
	if index < 0 {
		t.Fatalf("no menu item runs %q", action)
	}
	return index
}

// menuPick chooses an action with Enter.
func menuPick(t *testing.T, m model, action string) model {
	t.Helper()
	m = openMenu(m)
	if !m.menu {
		t.Fatal("right-click did not open the menu")
	}
	m.menuIndex = menuIndexOf(t, m, action)
	next, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	return next.(model)
}

func TestMenuShowsTheKeyThatRunsEachAction(t *testing.T) {
	m := combinedRepositoryModel()
	m.height = 60
	m = openMenu(m)
	lines := m.menuLines()
	for i, item := range m.menuItems() {
		want := strings.TrimPrefix(strings.TrimPrefix(item.action, "key:"), "worktree:")
		if strings.HasPrefix(item.action, "filter:") {
			want = "" // t cycles through these; no key selects one.
		}
		if item.key != want {
			t.Errorf("%q shows %q but runs %q", item.text, item.key, item.action)
		}
		row := slices.IndexFunc(lines, func(line string) bool { return strings.HasSuffix(ansi.Strip(line), item.text) })
		if row < 0 || ansi.Cut(ansi.Strip(lines[row]), 3, 11) != fmt.Sprintf("%-8s", item.keyLabel()) {
			t.Errorf("item %d, %q, is not drawn beside its key", i, item.text)
		}
	}
}

func TestMenuKeysRunFromTheOpenMenu(t *testing.T) {
	m := combinedRepositoryModel()
	labels := map[string]string{}
	for _, item := range m.menuItems() {
		if labels[item.key] = item.keyLabel(); item.key == "" {
			continue
		}
		next, _ := openMenu(m).Update(actionKey(item.key))
		if next.(model).menu {
			t.Errorf("%s is shown in the menu but does nothing there", item.key)
		}
		cancelModel(next.(model))
	}
	if labels["space"] != "Space" || labels["shift+left"] != "Shift+←" || labels["shift+right"] != "Shift+→" {
		t.Errorf("wrong key names: %q", labels)
	}
	m = openMenu(m)
	if m = press(m, 'j'); !m.menu || m.menuIndex != 1 {
		t.Fatal("j no longer moves through the menu")
	}
	if m = press(m, 'S'); m.menu || m.sortMode() != "name" {
		t.Fatal("S in the menu did not change the sort")
	}
	if m = press(openMenu(m), 't'); m.menu || m.filter != "dirty" {
		t.Fatal("t in the menu did not cycle the change filter")
	}
	if m = press(openMenu(m), 'Z'); !m.menu {
		t.Fatal("a key no action has closed the menu")
	}
	if m = press(m, 'm'); m.menu {
		t.Fatal("m did not close the menu")
	}
	cancelModel(m)
}

func TestMenuGroupsAreHeadingsNotActions(t *testing.T) {
	m := combinedRepositoryModel()
	m.height = 60
	m = openMenu(m)
	var headings []string
	for y, line := range m.menuLines()[1:] {
		plain := ansi.Strip(line)
		if strings.HasPrefix(plain, "  ") || strings.HasPrefix(plain, selectionMark) {
			continue
		}
		headings = append(headings, strings.TrimSpace(plain))
		if clicked := clickAt(m, 2, 5+y); !clicked.menu || clicked.menuIndex != m.menuIndex {
			t.Fatalf("clicking the heading %q ran an action", plain)
		}
	}
	if want := []string{"View", "Filter", "Diff", "Repository", "App"}; !slices.Equal(headings, want) {
		t.Fatalf("headings %q, want %q", headings, want)
	}
}

// Headings take rows of their own, so what is drawn on a row and what a click
// there runs must come from the same layout at every scroll position.
func TestMenuRowsMatchTheirClicksInSmallWindows(t *testing.T) {
	for _, height := range []int{12, 20, 30} {
		m := combinedRepositoryModel()
		m.width, m.height, m.menu = 60, height, true
		items := m.menuItems()
		for m.menuIndex = range items {
			lines := m.menuLines()
			if len(lines) > m.bodyHeight()+1 {
				t.Fatalf("height %d: the menu draws %d lines", height, len(lines))
			}
			found := false
			for row, line := range lines[1:] {
				plain := ansi.Strip(line)
				item, ok := m.menuItemAt(row)
				if ok != strings.HasPrefix(ansi.Cut(plain, 1, 3), "  ") || ok && !strings.HasSuffix(plain, item.text) {
					t.Fatalf("height %d: row %d draws %q but runs %q", height, row, plain, item.text)
				}
				found = found || ok && item == items[m.menuIndex] && strings.HasPrefix(plain, selectionMark)
			}
			if !found {
				t.Fatalf("height %d: the selected item %q is off screen", height, items[m.menuIndex].text)
			}
		}
	}
}

func TestMenuPagingShowsEveryItem(t *testing.T) {
	for height := 12; height <= 60; height++ {
		m := combinedRepositoryModel()
		m.width, m.height, m.menu = 60, height, true
		items := m.menuItems()
		for _, key := range []rune{tea.KeyPgDown, tea.KeyPgUp} {
			seen := map[int]bool{}
			for range len(items) {
				for i, line := range m.menuVisible(items) {
					seen[line] = true
					if line < 0 && strings.TrimSpace(ansi.Strip(m.menuLines()[i+1])) == "" {
						t.Fatalf("height %d: blank heading", height)
					}
				}
				m = press(m, key)
			}
			for i, item := range items {
				if !seen[i] {
					t.Fatalf("height %d: paging never showed %q", height, item.text)
				}
			}
			if end := len(items) - 1; key == tea.KeyPgDown && m.menuIndex != end || key == tea.KeyPgUp && m.menuIndex != 0 {
				t.Fatalf("height %d: paging stopped at item %d", height, m.menuIndex)
			}
		}
	}
}

func TestMenuHighlightFollowsItsActionWhenItemsChange(t *testing.T) {
	m := openMenu(combinedRepositoryModel())
	m.snapshot.Repositories[0].Ownership.Group = "uncertain"
	m.menuIndex = menuIndexOf(t, m, "key:?")
	before := len(m.menuItems())
	next := copyActivitySnapshot(m.snapshot)
	next.Repositories[0].Ownership.Group = "other"
	updated, _ := m.Update(snapshotMsg(next))
	m = updated.(model)
	if len(m.menuItems()) >= before {
		t.Fatal("the fixture removed no menu item")
	}
	if got := m.menuItems()[m.menuIndex].action; got != "key:?" {
		t.Fatalf("the highlight moved from Help to %q", got)
	}
	cancelModel(m)
}

func TestMenuNamesTheWorktreeItActsOn(t *testing.T) {
	m := combinedRepositoryModel()
	m.snapshot.Repositories[0].Ownership.Group = "owned"
	m.worktree, m.history = 1, true
	text := m.menuItems()[menuIndexOf(t, m, "worktree:x")].text
	if want := repositoryName(m.snapshot.Repositories[0]) + " / " + m.current().Branch; !strings.HasSuffix(text, ": "+want) {
		t.Fatalf("excluding from history reads %q, want it to name %q", text, want)
	}
	m.history, m.full, m.focus = false, true, 2
	if m = menuPick(t, m, "worktree:z"); m.full || m.focus != 0 {
		t.Fatal("collapsing from a full-screen diff left the focus on a hidden pane")
	}
	m.full = true
	if m = menuPick(t, m, "key:3"); m.full || m.focus != 2 {
		t.Fatal("3 in the menu does not do what 3 does")
	}
	cancelModel(m)
}

func TestMenuButtonIsGreyAndNamesItsKey(t *testing.T) {
	line := strings.Split(testModel().View().Content, "\n")[0]
	if !strings.HasSuffix(line, muted+"  m menu"+reset) {
		t.Fatalf("menu button drawn as %q", line)
	}
}

func TestMenuSettingsReturnToTheViewTheyWereOpenedFrom(t *testing.T) {
	views := map[string]func(*model) *bool{
		"help":      func(m *model) *bool { return &m.help },
		"branches":  func(m *model) *bool { return &m.branches },
		"config":    func(m *model) *bool { return &m.config },
		"ownership": func(m *model) *bool { return &m.ownership },
		"search":    func(m *model) *bool { return &m.search },
		"history":   func(m *model) *bool { return &m.history },
	}
	changed := map[string]func(before, after model) bool{
		"key:T":     func(a, b model) bool { return a.activityScale() != b.activityScale() },
		"key:S":     func(a, b model) bool { return a.sortMode() != b.sortMode() },
		"key:L":     func(a, b model) bool { return a.stacked != b.stacked },
		"key:0":     func(a, b model) bool { return b.worktreePercent == 0 },
		"key:v":     func(a, b model) bool { return a.split != b.split },
		"key:s":     func(a, b model) bool { return a.staged != b.staged },
		"key:e":     func(a, b model) bool { return a.unfold != b.unfold },
		"key:r":     func(a, b model) bool { return b.busy },
		"key:space": func(a, b model) bool { return a.paused != b.paused },
	}
	if len(changed) != len(menuSettings) {
		t.Fatal("a menu setting is not covered here")
	}
	for name, view := range views {
		for action, differs := range changed {
			m := combinedRepositoryModel()
			m.worktreePercent, m.query = 40, "topic"
			*view(&m) = true
			got := menuPick(t, m, action)
			if !*view(&got) || got.menu || got.query != "topic" {
				t.Errorf("%s from %s did not return there", action, name)
			}
			if !differs(m, got) {
				t.Errorf("%s from %s changed nothing", action, name)
			}
			cancelModel(got)
		}
		m := combinedRepositoryModel()
		*view(&m) = true
		if got := menuPick(t, m, "key:2"); *view(&got) || got.focus != 1 {
			t.Errorf("focusing files from %s stayed there", name)
		}
	}
}

// previewFixture has the dashboard file's diff open beside the history, tall
// and wide enough to scroll.
func previewFixture(t *testing.T) model {
	t.Helper()
	m := historyFixture(t)
	r := activityRecord{RepoKey: repoKey(m.snapshot.Repositories[0]), RepoPath: m.current().Path, RepoName: "project", Group: "owned", Worktree: m.current().Path, File: "file.txt", Action: "edited", At: wallNow().Add(-time.Minute)}
	m.historyRecords = map[string]activityRecord{r.key(): r}
	m.history = true
	var patch strings.Builder
	patch.WriteString("--- a/file.txt\n+++ b/file.txt\n")
	for at := 1; at <= 201; at += 100 {
		fmt.Fprintf(&patch, "@@ -%d,41 +%d,41 @@\n-old\n+new\n%s", at, at, strings.Repeat(" context\n", 40))
	}
	m.historyPreview = historyDiffPreview{record: r, section: diffSection{ready: true, diff: monitor.Diff{Text: patch.String()}}}
	section := &m.historyPreview.section
	section.prepared = prepareDiff(section.diff.Text, "file.txt")
	for shape := range section.heights {
		section.heights[shape] = len(section.prepared.plans[shape].rows)
	}
	return m
}

func TestMenuDiffActionsApplyToTheHistoryPreview(t *testing.T) {
	changed := map[string]func(before, after model) bool{
		"key:s": func(a, b model) bool {
			return a.historyPreview.section.key.staged != b.historyPreview.section.key.staged
		},
		"key:v":           func(a, b model) bool { return a.split != b.split },
		"key:e":           func(a, b model) bool { return a.unfold != b.unfold },
		"key:n":           func(a, b model) bool { return b.historyPreview.scroll > a.historyPreview.scroll },
		"key:p":           func(a, b model) bool { return b.historyPreview.scroll < a.historyPreview.scroll },
		"key:shift+right": func(a, b model) bool { return b.historyPreview.horizontal > a.historyPreview.horizontal },
		"key:shift+left":  func(a, b model) bool { return b.historyPreview.horizontal < a.historyPreview.horizontal },
	}
	for action, differs := range changed {
		for _, focused := range []bool{false, true} {
			m := previewFixture(t)
			m.historyPreview.focused = true
			m = press(press(m, 'n'), 'n')
			m.historyPreview.horizontal, m.historyPreview.focused = 32, focused
			if action == "key:n" {
				m.historyPreview.scroll = 0
			}
			got := menuPick(t, m, action)
			if !got.history || got.historyPreview.record.File != "file.txt" || got.historyPreview.focused != focused || got.staged != m.staged || got.scroll != m.scroll {
				t.Errorf("%s left the history diff, moved its focus, or changed the dashboard's", action)
			}
			if !differs(m, got) {
				t.Errorf("%s did nothing to the history diff", action)
			}
			cancelModel(got)
		}
	}
}

func TestMenuSettingsKeepAnOpenHistoryPreview(t *testing.T) {
	for _, action := range []string{"key:T", "key:S", "key:L", "key:0", "key:r", "key:space", "key:o"} {
		m := previewFixture(t)
		m.historyPreview.focused = true
		got := menuPick(t, m, action)
		if !got.history || got.historyPreview.record.File != "file.txt" || !got.historyPreview.focused {
			t.Errorf("%s closed the diff beside the history or moved the focus", action)
		}
		if action == "key:o" && got.scope == m.scope {
			t.Error("o in the menu did not switch lists from history")
		}
		cancelModel(got)
	}
}

func TestRefreshWhilePausedReloadsTheHistoryPreview(t *testing.T) {
	for _, manual := range []bool{false, true} {
		m := previewFixture(t)
		m.paused = true
		generation := m.historyDiffGeneration
		next, _ := m.Update(refreshMsg{result: monitor.RefreshResult{Snapshot: m.snapshot, Full: true}, manual: manual})
		if got := next.(model); (got.historyDiffGeneration != generation) != manual {
			t.Errorf("paused refresh, requested=%t: preview reloaded=%t", manual, !manual)
		}
		cancelModel(next.(model))
	}
}

package ui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/abstractivemachines/branchwatch/internal/monitor"
	"github.com/charmbracelet/x/ansi"
)

func clickAt(m model, x, y int) model {
	next, _ := m.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	return next.(model)
}
func clickText(t *testing.T, m model, y int, label string) model {
	t.Helper()
	line := ansi.Strip(strings.Split(m.View().Content, "\n")[y])
	at := strings.Index(line, label)
	if at < 0 {
		t.Fatalf("%q not visible on row %d: %q", label, y, line)
	}
	return clickAt(m, ansi.StringWidth(line[:at]), y)
}
func menuChoose(t *testing.T, m model, label string) model {
	t.Helper()
	m = clickText(t, m, 0, "[Menu]")
	for attempts := 0; attempts < 40; attempts++ {
		lines := strings.Split(m.View().Content, "\n")
		for y := 5; y < m.height-2; y++ {
			if strings.Contains(ansi.Strip(lines[y]), label) {
				return clickText(t, m, y, label)
			}
		}
		next, _ := m.Update(tea.MouseWheelMsg{X: 4, Y: 7, Button: tea.MouseWheelDown})
		m = next.(model)
	}
	t.Fatalf("menu action %q not reachable", label)
	return m
}
func cancelModel(m model) {
	if m.cancelHistoryDiff != nil {
		m.cancelHistoryDiff()
	}
	if m.cancelDiff != nil {
		m.cancelDiff()
	}
	if m.cancelStats != nil {
		m.cancelStats()
	}
}

func TestMouseTabsFiltersFooterAndMenuPersist(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	m := combinedRepositoryModel()
	m.restoreUIState()
	m.stacked = true
	m.width = 220
	m = clickText(t, m, 1, "Yours")
	if m.scope != "owned" || m.savedScope != "owned" {
		t.Fatal("scope tab did not select Yours")
	}
	m = clickText(t, m, m.height-1, "S sort")
	if m.sortMode() != "name" {
		t.Fatal("sort control did not cycle")
	}
	m = clickText(t, m, 2, "all changes")
	if m.filter != "dirty" {
		t.Fatal("change filter did not cycle")
	}
	m = menuChoose(t, m, "Switch columns / navigation above diff")
	if m.stacked || m.menu {
		t.Fatal("menu layout action failed")
	}
	m = finishUIStateSaves(t, m)
	state, err := loadUIState(m.statePath)
	if err != nil || state.Stacked || state.Scope != "owned" || state.Sort != "name" || state.Filter != "dirty" {
		t.Fatalf("mouse settings not persisted: %+v %v", state, err)
	}
	m = menuChoose(t, m, "Inspect ownership and full paths")
	if !m.ownership {
		t.Fatal("ownership view unreachable from mouse")
	}
	m = clickText(t, m, m.height-1, "Esc return")
	if m.ownership {
		t.Fatal("info footer did not close view")
	}
	m = menuChoose(t, m, "Help")
	next, _ := m.Update(tea.MouseWheelMsg{X: 3, Y: 7, Button: tea.MouseWheelDown})
	m = next.(model)
	if !m.help || m.infoScroll != 3 {
		t.Fatal("help wheel failed")
	}
	m = clickText(t, m, 5, "HELP")
	if m.help {
		t.Fatal("info title did not return")
	}
	cancelModel(m)
}

func TestMouseMenuSupportsSmallWindowsAndOverlayActions(t *testing.T) {
	m := combinedRepositoryModel()
	m.width, m.height = 60, 12
	m = menuChoose(t, m, "Show conflicts")
	if m.filter != "conflicts" || len(m.rows) != 0 {
		t.Fatal("small menu filter did not apply")
	}
	m = menuChoose(t, m, "Reset filters")
	if len(m.rows) != 2 {
		t.Fatal("empty list trapped mouse navigation")
	}
	m = menuChoose(t, m, "Expand diff")
	if !m.full {
		t.Fatal("menu cannot expand diff")
	}
	m = menuChoose(t, m, "Restore dashboard")
	if m.full {
		t.Fatal("menu cannot restore full diff")
	}
	m = clickText(t, m, 0, "[Menu]")
	before := m.menuIndex
	m = clickText(t, m, m.height-1, "↓ next")
	if !m.menu || m.menuIndex != before+1 {
		t.Fatal("menu footer navigated the underlying dashboard")
	}
	m = clickText(t, m, m.height-1, "Esc close")
	if m.menu {
		t.Fatal("menu footer cannot close")
	}
	m = menuChoose(t, m, "Search repositories")
	m.query = "anything"
	m.findResults()
	m = clickText(t, m, 1, "All")
	if m.search || m.query != "anything" {
		t.Fatal("scope click typed a shortcut into search")
	}
	m = menuChoose(t, m, "Search repositories")
	m = clickText(t, m, 2, "Sort:")
	if m.search || m.sortMode() != "name" {
		t.Fatal("sort click was swallowed by search")
	}
	cancelModel(m)
}

func TestMouseSearchAndBranchInventoryResolveExactCheckout(t *testing.T) {
	m := combinedRepositoryModel()
	m.snapshot.Repositories[0].Branches = []monitor.Branch{{Name: "trunk"}, {Name: "topic"}, {Name: "unattached"}}
	m = menuChoose(t, m, "Search repositories")
	for _, r := range "linked.txt" {
		m = press(m, r)
	}
	if len(m.searchResults) != 1 {
		t.Fatal("fixture search not unique")
	}
	m = clickAt(m, 4, 5)
	if m.search || m.current().Path != "/worktrees/topic" || m.focus != 1 {
		t.Fatal("clicking result failed to open linked file")
	}
	m = menuChoose(t, m, "Browse local branches")
	m = clickText(t, m, 7, "trunk")
	if m.branches || m.current().Path != "/src/team/project" {
		t.Fatal("branch click resolved the wrong checkout")
	}
	m = menuChoose(t, m, "Browse local branches")
	m = clickText(t, m, 11, "unattached")
	if !m.branches || m.current().Path != "/src/team/project" {
		t.Fatal("unattached branch changed checkout")
	}
	m = clickText(t, m, m.height-1, "Esc return")
	cancelModel(m)
}

func TestMouseDiffTitlesHorizontalWheelAndDivider(t *testing.T) {
	m := combinedRepositoryModel()
	m.file = 0
	p := m.geometry()[2]
	m = clickText(t, m, p.y-1, "unstaged")
	if !m.staged {
		t.Fatal("diff stage title not clickable")
	}
	m = clickText(t, m, p.y-1, "split")
	if m.split {
		t.Fatal("diff layout title not clickable")
	}
	focus, scroll := m.focus, m.scroll
	next, _ := m.Update(tea.MouseWheelMsg{X: p.x + 3, Y: p.y + 2, Button: tea.MouseWheelDown, Mod: tea.ModShift})
	m = next.(model)
	if m.horizontal != 8 || m.scroll != scroll || m.focus != focus {
		t.Fatal("Shift+wheel did not scroll only horizontally")
	}
	for _, offset := range []int{0, 1} {
		p := m.geometry()[0]
		y := p.y + p.h + offset
		m = clickAt(m, m.width-2, y)
		if m.drag != 1 {
			t.Fatal("stacked border or blank diff heading did not start resizing")
		}
		next, _ = m.Update(tea.MouseMotionMsg{X: m.width - 2, Y: y, Button: tea.MouseLeft})
		m = next.(model)
		if m.geometry()[0].h != p.h {
			t.Fatal("divider jumped without moving the pointer")
		}
		next, _ = m.Update(tea.MouseMotionMsg{X: 10, Y: y + 1, Button: tea.MouseLeft})
		m = next.(model)
		if m.geometry()[0].h != p.h+1 {
			t.Fatal("divider did not track the pointer")
		}
		next, _ = m.Update(tea.MouseReleaseMsg{Button: tea.MouseLeft})
		m = next.(model)
		if m.drag != 0 || m.navigationPercent == 0 {
			t.Fatal("drag did not finish")
		}
	}
	cancelModel(m)
}

func TestMouseControlBoundsUnicodeAndNoTextActions(t *testing.T) {
	parts := []uiControl{{cyan + "项目" + reset, "first"}, {"toggle", "second"}}
	if controlAt(parts, " · ", 3, 20) != "first" || controlAt(parts, " · ", 5, 20) != "" || controlAt(parts, " · ", 7, 20) != "second" || controlAt(parts, " · ", 7, 10) != "" {
		t.Fatal("control positions ignore cells or truncation")
	}
	m := combinedRepositoryModel()
	m.snapshot.Repositories[0].Worktrees[0].Status.Changes[0].Path = "split staged.txt"
	p := m.geometry()[2]
	before := m.split
	m = clickText(t, m, p.y-1, "split staged.txt")
	if m.split != before || m.staged {
		t.Fatal("filename text was interpreted as a control")
	}
	next, _ := m.Update(tea.MouseClickMsg{X: -1, Y: 5, Button: tea.MouseLeft})
	m = next.(model)
	if m.worktree != 0 {
		t.Fatal("out-of-bounds click changed selection")
	}
	m = clickText(t, m, 0, "[Menu]")
	next, _ = m.Update(tea.MouseWheelMsg{X: 2, Y: 7, Button: tea.MouseWheelRight})
	m = next.(model)
	if m.menuIndex != 0 {
		t.Fatal("horizontal wheel navigated menu vertically")
	}
	m.menuIndex = 999
	next, _ = m.Update(ageMsg(m.clock))
	m = next.(model)
	if m.menuIndex >= len(m.menuControls()) || len(m.menuLines()) < 2 {
		t.Fatal("menu selection became inaccessible after available actions changed")
	}
	cancelModel(m)
}

func TestMouseBlankMenuAndSearchRowsCannotActivateHiddenEntries(t *testing.T) {
	for _, height := range []int{12, 30} {
		m := combinedRepositoryModel()
		m.height = height
		m.width = 60
		m.menu = true
		for _, index := range []int{0, len(m.menuControls()) - 2} {
			m.menuIndex = index
			oldSort := m.sortMode()
			next, cmd := m.Update(tea.MouseClickMsg{X: 3, Y: height - 3, Button: tea.MouseLeft})
			got := next.(model)
			if !got.menu || got.menuIndex != index || got.sortMode() != oldSort || cmd != nil {
				t.Fatal("blank row activated invisible menu action")
			}
		}
		m.menu = false
		m.search = true
		m.query = ""
		m.findResults()
		for len(m.searchResults) <= m.bodyHeight() {
			m.searchResults = append(m.searchResults, m.searchResults...)
		}
		next, cmd := m.Update(tea.MouseClickMsg{X: 3, Y: height - 3, Button: tea.MouseLeft})
		got := next.(model)
		if !got.search || got.searchIndex != 0 || cmd != nil {
			t.Fatal("blank row opened invisible search result")
		}
	}
}

func TestMouseWorktreeSwitchRevealsSelectedFile(t *testing.T) {
	m := combinedRepositoryModel()
	for wi := range m.snapshot.Repositories[0].Worktrees {
		status := m.snapshot.Repositories[0].Worktrees[wi].Status
		status.Changes = nil
		for fi := 0; fi < 40; fi++ {
			status.Changes = append(status.Changes, monitor.Change{Path: fmt.Sprintf("checkout-%d-file-%02d.txt", wi, fi), Index: ".", Worktree: "M"})
		}
	}
	m.file, m.fileTop, m.fileManual = 12, 10, true
	p := m.geometry()[0]
	m = clickAt(m, p.x+12, p.y+1)
	if m.current().Path != "/worktrees/topic" || m.file != 0 || m.fileManual || m.fileTop != 0 || !strings.Contains(m.fileLines(4, 80)[0], "checkout-1-file-00.txt") {
		t.Fatal("switching worktree left selected file outside Files viewport")
	}
	m.file, m.fileTop, m.fileManual = 12, 10, true
	m.jumpToDiffFile(12)
	m.scroll += 2 // Reading inside file 12, not at its header.
	reading := m.scroll
	m = clickAt(m, p.x+12, p.y+1)
	if m.file != 12 || !m.fileManual || m.fileTop != 10 || m.scroll != reading {
		t.Fatal("clicking current checkout reset its file selection or reading position")
	}
	m = clickAt(m, p.x+12, p.y)
	if m.file != 0 || m.fileManual || !strings.Contains(m.fileLines(4, 80)[0], "checkout-0-file-00.txt") {
		t.Fatal("main header did not reset linked checkout's file viewport")
	}
	cancelModel(m)
}

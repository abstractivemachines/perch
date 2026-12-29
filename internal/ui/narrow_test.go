package ui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/abstractivemachines/perch/internal/monitor"
	"github.com/charmbracelet/x/ansi"
)

// manyRows gives the narrow window more worktrees and files than it can show.
func manyRows() model {
	m := narrowModel()
	repo := &m.snapshot.Repositories[0]
	first := repo.Worktrees[1]
	for i := range 40 {
		w := first
		w.Path, w.Branch = fmt.Sprintf("%s-%d", first.Path, i), fmt.Sprintf("branch-%d", i)
		repo.Worktrees = append(repo.Worktrees, w)
		repo.Worktrees[0].Status.Changes = append(repo.Worktrees[0].Status.Changes, monitor.Change{Path: fmt.Sprintf("z%02d.txt", i), Index: ".", Worktree: "M", Kind: "tracked"})
	}
	m.refilter()
	m.worktree, m.file, m.focus = 0, 0, 0
	return m
}

func resize(m model, width, height int) model {
	next, _ := m.Update(tea.WindowSizeMsg{Width: width, Height: height})
	return next.(model)
}

func screen(m model) []string { return strings.Split(ansi.Strip(m.View().Content), "\n") }

// narrowModel is about the size of a split beside an editor.
func narrowModel() model {
	m := combinedRepositoryModel()
	m.snapshot.SchemaVersion = 1
	m.stacked = false
	m.width, m.height = 39, 24
	return m
}

func TestNarrowWindowStacksEveryPaneAtFullWidth(t *testing.T) {
	titles := []string{"1 WORKTREES", "2 FILES", "3 DIFF"}
	for width := minimumWidth; width < narrowWidth; width++ {
		for height := minimumHeight; height <= 60; height++ {
			for focus := range 3 {
				m := narrowModel()
				m.width, m.height, m.focus = width, height, focus
				lines := screen(m)
				if len(lines) != height {
					t.Fatalf("%dx%d: drew %d lines", width, height, len(lines))
				}
				for _, line := range lines {
					if ansi.StringWidth(line) != width {
						t.Fatalf("%dx%d: line is %d wide: %q", width, height, ansi.StringWidth(line), line)
					}
				}
				p := m.geometry()
				next := 4 // The first row below the header.
				for i, r := range p {
					if (r.w > 0) != (height >= 15 || i == focus) {
						t.Fatalf("%dx%d focus %d: pane %d is %d wide", width, height, focus, i+1, r.w)
					}
					if r.w == 0 {
						continue
					}
					corner := "├"
					if next == 4 {
						corner = "╭"
					}
					if !strings.HasPrefix(lines[r.y-1], corner) {
						t.Fatalf("%dx%d: pane %d does not open with %s: %q", width, height, i+1, corner, lines[r.y-1])
					}
					if height >= 15 && i == focus && r.h*2 < m.bodyHeight()-2 {
						t.Fatalf("%dx%d: the focused pane has only %d of %d rows", width, height, r.h, m.bodyHeight())
					}
					if r.y-1 != next || r.x != 1 || r.w != width-2 || r.h < 1 || r.h > p[focus].h {
						t.Fatalf("%dx%d focus %d: pane %d misplaced: %+v", width, height, focus, i+1, p)
					}
					if !strings.HasPrefix(ansi.Cut(lines[r.y-1], 1, width), titles[i]) {
						t.Fatalf("%dx%d: no %s heading: %q", width, height, titles[i], lines[r.y-1])
					}
					next = r.y + r.h
				}
				if next != height-3 || lines[next] != "╰"+strings.Repeat("─", width-2)+" " {
					t.Fatalf("%dx%d focus %d: the panes end at row %d: %q", width, height, focus, next, lines[next])
				}
			}
		}
	}
}

func TestNarrowWindowKeepsTheChosenLayout(t *testing.T) {
	for _, stacked := range []bool{false, true} {
		m := narrowModel()
		m.stacked, m.worktreePercent, m.navigationPercent = stacked, 40, 45
		m = resize(m, 160, 40)
		wide := m.geometry()
		m = resize(m, 39, 24)
		if m.geometry() == wide {
			t.Fatal("the narrow window kept panes side by side")
		}
		for _, key := range []tea.KeyPressMsg{{Code: 'L'}, {Code: '0'}, {Code: tea.KeyRight, Mod: tea.ModCtrl}, {Code: tea.KeyDown, Mod: tea.ModCtrl}} {
			next, _ := m.Update(key)
			m = next.(model)
		}
		for _, item := range m.menuItems() {
			if item.key == "L" || item.key == "0" {
				t.Fatalf("the narrow menu offers %q, which does nothing", item.text)
			}
		}
		if strings.Contains(m.footer(), "L layout") {
			t.Fatal("the narrow footer offers L")
		}
		if m = resize(m, 160, 40); m.geometry() != wide {
			t.Fatalf("widening gave %+v, want %+v", m.geometry(), wide)
		}
		cancelModel(m)
	}
	if m := narrowModel(); resize(m, 60, 24).narrow() || !resize(m, 59, 24).narrow() {
		t.Fatal("the layouts change at the wrong width")
	}
}

func TestTinyWindowSaysWhatItNeeds(t *testing.T) {
	for _, size := range [][2]int{{minimumWidth - 1, 24}, {39, minimumHeight - 1}} {
		lines := screen(resize(narrowModel(), size[0], size[1]))
		if lines[0] != "Perch needs 30 × 12." || len(lines) != 2 || ansi.StringWidth(lines[1]) > 20 {
			t.Fatalf("%v: %q", size, lines)
		}
	}
	if strings.Contains(screen(resize(narrowModel(), minimumWidth, minimumHeight))[0], "needs") {
		t.Fatal("the smallest supported window was refused")
	}
}

// Activity is the dashboard's purpose, so a long branch gives way to its age.
func TestNarrowRowsKeepAgesAndStates(t *testing.T) {
	m := narrowModel()
	repo := &m.snapshot.Repositories[0]
	repo.Worktrees[1].Branch = "SW-7274-telemetry-flattener"
	path := repo.Worktrees[1].Path
	for _, tc := range []struct {
		age   time.Duration
		label string
	}{{5 * time.Second, "5s"}, {59 * time.Minute, "59m"}, {2*time.Hour + 15*time.Minute, "2h"}, {11*time.Hour + 59*time.Minute, "11h"}} {
		m.clock = wallNow()
		m.activity = map[string]time.Time{path: m.clock.Add(-tc.age), path + "/linked.txt": m.clock.Add(-tc.age)}
		m.width, m.stacked = 39, false
		row := ansi.Strip(m.navigationLines()[1].text)
		if !strings.Contains(row, worktreeIcon+" SW-7274-") || !strings.Contains(row, "… · changed "+tc.label) || strings.Contains(row, "ago") {
			t.Errorf("worktree row at %v: %q", tc.age, row)
		}
		m.worktree = 1
		if row := ansi.Strip(m.fileLines(5, 37)[0]); !strings.HasSuffix(row, "linked.txt +0 "+tc.label) {
			t.Errorf("file row at %v: %q", tc.age, row)
		}
		m.width, m.stacked = 160, true
		if row := ansi.Strip(m.navigationLines()[1].text); !strings.Contains(row, "[linked]") || !strings.HasSuffix(row, " ago") {
			t.Errorf("wide worktree row at %v: %q", tc.age, row)
		}
	}
}

func TestNarrowPanesAnswerClicksWhereTheyAreDrawn(t *testing.T) {
	m := narrowModel()
	for i := 1; i <= 8; i++ {
		m.snapshot.Repositories[0].Worktrees[1].Status.Changes = append(m.snapshot.Repositories[0].Worktrees[1].Status.Changes, monitor.Change{Path: fmt.Sprintf("z%d.txt", i), Index: ".", Worktree: "M", Kind: "tracked"})
	}
	find := func(text string) int {
		t.Helper()
		for y, line := range screen(m) {
			if y >= 4 && strings.Contains(line, text) {
				return y
			}
		}
		t.Fatalf("%q is not on screen", text)
		return 0
	}
	if m = clickAt(m, 10, find("topic")); m.worktree != 1 || m.focus != 0 {
		t.Fatal("clicking a worktree did not select it")
	}
	if m = clickAt(m, 10, find("z2.txt")); m.changes()[m.file].Path != "z2.txt" || m.focus != 1 {
		t.Fatal("clicking a file did not select it")
	}
	for _, stacked := range []bool{false, true} {
		saved := m
		saved.stacked = stacked
		if saved = clickAt(saved, 0, find("3 DIFF")); saved.focus != 2 || saved.drag != 0 {
			t.Fatalf("clicking the diff's heading: focus %d, drag %d, stacked %t", saved.focus, saved.drag, stacked)
		}
	}
	m.focus = 2
	if m = clickAt(m, 0, find("2 FILES")); m.focus != 1 || m.drag != 0 {
		t.Fatal("a heading between panes started a resize")
	}
	if m = clickAt(m, 3, m.height-3); m.drag != 0 {
		t.Fatal("the bottom border started a resize")
	}
	cancelModel(m)
}

func TestNarrowTitleFitsItsStateAndTime(t *testing.T) {
	wide := narrowModel()
	wide.width, wide.snapshot.Cached = 60, true
	if got := screen(wide)[0]; !strings.HasPrefix(got, " PERCH CACHED INVENTORY · VERIFYING") {
		t.Errorf("the title changed at 60 columns: %q", got)
	}
	m := narrowModel()
	at := m.snapshot.ObservedAt.Local().Format("15:04:05")
	title := func() string { return strings.TrimRight(ansi.Cut(screen(m)[0], 0, m.width-8-scaleWidth), " ") }
	if got := title(); got != " LIVE · "+at {
		t.Errorf("live title %q", got)
	}
	m.paused = true
	if got := title(); got != " PAUSED · "+at {
		t.Errorf("paused title %q", got)
	}
	m.width = minimumWidth
	if got := title(); got != " PAUSED" {
		t.Errorf("paused title at the minimum width %q", got)
	}
	m.paused, m.snapshot.Cached = false, true
	if got := title(); got != " CACHED" {
		t.Errorf("cached title at the minimum width %q", got)
	}
}

func TestNarrowHelpAndOwnershipWrapInsteadOfCutting(t *testing.T) {
	// Wrapping may break a line at a hyphen, so compare without the spaces.
	words := func(lines ...string) string {
		return strings.Join(strings.Fields(ansi.Strip(strings.Join(lines, " "))), "")
	}
	for _, width := range []int{minimumWidth, 39, narrowWidth - 1} {
		m := narrowModel()
		m.width = width
		m.snapshot.Repositories[0].Ownership.Reason = "Local ownership inferred from your filesystem account"
		m.snapshot.Repositories[0].Worktrees[0].Config = []monitor.ConfigEntry{{Key: "remote.origin.url", Value: "git@example.invalid:team/a-long-project-name-that-needs-more-than-one-row.git", Scope: "local"}}
		for name, open := range map[string]func(){"help": func() { m.help = true }, "ownership": func() { m.ownership = true }, "config": func() { m.config = true }} {
			open()
			lines := m.infoLines()
			for _, line := range lines {
				if ansi.StringWidth(line) > width {
					t.Fatalf("%s at %d columns is cut: %q", name, width, line)
				}
			}
			if name == "help" && words(lines...) != words(m.infoContent()...) {
				t.Fatalf("wrapping help at %d columns changed its text", width)
			}
			if name == "ownership" && !strings.Contains(words(lines...), words(m.snapshot.Repositories[0].Ownership.Reason)) {
				t.Fatalf("wrapping ownership at %d columns lost its reason", width)
			}
			m.help, m.ownership, m.config = false, false, false
		}
	}
}

func TestNarrowHistoryShowsOneSideAtATime(t *testing.T) {
	m := previewFixture(t)
	m = resize(m, 39, 24)
	m.historyPreview.focused = true
	m = press(m, 'n')
	scroll := m.historyPreview.scroll
	if scroll == 0 || !strings.Contains(screen(m)[5], "╭DIFF") || m.historyGeometry()[1].w != 37 {
		t.Fatalf("the diff did not take the window: scroll %d, %q", scroll, screen(m)[5])
	}
	if m = press(m, tea.KeyLeft); !strings.Contains(screen(m)[5], "╭HISTORY") || !strings.HasSuffix(strings.TrimSpace(screen(m)[6]), " · 1m") {
		t.Fatalf("Left did not return to the list and its ages: %q", screen(m)[5:7])
	}
	if m = press(m, tea.KeyRight); m.historyPreview.scroll != scroll || !strings.Contains(screen(m)[5], "╭DIFF") {
		t.Fatalf("the diff lost its place: %d, was %d", m.historyPreview.scroll, scroll)
	}
	for height := minimumHeight; height < 40; height++ {
		for _, focused := range []bool{false, true} {
			m.width, m.height, m.historyPreview.focused = 39, height, focused
			if lines := screen(m); len(lines) != height || ansi.StringWidth(lines[6]) != 39 {
				t.Fatalf("history does not fit 39x%d", height)
			}
		}
	}
	cancelModel(m)
}

// The age gives way before the repository's name does.
func TestNarrowRepositoryRowsKeepTheirName(t *testing.T) {
	m := narrowModel()
	repo := &m.snapshot.Repositories[0]
	m.clock = wallNow()
	m.activity = map[string]time.Time{repo.Worktrees[0].Path: m.clock.Add(-59 * time.Minute), repo.Worktrees[1].Path: m.clock.Add(-59 * time.Minute)}
	repo.Worktrees[0].Branch, repo.Worktrees[1].Branch = "main", "SW-7274-telemetry-flattener"
	for m.width = 33; m.width < narrowWidth; m.width++ {
		lines := m.navigationLines()
		heading, linked := ansi.Strip(lines[0].text), ansi.Strip(lines[1].text)
		if !strings.Contains(heading, " proj") || !strings.Contains(heading, "main · changed") {
			t.Errorf("%d columns lost the repository or its state: %q", m.width, heading)
		}
		if m.width >= 39 && !strings.HasSuffix(heading, "changed 59m") {
			t.Errorf("%d columns dropped an age that fits: %q", m.width, heading)
		}
		if !strings.Contains(linked, "SW-7274") || !strings.HasSuffix(linked, "changed 59m") {
			t.Errorf("%d columns lost the branch or its age: %q", m.width, linked)
		}
	}
}

func TestNarrowPaneKeepsItsSelectionWhenItShrinks(t *testing.T) {
	for _, height := range []int{16, 20, 24, 30, 40} {
		for i := range 2 {
			m := manyRows()
			m.focus = i
			m = resize(m, 33, height)
			wheel := func(times int) {
				for range times {
					next, _ := m.Update(tea.MouseWheelMsg{X: 5, Y: m.geometry()[i].y, Button: tea.MouseWheelDown})
					m = next.(model)
				}
			}
			wheel(1)
			p := m.geometry()[i]
			m = clickAt(m, 10, p.y+p.h-1)
			if row := screen(m)[p.y+p.h-1]; !strings.HasPrefix(row, "│▌") {
				t.Fatalf("height %d: the click did not select pane %d's bottom row: %q", height, i+1, row)
			}
			if m = press(m, tea.KeyRight); !m.selectionShown(i) {
				t.Errorf("height %d: moving right hid pane %d's selection", height, i+1)
			}
			// Rows the wheel moved away from the selection stay where they were put.
			m = press(m, tea.KeyLeft)
			wheel(9)
			if m.selectionShown(i) {
				t.Fatalf("height %d: the wheel left pane %d's selection in view", height, i+1)
			}
			if m = press(m, tea.KeyRight); m.selectionShown(i) {
				t.Errorf("height %d: moving right undid the wheel in pane %d", height, i+1)
			}
			cancelModel(m)
		}
	}
	// A wide window's scrolled list is left alone.
	m := resize(manyRows(), 160, 40)
	p := m.geometry()[0]
	next, _ := m.Update(tea.MouseWheelMsg{X: 5, Y: p.y, Button: tea.MouseWheelDown})
	m = clickAt(next.(model), 10, p.y+p.h-1)
	if m = resize(m, 160, 20); !m.navManual {
		t.Error("resizing a wide window undid the wheel")
	}
	cancelModel(m)
}

func TestNarrowDoubleClickSelectsOneRow(t *testing.T) {
	m := manyRows()
	m.worktree, m.focus = 20, 1
	m = resize(m, 33, 24)
	p := m.geometry()[0]
	y := p.y + p.h - 2 // Above the selected row.
	m = clickAt(m, 10, y)
	picked := m.worktree
	if picked == 20 || m.focus != 0 {
		t.Fatalf("the first click selected row %d with focus %d", picked, m.focus)
	}
	if m = clickAt(m, 10, y); m.worktree != picked {
		t.Fatalf("the second click moved the selection from %d to %d", picked, m.worktree)
	}
	m.resizeClick.at = m.resizeClick.at.Add(-time.Second)
	if m = clickAt(m, 10, y); m.worktree == picked {
		t.Fatal("a later click on another row was ignored")
	}
	cancelModel(m)
}

func TestNarrowingEndsADividerDrag(t *testing.T) {
	m := narrowModel()
	m.stacked = true
	m = resize(m, 160, 40)
	p := m.geometry()
	if m = clickAt(m, p[1].x-1, p[1].y+1); m.drag != 2 {
		t.Fatal("the drag did not start")
	}
	m = resize(m, 33, 24)
	next, _ := m.Update(tea.MouseMotionMsg{X: 32, Y: 10, Button: tea.MouseLeft})
	if m = resize(next.(model), 160, 40); m.geometry() != p {
		t.Fatalf("the narrow window moved the wide divider: %+v, want %+v", m.geometry(), p)
	}
}

func TestResizingKeepsHelpScrolledIntoItsText(t *testing.T) {
	m := narrowModel()
	m.help = true
	m.infoScroll = len(m.infoLines()) - 1
	if m = resize(m, 160, 40); m.infoScroll != len(m.infoLines())-1 {
		t.Fatalf("scrolled to line %d of %d", m.infoScroll, len(m.infoLines()))
	}
}

func TestNarrowingKeepsTheHistoryDiffsPlace(t *testing.T) {
	m := previewFixture(t)
	m.split = true
	m.historyPreview.section.key = diffKey{worktree: m.historyPreview.record.Worktree, path: "file.txt", kind: "tracked"}
	m = resize(m, 220, 40)
	m.historyPreview.focused = true
	top := func() int { return m.historyDiffModel().diffAnchor().line }
	// Past the first changed blocks, a line's row differs between layouts.
	for _, key := range "nnnjjj" {
		m = press(m, key)
	}
	want, scroll := top(), m.historyPreview.scroll
	for _, width := range []int{33, 90, 59, 220} {
		if m = resize(m, width, 40); top() != want {
			t.Fatalf("at %d columns the diff starts at line %d, want %d", width, top(), want)
		}
		if width == 33 && m.historyPreview.scroll == scroll {
			t.Fatal("the fixture's rows match in both layouts")
		}
	}
	cancelModel(m)
}

func TestLayoutKeyDoesNothingWhileNarrow(t *testing.T) {
	m := press(narrowModel(), 'f')
	if m = press(m, 'L'); !m.full || m.stacked {
		t.Fatal("L left the full-width diff or changed the layout")
	}
}

func TestNarrowPagingMovesByTheRowsShown(t *testing.T) {
	for i := range 2 {
		m := manyRows()
		m.focus = i
		shown := m.geometry()[i].h
		m = press(m, tea.KeyPgDown)
		if at := []int{m.worktree, m.file}[i]; at != shown {
			t.Errorf("Page Down in pane %d moved %d rows of %d shown", i+1, at, shown)
		}
		cancelModel(m)
	}
}

func TestNarrowFullDiffUsesTheWholeBody(t *testing.T) {
	m := press(narrowModel(), 'f')
	p := m.geometry()
	_, height := m.paneHeights()
	if !m.full || p[0].w != 0 || p[1].w != 0 || p[2].h != m.bodyHeight() || height != p[2].h {
		t.Fatalf("panes %+v and height %d in a body of %d", p, height, m.bodyHeight())
	}
}

func TestNarrowHelpScrollsToItsLastLine(t *testing.T) {
	m := press(narrowModel(), '?')
	if end := press(m, 'G'); end.infoScroll != len(m.infoLines())-1 {
		t.Errorf("G stops at line %d of %d", end.infoScroll, len(m.infoLines()))
	}
	for range len(m.infoLines()) {
		next, _ := m.Update(tea.MouseWheelMsg{X: 5, Y: 10, Button: tea.MouseWheelDown})
		m = next.(model)
	}
	if m.infoScroll != len(m.infoLines())-1 {
		t.Errorf("the wheel stops at line %d of %d", m.infoScroll, len(m.infoLines()))
	}
}

func TestNarrowHelpLeavesOutKeysThatDoNothing(t *testing.T) {
	m := narrowModel()
	m.help = true
	dead := []string{"Ctrl+Left/Right", "Ctrl+Up/Down", "Reset pane proportions", "Drag dividers", "L (Shift+l)", "beside the list"}
	narrow := strings.Join(m.infoContent(), "\n")
	m.width = 60
	wide := strings.Join(m.infoContent(), "\n")
	for _, text := range dead {
		if strings.Contains(narrow, text) || !strings.Contains(wide, text) {
			t.Errorf("%q: in narrow help %t, in wide help %t", text, strings.Contains(narrow, text), strings.Contains(wide, text))
		}
	}
	if !strings.Contains(narrow, "Panes stack below 60 columns") || strings.Contains(wide, "Panes stack") {
		t.Error("only narrow help should explain the stacked panes")
	}
}

// Clicks count one screen row per branch line, so long subjects must not wrap.
func TestNarrowBranchListOpensTheClickedBranch(t *testing.T) {
	m := narrowModel()
	m.snapshot.Repositories[0].Branches = []monitor.Branch{{Name: "trunk", Subject: strings.Repeat("a long subject ", 9)}, {Name: "topic", Subject: "short"}}
	m.branches = true
	for y, line := range screen(m) {
		if y > 5 && strings.Contains(line, "topic") {
			if m = clickAt(m, 5, y); m.branches || m.current().Branch != "topic" {
				t.Fatalf("clicking topic opened %q", m.current().Branch)
			}
			return
		}
	}
	t.Fatal("topic is not on screen")
}

// A collapsed group stands for its selected worktree, which may be a linked one.
func TestNarrowCollapsedGroupShowsItsWorktreesKind(t *testing.T) {
	m := narrowModel()
	if row := ansi.Strip(m.navigationLines()[0].text); !strings.Contains(row, branchIcon+" trunk") || strings.Contains(row, worktreeIcon) {
		t.Errorf("main checkout: %q", row)
	}
	m.worktree = 1
	m = press(m, 'z')
	if row := ansi.Strip(m.navigationLines()[0].text); len(m.navigationLines()) != 1 || !strings.Contains(row, worktreeIcon+" topic") {
		t.Errorf("linked worktree: %q", row)
	}
	cancelModel(m)
}

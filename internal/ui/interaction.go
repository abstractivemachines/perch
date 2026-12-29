package ui

import (
	"context"
	"fmt"

	tea "charm.land/bubbletea/v2"
	"github.com/abstractivemachines/perch/internal/monitor"
)

type statsMsg struct {
	generation int
	stats      map[string]monitor.FileStat
	err        error
}

// statsSide holds line counts for one comparison side of a worktree.
type statsSide struct {
	path   string
	staged bool
	stats  map[string]monitor.FileStat
}

// loadStats reads the current side's line counts; the worktree's data changed
// or the reader asked for it.
func (m *model) loadStats() tea.Cmd { return m.requestStats(false) }

// selectStats follows a selection that may cross between staged and working
// files. The side last shown stays available, so moving back and forth reuses
// both sides' counts instead of clearing them and starting a subprocess at
// every crossing.
func (m *model) selectStats() tea.Cmd { return m.requestStats(true) }

func (m *model) requestStats(reuse bool) tea.Cmd {
	if m.cancelStats != nil {
		m.cancelStats()
		m.cancelStats = nil
	}
	m.statsGeneration++
	w := m.current()
	if w == nil || m.inventoryOnly() || w.Bare || w.Missing || w.Status == nil || m.snapshot.Cached {
		m.stats, m.statsPath, m.statsError, m.statsOther = nil, "", "", statsSide{}
		return nil
	}
	path, staged, generation := w.Path, m.staged, m.statsGeneration
	reused := false
	switch {
	case m.statsPath == path && m.statsStaged != staged:
		left := statsSide{m.statsPath, m.statsStaged, m.stats}
		m.stats = nil
		if m.statsOther.path == path && m.statsOther.staged == staged && m.statsOther.stats != nil {
			m.stats, reused = m.statsOther.stats, true
		}
		m.statsOther = left
	case m.statsPath != path:
		m.stats, m.statsOther = nil, statsSide{}
	}
	m.statsPath, m.statsStaged, m.statsError = path, staged, ""
	if reuse && reused {
		return nil
	}
	ctx, cancel := context.WithCancel(m.ctx)
	m.cancelStats = cancel
	return func() tea.Msg {
		stats, err := monitor.FileStats(ctx, path, staged)
		return statsMsg{generation, stats, err}
	}
}
func (m model) matchesChange(c monitor.Change) bool {
	switch m.filter {
	case "conflicts":
		return c.Kind == "conflict"
	case "staged":
		return c.Index != "." && c.Index != "?" && c.Kind != "conflict"
	case "untracked":
		return c.Kind == "untracked"
	}
	return true
}
func (m model) matchesWorktree(w monitor.Worktree) bool {
	if m.filter == "" {
		return true
	}
	if w.Status == nil {
		return false
	}
	switch m.filter {
	case "dirty":
		return w.Status.Dirty()
	case "conflicts":
		return w.Status.Conflicts > 0
	case "staged":
		return w.Status.Staged > 0
	case "untracked":
		return w.Status.Untracked > 0
	}
	return true
}
func (m model) filterControls() []uiControl {
	state := "all changes"
	if m.filter != "" {
		state = m.filter
	}
	kind := "main + linked"
	if m.linkedOnly {
		kind = "linked worktrees only"
	}
	v, t := m.linkedCounts()
	order := m.sortMode()
	if order == "updated" {
		order += " ↓"
	} else {
		order += " A–Z"
	}
	return []uiControl{
		{cyan + "Sort: " + order + reset, "dashboard:S"},
		{state, "dashboard:t"}, {kind, "dashboard:w"}, {fmt.Sprintf("linked %d/%d shown", v, t), ""},
		{muted + "t filter" + reset, "dashboard:t"}, {muted + m.worktreeToggleHint() + reset, "dashboard:w"}, {muted + "a reset" + reset, "dashboard:a"},
	}
}

func (m model) filterLine() string { return " " + controlText(m.filterControls(), " · ") }

func (m model) worktreeToggleHint() string {
	if m.linkedOnly {
		return "w main+linked"
	}
	return "w linked only"
}
func (m *model) refilter() tea.Cmd {
	path, file := "", ""
	if w := m.current(); w != nil {
		path = w.Path
	}
	if cs := m.changes(); m.file >= 0 && m.file < len(cs) {
		file = cs[m.file].Path
	}
	m.rebuildRows()
	m.worktree = 0
	for i, r := range m.rows {
		if m.snapshot.Repositories[r.repo].Worktrees[r.tree].Path == path {
			m.worktree = i
			break
		}
	}
	m.file = 0
	for i, c := range m.changes() {
		if c.Path == file {
			m.file = i
			break
		}
	}
	m.navManual, m.fileManual = false, false
	return m.pickFile()
}
func (m *model) polishKey(key string) (bool, tea.Cmd) {
	switch key {
	case "S", "x", "y":
		if m.help || m.config || m.branches || m.ownership {
			return true, nil
		}
		switch key {
		case "S":
			m.cycleSort()
		case "x":
			return true, m.toggleExcluded()
		case "y":
			return true, m.toggleOwned()
		}
	case "/":
		m.revealPane()
		m.search = true
		m.query = ""
		m.searchIndex = 0
		m.findResults()
	case "t":
		switch m.filter {
		case "":
			m.filter = "dirty"
		case "dirty":
			m.filter = "conflicts"
		case "conflicts":
			m.filter = "staged"
		case "staged":
			m.filter = "untracked"
		default:
			m.filter = ""
		}
		return true, m.refilter()
	case "w":
		m.linkedOnly = !m.linkedOnly
		m.revealPane()
		m.focus = 0
		return true, m.refilter()
	case "z":
		if m.current() == nil || m.focus != 0 {
			return true, nil
		}
		key := repoKey(m.snapshot.Repositories[m.rows[m.worktree].repo])
		if m.collapsed == nil {
			m.collapsed = map[string]bool{}
		}
		m.collapsed[key] = !m.collapsed[key]
		if m.collapsed[key] {
			if m.collapsedSelection == nil {
				m.collapsedSelection = map[string]string{}
			}
			m.collapsedSelection[key] = m.current().Path
		}
		return true, m.refilter()
	case "e":
		anchor := m.diffAnchor()
		m.unfold = !m.unfold
		m.restoreDiffAnchor(anchor)
		m.clampDiffScroll()
	case "ctrl+left", "ctrl+right", "ctrl+up", "ctrl+down":
		if m.narrow() {
			return true, nil // The focus sizes the panes; these would change the wide layout unseen.
		}
		delta := -3
		if key == "ctrl+right" || key == "ctrl+down" {
			delta = 3
		}
		if key == "ctrl+up" || key == "ctrl+down" {
			m.navigationPercent = max(15, min(75, percent(m.navigationPercent, 34)+delta))
		} else if m.focus == 1 && !m.stacked && m.width >= 110 {
			m.filePercent = max(15, min(45, percent(m.filePercent, 24)+delta))
		} else {
			fallback := 24
			if m.stacked {
				fallback = 50
			}
			if !m.stacked && m.width < 110 {
				fallback = 34
			}
			m.worktreePercent = max(15, min(70, percent(m.worktreePercent, fallback)+delta))
		}
		m.clampDiffScroll()
	case "0":
		if m.narrow() {
			return true, nil
		}
		m.worktreePercent, m.filePercent, m.navigationPercent = 0, 0, 0
		m.clampDiffScroll()
	default:
		return false, nil
	}
	return true, nil
}

func (m *model) handleMouse(msg tea.MouseMsg) tea.Cmd {
	e := msg.Mouse()
	if _, ok := msg.(tea.MouseReleaseMsg); ok {
		m.drag = 0
		return nil
	}
	if _, ok := msg.(tea.MouseMotionMsg); ok {
		if m.drag == 1 {
			available := max(1, m.bodyHeight()-2)
			height := e.Y - 5 - m.navigationDragOffset
			// Round up so converting back to a row keeps the divider at the pointer.
			m.navigationPercent = max(15, min(75, (height*100+available-1)/available))
		}
		if m.drag == 2 {
			denominator := m.width
			if m.stacked {
				denominator = m.width - 3
			}
			m.worktreePercent = max(15, min(70, (e.X-1)*100/max(1, denominator)))
		}
		if m.drag == 3 {
			m.filePercent = max(15, min(45, (e.X-m.geometry()[1].x)*100/max(1, m.width)))
		}
		m.clampDiffScroll()
		return nil
	}
	if m.tooSmall() || e.X < 0 || e.X >= m.width || e.Y < 0 || e.Y >= m.height {
		return nil
	}
	if _, ok := msg.(tea.MouseClickMsg); ok && e.Button == tea.MouseRight {
		return m.activateAction("menu")
	}
	wheel, click := false, false
	if _, ok := msg.(tea.MouseWheelMsg); ok {
		wheel = true
	}
	if _, ok := msg.(tea.MouseClickMsg); ok && e.Button == tea.MouseLeft {
		click = true
	}
	if !wheel && !click {
		return nil
	}
	step := 3
	if e.Button == tea.MouseWheelUp {
		step = -3
	}
	vertical := e.Button == tea.MouseWheelUp || e.Button == tea.MouseWheelDown
	if click {
		if action := m.chromeAction(e.X, e.Y); action != "" {
			return m.activateAction(action)
		}
	}
	if m.menu {
		if e.Y >= 5 && e.Y < 5+m.bodyHeight() {
			if wheel && vertical {
				m.menuIndex = max(0, min(m.menuIndex+step, len(m.menuItems())-1))
			}
			if click {
				if item, ok := m.menuItemAt(e.Y - 5); ok {
					return m.activateAction(item.action)
				}
			}
		}
		return nil
	}
	if m.search {
		if wheel && vertical && e.Y >= 5 && e.Y < 5+m.bodyHeight() {
			m.searchIndex = max(0, min(m.searchIndex+step, len(m.searchResults)-1))
		}
		if click && e.Y >= 5 && e.Y < 5+m.bodyHeight() {
			index := max(0, m.searchIndex-(m.bodyHeight()-1)) + e.Y - 5
			if index < len(m.searchResults) {
				m.searchIndex = index
				return m.jumpResult()
			}
		}
		return nil
	}
	if m.history {
		return m.historyMouse(e, wheel, click, vertical, step)
	}
	if m.help || m.config || m.branches || m.ownership {
		if wheel && vertical && e.Y >= 6 && e.Y < m.height-2 {
			m.infoScroll = max(0, min(m.infoScroll+step, len(m.infoLines())-1))
		}
		if click && m.branches && e.Y >= 6 && e.Y < m.height-2 {
			start := min(m.infoScroll, max(0, len(m.infoLines())-1))
			if result, ok := m.branchResultAt(start + e.Y - 6); ok {
				return m.openResult(result)
			}
		}
		return nil
	}
	p := m.geometry()
	if click && m.repeatsResizeClick(e) {
		return nil
	}
	if click && !m.full {
		if m.stacked && !m.narrow() && (e.Y == p[0].y+p[0].h || e.Y == p[2].y-1) {
			m.drag = 1
			m.navigationDragOffset = e.Y - (p[0].y + p[0].h)
			return nil
		}
		for i := 1; i < 3; i++ {
			// A pane at the left edge (the file pane in the narrow layout) has no
			// divider; its column 0 belongs to the pane, not a resize handle.
			if p[i].w > 0 && p[i].x > 1 && e.X >= p[i].x-2 && e.X <= p[i].x-1 && e.Y >= 4 && e.Y <= p[i].y+p[i].h {
				if m.stacked && i == 2 {
					continue
				}
				m.drag = 2
				if i == 2 && m.width >= 110 && !m.stacked {
					m.drag = 3
				}
				return nil
			}
		}
	}
	for i, r := range p {
		if r.w == 0 || e.X < r.x-1 || e.X >= r.x+r.w || e.Y < r.y-1 || e.Y >= r.y+r.h {
			continue
		}
		if wheel {
			if e.Button == tea.MouseWheelLeft || e.Button == tea.MouseWheelRight || e.Mod&tea.ModShift != 0 {
				if i == 2 {
					direction := 8
					if e.Button == tea.MouseWheelLeft || e.Button == tea.MouseWheelUp {
						direction = -8
					}
					m.horizontal = max(0, m.horizontal+direction)
				}
				return nil
			}
			switch i {
			case 0:
				entries := m.navigationLines()
				start := listStart(entries, m.worktree, r.h, m.navTop, m.navManual)
				m.navTop = max(0, min(start+step, max(0, len(entries)-r.h)))
				m.navManual = true
			case 1:
				entries := m.fileEntryLayout()
				start := listStart(entries, m.file, r.h, m.fileTop, m.fileManual)
				m.fileTop = max(0, min(start+step, max(0, len(entries)-r.h)))
				m.fileManual = true
			case 2:
				m.scrollDiff(step)
			}
			return nil
		}
		if m.narrow() && m.focus != i {
			m.resizeClick = clickPoint{e.X, e.Y, wallNow()}
		}
		m.focus = i
		if e.Y < r.y {
			return nil
		}
		if i < 2 {
			entries := m.navigationLines()
			index, top, manual := m.worktree, m.navTop, m.navManual
			if i == 1 {
				entries = m.fileEntryLayout()
				index, top, manual = m.file, m.fileTop, m.fileManual
			}
			n := listStart(entries, index, r.h, top, manual) + e.Y - r.y
			if n >= len(entries) {
				return nil
			}
			entry := entries[n]
			if i == 0 {
				if entry.group && (entry.contextOnly || e.X-r.x == listGutterWidth) {
					if m.current() == nil || m.rows[m.worktree].repo != m.rows[entry.index].repo {
						m.worktree, m.file = entry.index, 0
					}
					_, cmd := m.polishKey("z")
					return cmd
				}
				if m.worktree == entry.index {
					// Clicking the selected worktree only focuses its pane; picking it
					// again jumped the diff back to the top of the current file.
					return nil
				}
				m.worktree = entry.index
				m.file, m.fileTop, m.fileManual = 0, 0, false
			} else {
				m.file = entry.index
			}
			return m.pickFile()
		}
		if !m.snapshot.Cached && !m.inventoryOnly() && (len(m.stream) > 0 || (m.diffError == "" && m.diff.Text != "")) {
			rows, scroll := m.diffViewportRows(r.h)
			start, pinned := diffViewport(rows, scroll, r.h)
			if e.Y-r.y < len(pinned) {
				return nil
			}
			at := start + e.Y - r.y - len(pinned)
			if at >= 0 && at < len(rows) && rows[at].fold {
				// Expand the clicked fold in place: keep its first hidden line at
				// the clicked screen row rather than anchoring the viewport's top.
				var anchor streamAnchor
				clicked := 0
				if len(m.stream) > 0 {
					clicked = m.sectionStart(rows[at].fileIndex) + rows[at].sourceRow
					anchor = m.anchorAt(clicked)
				}
				m.unfold = true
				if row, ok := m.anchorRow(anchor); ok {
					m.scroll = max(0, row-(clicked-m.scroll))
					m.anchorPlaced = true // Not the viewport-top anchor Update would restore.
				}
				m.clampDiffScroll()
			}
		}
	}
	return nil
}

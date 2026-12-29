package ui

import (
	"context"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

type historyDiffMsg diffMsg

// History previews are independent of the live dashboard's selection and stream.
type historyDiffPreview struct {
	record             activityRecord
	section            diffSection
	message            string
	scroll, horizontal int
	focused            bool
}

func (m model) visibleDiffTruncated() bool {
	if m.history {
		return m.historyPreview.section.diff.Truncated
	}
	return m.diff.Truncated
}

func (m *model) cancelHistoryPreviewLoad() {
	if m.cancelHistoryDiff != nil {
		m.cancelHistoryDiff()
		m.cancelHistoryDiff = nil
	}
	m.historyDiffGeneration++
}
func (m *model) closeHistoryPreview() {
	m.cancelHistoryPreviewLoad()
	m.historyPreview = historyDiffPreview{}
}

func (m *model) loadHistoryDiff() tea.Cmd {
	m.cancelHistoryPreviewLoad()
	p := &m.historyPreview
	r := p.record
	p.message = ""
	unavailable := func(message string) tea.Cmd {
		p.section, p.message, p.scroll = diffSection{}, message, 0
		return nil
	}
	if m.snapshot.Cached {
		return unavailable("Live Git state is still loading.")
	}
	for _, repo := range m.snapshot.Repositories {
		if repoKey(repo) != r.RepoKey {
			continue
		}
		if repo.InventoryOnly {
			return unavailable("This repository is not monitored for file changes.")
		}
		for _, w := range repo.Worktrees {
			if w.Path != r.Worktree {
				continue
			}
			if w.Missing || w.Error != "" || w.Status == nil {
				return unavailable("Current worktree state is unavailable.")
			}
			for _, change := range changesOf(w) {
				if change.Path != r.File {
					continue
				}
				staged := defaultStaged(change, "")
				if p.section.manual {
					staged = p.section.key.staged
				}
				key := diffKey{worktree: w.Path, path: change.Path, original: change.Original, kind: change.Kind, staged: staged}
				if p.section.key != key {
					p.section = diffSection{manual: p.section.manual}
				}
				p.section.key, p.section.change, p.section.dirty = key, change, true
				ctx, cancel := context.WithCancel(m.ctx)
				m.cancelHistoryDiff = cancel
				generation := m.historyDiffGeneration
				return func() tea.Msg { return historyDiffMsg(readDiffPreview(ctx, generation, key, change)) }
			}
			return unavailable("No current diff for this file. History records activity, not past patches.")
		}
		if !m.snapshot.Complete || len(repo.Errors) > 0 {
			return unavailable("Current worktree state is unavailable.")
		}
		return unavailable("This worktree is no longer available. Its observed activity is retained.")
	}
	if !m.snapshot.Complete {
		return unavailable("Current repository state is unavailable.")
	}
	return unavailable("This repository is no longer available. Its observed activity is retained.")
}

func (m *model) acceptHistoryDiff(msg diffMsg) {
	if !m.history || m.historyPreview.record.File == "" || msg.generation != m.historyDiffGeneration || msg.key != m.historyPreview.section.key {
		return
	}
	m.cancelHistoryPreviewLoad()
	section := &m.historyPreview.section
	section.diff, section.prepared, section.heights, section.memory = msg.diff, msg.prepared, msg.heights, msg.memory
	section.ready, section.dirty, section.err = true, false, ""
	if msg.err != nil {
		section.err = msg.err.Error()
	} else if !msg.diff.Truncated && !msg.diff.Binary && msg.prepared != nil {
		m.observeHunks(msg.key, msg.prepared)
	}
	m.clampHistoryDiffScroll()
}

func (m *model) reconcileHistoryPreview(message tea.Msg) tea.Cmd {
	p := &m.historyPreview
	if p.record.File == "" {
		return nil
	}
	if r, ok := m.historyRecords[p.record.key()]; ok {
		p.record = r
	}
	if !m.history || !m.historyAllowed(p.record) || elapsedAge(m.activityNow(), p.record.At, m.historyDuration()) == "" {
		m.closeHistoryPreview()
		return nil
	}
	// r refreshes while paused, and what it found must show here too.
	requested, _ := message.(refreshMsg)
	if !m.paused || requested.manual {
		refresh := false
		switch msg := message.(type) {
		case snapshotMsg:
			refresh = true
		case refreshMsg:
			refresh = msg.result.AffectsDiff(p.record.Worktree, p.record.File)
		}
		if refresh {
			return m.loadHistoryDiff()
		}
	}
	m.clampHistoryDiffScroll()
	return nil
}

func (m model) historyGeometry() [2]pane {
	if m.historyPreview.record.File == "" {
		return [2]pane{{0, 5, m.width, m.bodyHeight()}, {}}
	}
	height := max(1, m.bodyHeight()-1)
	if m.narrow() {
		// Show the focused side alone, at full width.
		var panes [2]pane
		side := 0
		if m.historyPreview.focused {
			side = 1
		}
		panes[side] = pane{1, 6, max(1, m.width-2), height}
		return panes
	}
	width := max(24, min(m.width-28, m.width*38/100))
	return [2]pane{{1, 6, width, height}, {width + 3, 6, max(1, m.width-width-4), height}}
}

// historyDiffPane is the diff's pane, including while a narrow window shows the
// list in its place: the diff keeps its layout and scroll position.
func (m model) historyDiffPane() pane {
	if m.narrow() {
		m.historyPreview.focused = true
	}
	return m.historyGeometry()[1]
}

// Project one file through the same viewport renderer as the dashboard, keeping
// its optimized row plans, hunk gutters, syntax colors and activity markers.
func (m model) historyDiffModel() model {
	p := m.historyDiffPane()
	local := m
	local.history, local.full, local.focus = false, true, 2
	local.width, local.height = p.w+2, p.h+8
	local.scroll, local.horizontal = m.historyPreview.scroll, m.historyPreview.horizontal
	local.stream = []diffSection{m.historyPreview.section}
	return local
}
func (m *model) clampHistoryDiffScroll() {
	if m.historyPreview.record.File != "" {
		local := m.historyDiffModel()
		m.historyPreview.scroll = max(0, min(m.historyPreview.scroll, local.diffRowCount()-1))
	}
}

func (m model) historyDiffLines(height int) []string {
	p := m.historyPreview
	if p.message != "" {
		lines := []string{muted + safe(p.record.File) + reset, ""}
		for _, line := range strings.Split(ansi.Wrap(p.message, m.historyDiffPane().w, ""), "\n") {
			lines = append(lines, muted+line+reset)
		}
		return lines
	}
	local := m.historyDiffModel()
	rows, scroll := local.diffViewportRows(height)
	start, pinned := diffViewport(rows, scroll, height)
	var lines []string
	for _, row := range pinned {
		lines = append(lines, renderDiffRow(row, local.diffWidth()))
	}
	for i := start; i < len(rows) && len(lines) < height; i++ {
		lines = append(lines, renderDiffRow(rows[i], local.diffWidth()))
	}
	return lines
}
func (m model) historyDiffControls() []uiControl {
	p := m.historyPreview
	mode := "unstaged"
	if p.section.key.staged {
		mode = "staged"
	}
	if p.section.key.kind == "untracked" {
		mode = "untracked"
	}
	layout := "unified"
	if m.split && m.historyDiffPane().w >= 78 {
		layout = "split"
	}
	parts := []uiControl{{"DIFF", "history-focus:diff"}, {safe(p.record.RepoName) + " · " + historyWorktreeContext(p.record), ""}}
	if p.message == "" {
		parts = append(parts, uiControl{mode, "key:s"}, uiControl{layout, "key:v"})
	}
	return parts
}
func (m model) historyPreviewLines() []string {
	panes := m.historyGeometry()
	content := [2][]string{m.historyListLines(panes[0].w, panes[0].h), m.historyDiffLines(panes[1].h)}
	titles := [2]string{"HISTORY", controlText(m.historyDiffControls(), " · ")}
	var lines []string
	shown := panes[0]
	if shown.w == 0 {
		shown = panes[1]
	}
	for y := shown.y - 1; y <= shown.y+shown.h; y++ {
		line, x := "", 0
		for i, p := range panes {
			if p.w == 0 {
				continue
			}
			border := muted
			if (i == 1) == m.historyPreview.focused {
				border = cyan
			}
			line += strings.Repeat(" ", max(0, p.x-1-x))
			if y == p.y-1 {
				line += border + "╭" + fit(titles[i], p.w) + reset
			} else if y == p.y+p.h {
				line += border + "╰" + strings.Repeat("─", p.w) + reset
			} else {
				line += border + "│" + reset + fit(lineAt(content[i], y-p.y), p.w)
			}
			x = p.x + p.w
		}
		lines = append(lines, fit(line, m.width))
	}
	return lines
}

func (m *model) historyPreviewKey(key string) (bool, tea.Cmd) {
	if m.historyPreview.record.File == "" {
		return false, nil
	}
	switch key {
	case "esc":
		m.closeHistoryPreview()
		return true, nil
	case "tab", "shift+tab":
		m.historyPreview.focused = !m.historyPreview.focused
		return true, nil
	case "left", "h", "right", "l":
		m.historyPreview.focused = key == "right" || key == "l"
		return true, nil
	case "[", "]":
		hours := []int{12, 24, 48}
		index := 0
		for i, h := range hours {
			if h == m.historyWindow() {
				index = i
			}
		}
		delta := 1
		if key == "[" {
			delta = 2
		}
		m.setHistoryWindow(hours[(index+delta)%3])
		return true, nil
	case "1", "2":
		m.historyPreview.focused = key == "2"
		return true, nil
	case "s":
		if m.historyPreview.message == "" && m.historyPreview.section.key.kind != "untracked" {
			key := m.historyPreview.section.key
			key.staged = !key.staged
			m.historyPreview.section = diffSection{key: key, manual: true}
			m.historyPreview.scroll = 0
			return true, m.loadHistoryDiff()
		}
		return true, nil
	case "v", "e":
		local := m.historyDiffModel()
		anchor := local.diffAnchor()
		if key == "v" {
			m.split = !m.split
		} else {
			m.unfold = !m.unfold
		}
		local = m.historyDiffModel()
		local.restoreDiffAnchor(anchor)
		m.historyPreview.scroll = local.scroll
		return true, nil
	}
	if !m.historyPreview.focused {
		return false, nil
	}
	local := m.historyDiffModel()
	switch key {
	case "enter", "z":
		return true, nil
	case "up", "k":
		local.scrollDiff(-1)
	case "down", "j":
		local.scrollDiff(1)
	case "pgup":
		local.scrollDiff(-local.pageSize())
	case "pgdown":
		local.scrollDiff(local.pageSize())
	case "g", "home":
		local.scroll = 0
	case "G", "end":
		local.scroll = max(0, local.diffRowCount()-1)
	case "n":
		local.jumpDiffHunk(1)
	case "p":
		local.jumpDiffHunk(-1)
	case "shift+left":
		local.horizontal = max(0, local.horizontal-16)
	case "shift+right":
		local.horizontal += 16
	default:
		return false, nil
	}
	m.historyPreview.scroll, m.historyPreview.horizontal = local.scroll, local.horizontal
	return true, nil
}

func (m *model) historyMouse(e tea.Mouse, wheel, click, vertical bool, step int) tea.Cmd {
	panes := m.historyGeometry()
	for i, p := range panes {
		if p.w == 0 || e.X < p.x || e.X >= p.x+p.w || e.Y < p.y || e.Y >= p.y+p.h {
			continue
		}
		m.historyPreview.focused = i == 1
		if i == 0 {
			if wheel && vertical {
				m.historyIndex = max(0, min(m.historyIndex+step, len(m.historyRows())-1))
				m.historyMessage = ""
			}
			if click {
				index := m.historyStart() + e.Y - p.y
				if index < len(m.historyRows()) {
					m.historyIndex, m.historyMessage = index, ""
					return m.openHistoryRow()
				}
			}
			return nil
		}
		local := m.historyDiffModel()
		if wheel {
			if !vertical || e.Mod&tea.ModShift != 0 {
				direction := 8
				if e.Button == tea.MouseWheelLeft || e.Button == tea.MouseWheelUp {
					direction = -8
				}
				local.horizontal = max(0, local.horizontal+direction)
			} else {
				local.scrollDiff(step)
			}
			m.historyPreview.scroll, m.historyPreview.horizontal = local.scroll, local.horizontal
		} else if click && m.historyPreview.message == "" {
			rows := local.displayedDiffRows(local.scroll, p.h)
			if at := e.Y - p.y; at < len(rows) && rows[at].fold {
				m.historyPreviewKey("e")
			}
		}
		return nil
	}
	return nil
}

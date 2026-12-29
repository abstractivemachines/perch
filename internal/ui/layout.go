package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/abstractivemachines/perch/internal/monitor"
	"github.com/charmbracelet/x/ansi"
)

type pane struct{ x, y, w, h int }

func percent(n, fallback int) int {
	if n == 0 {
		return fallback
	}
	return n
}
func (m model) geometry() [3]pane {
	nav, diff := m.paneHeights()
	var p [3]pane
	if m.full {
		p[2] = pane{1, 5, max(1, m.width-2), diff}
		return p
	}
	if m.narrow() {
		return m.narrowGeometry()
	}
	if m.stacked {
		w := max(18, min(m.width-21, (m.width-3)*percent(m.worktreePercent, 50)/100))
		p[0], p[1], p[2] = pane{1, 5, w, nav}, pane{w + 3, 5, m.width - w - 4, nav}, pane{1, nav + 7, m.width - 2, diff}
	} else if m.width < 110 {
		w := max(18, min(m.width-26, m.width*percent(m.worktreePercent, 34)/100))
		side := 1
		if m.focus == 0 {
			side = 0
		}
		p[side], p[2] = pane{1, 5, w, nav}, pane{w + 3, 5, m.width - w - 4, diff}
	} else {
		w := max(20, min(m.width-48, m.width*percent(m.worktreePercent, 24)/100))
		f := max(20, min(m.width-w-28, m.width*percent(m.filePercent, 24)/100))
		p = [3]pane{{1, 5, w, nav}, {w + 3, 5, f, nav}, {w + f + 5, 5, m.width - w - f - 6, diff}}
	}
	return p
}

func (m model) dashboardLines() []string {
	p := m.geometry()
	titles := [3]string{fmt.Sprintf("1 WORKTREES %d/%d ↑↓", min(m.worktree+1, len(m.rows)), len(m.rows)), fmt.Sprintf("2 FILES %d · index/worktree", len(m.changes())), m.diffTitle()}
	content := [3][]string{m.worktreeLines(p[0].h), m.fileLines(p[1].h, p[1].w), m.diffLines(p[2].h)}
	// In a narrow window a pane's title row is the bottom border of the one above.
	joined := func(i int) bool {
		return i > 0 && i < len(p) && p[i].w > 0 && p[i-1].w > 0 && p[i].x == p[i-1].x && p[i].y-1 == p[i-1].y+p[i-1].h
	}
	var result []string
	for y := 4; y <= m.height-3; y++ {
		line, x := "", 0
		for i, r := range p {
			if r.w == 0 || y < r.y-1 || y > r.y+r.h || y == r.y+r.h && joined(i+1) {
				continue
			}
			if r.x-1 > x {
				line += strings.Repeat(" ", r.x-1-x)
			}
			border := muted
			if m.focus == i {
				border = cyan
			}
			if y == r.y-1 {
				corner := "╭"
				if joined(i) {
					corner = "├"
				}
				line += border + corner + reset + m.title(fit(titles[i], r.w), i)
			} else if y == r.y+r.h {
				line += border + "╰" + strings.Repeat("─", r.w) + reset
			} else {
				line += border + "│" + reset + fit(lineAt(content[i], y-r.y), r.w)
			}
			x = r.x + r.w
		}
		result = append(result, fit(line, m.width))
	}
	return result
}

func (m model) diffTitle() string { return controlText(m.diffTitleControls(), " · ") }

func (m model) diffTitleControls() []uiControl {
	mode := "unstaged"
	if m.staged {
		mode = "staged"
	}
	name := ""
	if cs := m.changes(); m.file >= 0 && m.file < len(cs) {
		name = fileTypeIcon(cs[m.file].Path).glyph + " " + safe(cs[m.file].Path)
		if cs[m.file].Kind == "untracked" {
			mode = "untracked"
		}
	}
	layout := "unified"
	if m.split && m.diffWidth() >= 78 {
		layout = "split"
	}
	return []uiControl{{"3 DIFF", "key:3"}, {name, ""}, {mode, "key:s"}, {layout, "key:v"}}
}

func shortPath(path string) string {
	if home, err := os.UserHomeDir(); err == nil {
		if rel, e := filepath.Rel(home, path); e == nil && filepath.IsLocal(rel) {
			path = filepath.Join("~", rel)
		}
	}
	return safe(path)
}
func repoKey(repo monitor.Repository) string {
	if repo.CommonDir != "" {
		return repo.CommonDir
	}
	return repo.Path
}
func worktreeKind(repo monitor.Repository, index int) string {
	w := repo.Worktrees[index]
	if w.Bare {
		return "bare"
	}
	if w.Kind != "" {
		return w.Kind
	}
	if index == 0 {
		return "main"
	}
	return "linked"
}
func (m model) linkedCounts() (visible, total int) {
	for _, r := range m.snapshot.Repositories {
		for i := range r.Worktrees {
			if worktreeKind(r, i) == "linked" {
				total++
			}
		}
	}
	for _, r := range m.rows {
		if worktreeKind(m.snapshot.Repositories[r.repo], r.tree) == "linked" {
			visible++
		}
	}
	return
}

type listLine struct {
	text        string
	index       int
	group       bool
	contextOnly bool
}

const listGutterWidth = 4
const listChildIndent = 4

// childIndent sets linked worktrees in from their repository.
func (m model) childIndent() int {
	if m.narrow() {
		return 2
	}
	return listChildIndent
}

// Keep selection and activity in shared columns, independent of nesting. Only
// the row's content is highlighted, so its grey background cannot obscure activity.
func (m model) listRow(text string, at time.Time, active bool, indent, width int) string {
	selection := " "
	if active {
		selection = cyan + selectionMark + reset
	}
	prefix := selection + " " + m.activityMarker(at, false, reset) + " " + strings.Repeat(" ", indent)
	text = ansi.Truncate(text, max(0, width-listGutterWidth-indent), "…")
	if active && text != "" {
		text = listSelected + text + reset
	}
	return ansi.Truncate(prefix+text, max(0, width), "")
}

func (m model) visiblePageEntries(paneIndex, height int) int {
	entries, index, top, manual := m.navigationLines(), m.worktree, m.navTop, m.navManual
	if paneIndex == 1 {
		entries, index, top, manual = m.fileEntryLayout(), m.file, m.fileTop, m.fileManual
	}
	start := listStart(entries, index, height, top, manual)
	seen := map[int]bool{}
	for i := start; i < min(len(entries), start+height); i++ {
		seen[entries[i].index] = true
	}
	return max(1, len(seen))
}

func (m model) navigationLines() []listLine {
	var lines []listLine
	width := m.geometry()[0].w
	previous := -1
	for i, r := range m.rows {
		repo := m.snapshot.Repositories[r.repo]
		collapsed := m.collapsed[repoKey(repo)]
		primary := worktreeKind(repo, r.tree) != "linked"
		if previous != r.repo {
			linked := 0
			for j := range repo.Worktrees {
				if worktreeKind(repo, j) == "linked" {
					linked++
				}
			}
			// A filtered-out main checkout leaves a contextual heading, never a
			// selectable hidden worktree. Collapsed headers describe the retained
			// representative, which may itself be a linked worktree.
			index := -1
			if primary || collapsed {
				index = r.tree
			}
			text := m.repositoryHeading(repo, index, linked, width, collapsed, index >= 0 && i == m.worktree)
			lines = append(lines, listLine{text: text, index: i, group: true, contextOnly: index < 0})
			previous = r.repo
		}
		if collapsed || primary {
			continue
		}
		at := time.Time{}
		if !repo.InventoryOnly {
			at = m.activity[repo.Worktrees[r.tree].Path]
		}
		icon := worktreeIcon + " "
		if m.narrow() {
			icon = "" // The description already starts with it.
		}
		text := icon + m.worktreeDescription(repo, r.tree, max(0, width-listGutterWidth-m.childIndent()-ansi.StringWidth(icon)), false)
		text = m.listRow(text, at, i == m.worktree, m.childIndent(), width)
		lines = append(lines, listLine{text: text, index: i})
	}
	return lines
}
func listStart(lines []listLine, index, height, top int, manual bool) int {
	if manual {
		return max(0, min(top, max(0, len(lines)-height)))
	}
	position := 0
	for i, line := range lines {
		if line.index == index {
			position = i
		}
	}
	return max(0, position-max(1, height)+1)
}
func (m model) worktreeLines(height int) []string {
	entries := m.navigationLines()
	if len(entries) == 0 {
		if m.filter == "" && !m.linkedOnly {
			return []string{muted + "No worktrees in this list" + reset}
		}
		return []string{muted + "No matches · a resets all filters" + reset}
	}
	start := listStart(entries, m.worktree, height, m.navTop, m.navManual)
	var lines []string
	for _, e := range entries[start:] {
		lines = append(lines, e.text)
	}
	return lines
}

func tail(s string, width int) string {
	if width < 1 {
		return ""
	}
	n := ansi.StringWidth(s)
	if n > width {
		return ansi.Truncate("…"+ansi.Cut(s, n-width+1, n), width, "")
	}
	return s
}

// fileEntryLayout lists the file pane's rows (directory headings and files)
// without formatting them. Scrolling, hit testing and paging need only the
// structure; formatting every row on each frame grew with the change count.
func (m model) fileEntryLayout() []listLine {
	changes := m.changes()
	lines := make([]listLine, 0, len(changes))
	dir := ""
	for i, c := range changes {
		next := filepath.Dir(c.Path)
		if next != dir && next != "." {
			lines = append(lines, listLine{index: i, group: true})
		}
		dir = next
		lines = append(lines, listLine{index: i})
	}
	return lines
}

// fileEntries returns every row formatted.
func (m model) fileEntries(width int) []listLine {
	lines := m.fileEntryLayout()
	m.formatFileEntries(lines, width)
	return lines
}

// formatFileEntries formats the given rows of the file pane in place.
func (m model) formatFileEntries(lines []listLine, width int) {
	changes := m.changes()
	w := m.current()
	live := w != nil && !m.inventoryOnly()
	var directories map[string]time.Time
	for _, line := range lines {
		if line.group && live && directories == nil {
			directories = map[string]time.Time{}
			for _, c := range changes {
				at := m.activity[filepath.Join(w.Path, c.Path)]
				if at.After(directories[filepath.Dir(c.Path)]) {
					directories[filepath.Dir(c.Path)] = at
				}
			}
		}
	}
	for k := range lines {
		i := lines[k].index
		c := changes[i]
		next := filepath.Dir(c.Path)
		if lines[k].group {
			at := directories[next]
			// Folder rows reserve the same index/worktree status columns as files.
			lead := "    " + folderIcon + " "
			text := muted + lead + tail(safe(next)+"/", max(0, width-listGutterWidth-ansi.StringWidth(lead))) + reset
			lines[k].text = m.listRow(text, at, false, 0, width)
			continue
		}
		nameIndent := ""
		if next != "." {
			nameIndent = "  "
		}
		name := safe(filepath.Base(c.Path))
		if c.Original != "" {
			name = safe(c.Original) + " → " + name
		}
		counts := ""
		staged := m.staged
		if i < len(m.stream) {
			staged = m.stream[i].key.staged
		}
		stats := m.stats
		if m.statsStaged != staged {
			stats = nil
			if m.statsOther.path == m.statsPath && m.statsOther.staged == staged {
				stats = m.statsOther.stats
			}
		}
		if st, ok := stats[c.Path]; ok && w != nil && m.statsPath == w.Path {
			if st.Binary {
				counts = " binary"
			} else {
				counts = fmt.Sprintf(" +%d −%d", st.Added, st.Deleted)
			}
		}
		if i < len(m.stream) {
			section := m.stream[i]
			if section.ready && !section.dirty && section.err == "" && !section.diff.Truncated {
				switch {
				case section.diff.Binary:
					counts = " binary"
				case section.change.Kind == "untracked":
					counts = fmt.Sprintf(" +%d", section.diff.AddedLines)
				case section.prepared != nil:
					added, deleted := 0, 0
					for _, h := range section.prepared.hunks {
						added += h.added
						deleted += h.deleted
					}
					counts = fmt.Sprintf(" +%d −%d", added, deleted)
				}
			}
		}
		if c.Kind == "untracked" && i == m.file && !m.diffBusy && !m.diff.Truncated && m.diffError == "" && m.diff.Text != "" {
			if m.diff.Binary {
				counts = " binary"
			} else {
				counts = fmt.Sprintf(" +%d", m.diff.AddedLines)
			}
		}
		at := time.Time{}
		age := ""
		if live {
			at = m.activity[filepath.Join(w.Path, c.Path)]
			age = m.activityLabel(filepath.Join(w.Path, c.Path))
		}
		icon := fileTypeIcon(c.Path)
		fileGlyph := icon.glyph
		if i != m.file {
			fileGlyph = icon.color + fileGlyph + reset
		}
		lead := fileStatusGlyphs(c) + " " + nameIndent + fileGlyph + " "
		// The name keeps at least 12 cells; activity is the dashboard's purpose,
		// so a tight row drops its counts before its age.
		remaining := max(0, width-listGutterWidth-ansi.StringWidth(lead))
		shortest := min(12, ansi.StringWidth(name))
		suffix, room := "", 0
		if age != "" && remaining-m.ageRoom(age) >= shortest {
			suffix, room = m.ageSuffix(age), m.ageRoom(age)
		}
		if remaining-room-ansi.StringWidth(counts) < shortest {
			counts = ""
		}
		text := lead + tail(name, max(0, remaining-room-ansi.StringWidth(counts))) + counts
		if suffix != "" && i != m.file {
			suffix = muted + suffix + reset
		}
		text += suffix
		lines[k].text = m.listRow(text, at, i == m.file, 0, width)
	}
}
func (m model) fileLines(height, width int) []string {
	if m.snapshot.Cached {
		return []string{muted + "Live changes loading…" + reset}
	}
	if m.inventoryOnly() {
		return []string{muted + "Other repository · inventory only" + reset, muted + "Use --repo to monitor files" + reset}
	}
	entries := m.fileEntryLayout()
	if len(entries) == 0 {
		return []string{muted + "No matching changes" + reset}
	}
	start := listStart(entries, m.file, height, m.fileTop, m.fileManual)
	visible := entries[start:min(len(entries), start+max(1, height))]
	m.formatFileEntries(visible, width)
	lines := make([]string, 0, len(visible))
	for _, e := range visible {
		lines = append(lines, e.text)
	}
	return lines
}
func (m model) diffLines(height int) []string {
	if m.snapshot.Cached {
		return []string{muted + "Cached inventory; verifying live Git state…" + reset}
	}
	if m.inventoryOnly() {
		return []string{muted + "Other repositories are not monitored for file changes." + reset, muted + "Select this repository with --repo to enable monitoring." + reset}
	}
	if len(m.stream) == 0 && m.diffError != "" {
		return []string{red + safe(m.diffError) + reset}
	}
	if len(m.stream) == 0 && m.diff.Text == "" {
		if m.diffBusy {
			return []string{muted + "Loading diff…" + reset}
		}
		if len(m.changes()) == 0 {
			return []string{muted + "Changes will appear here as files are edited." + reset}
		}
		return []string{muted + "No changes in this view. Press s to toggle staged." + reset}
	}
	rows, scroll := m.diffViewportRows(height)
	start, pinned := diffViewport(rows, scroll, height)
	var lines []string
	for _, row := range pinned {
		lines = append(lines, renderDiffRow(row, m.diffWidth()))
	}
	for i := start; i < len(rows) && len(lines) < height; i++ {
		lines = append(lines, renderDiffRow(rows[i], m.diffWidth()))
	}
	return lines
}

// Rendering, paging, and mouse hit testing share the pinned header and its
// content offset. Short panes reserve at least one row for scrollable content.
func diffViewport(rows []diffRow, scroll, height int) (int, []diffRow) {
	start := max(0, min(scroll, max(0, len(rows)-1)))
	if height < 2 {
		return start, nil
	}
	header, file := -1, -1
	for i := 0; i <= start && i < len(rows); i++ {
		if rows[i].fileHeader {
			file, header = i, -1
		}
		if rows[i].hunk {
			header = i
		}
	}
	if file >= 0 {
		pinned := []diffRow{rows[file]}
		if header >= 0 && height >= 3 {
			pinned = append(pinned, rows[header])
			if height >= 4 && header+1 < len(rows) && rows[header+1].hunkDetails {
				pinned = append(pinned, rows[header+1])
			}
		}
		if start == file {
			start++
		}
		if header >= 0 && len(pinned) > 1 {
			for start >= header && start < header+len(pinned)-1 {
				start++
			}
		}
		return start, pinned
	}
	if header < 0 {
		return start, []diffRow{{unified: cyan + "n/p hunks · e context" + reset}}
	}
	pinned := []diffRow{rows[header]}
	if height >= 3 && header+1 < len(rows) && rows[header+1].hunkDetails {
		pinned = append(pinned, rows[header+1])
	}
	for start >= header && start < header+len(pinned) {
		start++
	}
	return start, pinned
}

func (m model) footer() string { return " " + controlText(m.footerControls(), " · ") }

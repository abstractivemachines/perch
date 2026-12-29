package ui

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// Below narrowWidth there is no room for panes side by side, so they stack at
// full width. Below the minimums even one pane has no usable space.
const (
	narrowWidth   = 60
	minimumWidth  = 30
	minimumHeight = 12
)

// narrow reports whether the window's width overrides the chosen layout. The
// choice and the pane sizes are kept for when the window is wide again.
func (m model) narrow() bool { return m.width < narrowWidth }

func (m model) tooSmall() bool { return m.width < minimumWidth || m.height < minimumHeight }

// narrowHeights divides the body between the stacked panes: half to the
// focused one, the rest shared. Each pane's title doubles as the border under
// the one above. A window too short for that shows the focused pane alone.
func (m model) narrowHeights() [3]int {
	var heights [3]int
	rows := m.bodyHeight() - 2
	if rows < 5 {
		heights[m.focus] = m.bodyHeight()
		return heights
	}
	half := (rows + 1) / 2
	rest := rows - half
	share := (rest + 1) / 2
	for i := range heights {
		if i == m.focus {
			heights[i] = half
			continue
		}
		heights[i] = share
		share = rest - share
	}
	return heights
}

func (m model) narrowGeometry() [3]pane {
	var p [3]pane
	y := 5
	for i, h := range m.narrowHeights() {
		if h > 0 {
			p[i] = pane{1, y, max(1, m.width-2), h}
			y += h + 1
		}
	}
	return p
}

// keepSelectionsShown stops a narrow pane from hiding its selected row when it
// shrinks. A list scrolled by the wheel keeps its first row, so moving the
// focus or resizing could otherwise cut the selection off at the bottom.
func (m *model) keepSelectionsShown(before model) {
	if !m.narrow() || m.focus == before.focus && m.width == before.width && m.height == before.height {
		return
	}
	if m.navManual && before.selectionShown(0) && !m.selectionShown(0) {
		m.navManual = false
	}
	if m.fileManual && before.selectionShown(1) && !m.selectionShown(1) {
		m.fileManual = false
	}
}

func (m model) selectionShown(paneIndex int) bool {
	entries, index, top, manual := m.navigationLines(), m.worktree, m.navTop, m.navManual
	if paneIndex == 1 {
		entries, index, top, manual = m.fileEntryLayout(), m.file, m.fileTop, m.fileManual
	}
	height := m.geometry()[paneIndex].h
	start := listStart(entries, index, height, top, manual)
	for _, entry := range entries[start:min(len(entries), start+height)] {
		if entry.index == index && !entry.contextOnly {
			return true
		}
	}
	return false
}

type clickPoint struct {
	x, y int
	at   time.Time
}

// repeatsResizeClick reports the second half of a double-click whose first half
// focused a narrow pane. Focusing resizes the panes, so a different row is
// under the pointer by then.
func (m model) repeatsResizeClick(e tea.Mouse) bool {
	last := m.resizeClick
	return m.narrow() && e.X == last.x && e.Y == last.y && wallNow().Sub(last.at) < 500*time.Millisecond
}

// titleLine fits the title to its room. The time matters most while paused,
// when the title is longest, so "observed" goes first. A narrow window then
// drops what matters least, keeping the state to the end.
func (m model) titleLine(state, stamp string, room int) string {
	separator := "  ·  "
	if m.narrow() {
		separator = " · "
	}
	line := func(name bool, parts ...string) string {
		text := " "
		if name {
			text = cyan + " PERCH " + reset
		}
		text += parts[0] + muted
		for _, part := range parts[1:] {
			text += separator + part
		}
		return text + reset
	}
	brief := state
	switch {
	case m.paused:
		brief = "PAUSED"
	case m.snapshot.Cached:
		brief = "CACHED"
	}
	clock := strings.TrimPrefix(stamp, "observed ")
	titles := []string{line(true, state, stamp, "local Git"), line(true, state, clock, "local Git")}
	if m.narrow() {
		titles = append(titles, line(true, state, clock), line(false, state, clock), line(false, brief, clock),
			line(true, state), line(false, state), line(false, brief))
	}
	title := ""
	for _, title = range titles {
		if ansi.StringWidth(title) <= room {
			break
		}
	}
	return fit(title, room)
}

// narrowHelp drops the keys that do nothing in a narrow window and says why.
func narrowHelp(lines []string) []string {
	help := []string{fmt.Sprintf(" Panes stack below %d columns. Widen the window for columns and resizing.", narrowWidth), ""}
	for _, line := range lines {
		switch key, _, _ := strings.Cut(strings.TrimSpace(line), "  "); key {
		case "Ctrl+Left/Right", "Ctrl+Up/Down", "0", "L (Shift+l)":
			continue
		}
		line = strings.Replace(line, "Drag dividers; hold Shift", "Hold Shift", 1)
		line = strings.Replace(line, "beside the list", "in place of the list", 1)
		help = append(help, line)
	}
	return help
}

const narrowIndent = 5

// infoWidth is the room for a line of help, configuration or ownership text,
// less the indent of its wrapped lines in a narrow window.
func (m model) infoWidth() int {
	if m.narrow() {
		return m.width - narrowIndent - 1
	}
	return m.width
}

// infoLines wraps the help, configuration and ownership text in a narrow
// window. The branch list keeps one row per line, which clicks rely on.
func (m model) infoLines() []string {
	lines := m.infoContent()
	if !m.narrow() || !m.help && !m.config && !m.ownership {
		return lines
	}
	var wrapped []string
	for _, line := range lines {
		// Column padding would push most of the text onto further lines.
		text := strings.TrimLeft(line, " ")
		lead := strings.Repeat(" ", min(narrowIndent, len(line)-len(text)))
		text = columnPadding.ReplaceAllString(text, "  ")
		for i, part := range strings.Split(ansi.Wrap(lead+text, m.infoWidth(), ""), "\n") {
			if i > 0 {
				part = strings.Repeat(" ", narrowIndent) + strings.TrimLeft(part, " ")
			}
			wrapped = append(wrapped, part)
		}
	}
	return wrapped
}

var columnPadding = regexp.MustCompile(` {3,}`)

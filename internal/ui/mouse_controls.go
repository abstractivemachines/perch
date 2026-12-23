package ui

import (
	"fmt"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/abstractivemachines/perch/internal/monitor"
	"github.com/charmbracelet/x/ansi"
)

// Labels and hit regions share one source. Coordinates use terminal cells, not
// bytes, and a partially clipped control is never clickable.
type uiControl struct{ text, action string }

func controlText(parts []uiControl, separator string) string {
	labels := make([]string, 0, len(parts))
	for _, part := range parts {
		labels = append(labels, part.text)
	}
	return strings.Join(labels, separator)
}
func controlAt(parts []uiControl, separator string, x, width int) string {
	if x < 0 || x >= width {
		return ""
	}
	visible := width
	if ansi.StringWidth(controlText(parts, separator)) > width {
		visible--
	}
	offset := 0
	for _, part := range parts {
		end := offset + ansi.StringWidth(part.text)
		if x >= offset && x < end && end <= visible {
			return part.action
		}
		offset = end + ansi.StringWidth(separator)
	}
	return ""
}

func (m model) footerControls() []uiControl {
	if m.menu {
		return []uiControl{{"↑ previous", "key:up"}, {"↓ next", "key:down"}, {"Enter choose", "key:enter"}, {"Esc close", "key:esc"}}
	}
	if m.history {
		if m.historyPreview.record.File != "" {
			if m.historyPreview.focused {
				parts := []uiControl{{"←/h history", "key:left"}, {"Esc close diff", "key:esc"}}
				if m.historyPreview.message != "" {
					return parts
				}
				return append(parts, uiControl{"↑/k scroll", "key:up"}, uiControl{"↓/j scroll", "key:down"}, uiControl{"s staged/unstaged", "key:s"}, uiControl{"v split/unified", "key:v"}, uiControl{"e context", "key:e"}, uiControl{"n next hunk", "key:n"}, uiControl{"p previous hunk", "key:p"})
			}
			return []uiControl{{"→/l diff", "key:right"}, {"Enter open", "key:enter"}, {"Esc close diff", "key:esc"}, {"↑/k previous", "key:up"}, {"↓/j next", "key:down"}, {"z directory", "key:z"}, {"[ window", "key:["}, {"] window", "key:]"}}
		}
		open := "Enter current diff"
		parts := []uiControl{{"←/h window", "key:left"}, {"→/l window", "key:right"}, {"↑/k previous", "key:up"}, {"↓/j next", "key:down"}}
		rows := m.historyRows()
		if m.historyIndex >= 0 && m.historyIndex < len(rows) {
			row := rows[m.historyIndex]
			if row.directory != "" {
				open = "Enter expand"
				if m.historyExpanded[row.key()] {
					open = "Enter collapse"
				}
			} else if row.record.File != "" {
				parts = append(parts, uiControl{"z collapse directory", "key:z"})
			}
		}
		return append(parts, uiControl{open, "key:enter"}, uiControl{"Esc live", "key:esc"}, uiControl{"Menu", "menu"})
	}
	if m.search {
		return []uiControl{{"↑ previous", "key:up"}, {"↓ next", "key:down"}, {"Enter jump", "key:enter"}, {"Clear", "search:clear"}, {"Esc close", "key:esc"}}
	}
	if m.help || m.config || m.branches || m.ownership {
		return []uiControl{{"↑ scroll", "key:up"}, {"↓ scroll", "key:down"}, {"PgUp", "key:pgup"}, {"PgDn", "key:pgdown"}, {"Esc return", "key:esc"}, {"Menu", "menu"}}
	}
	toggle := "z collapse"
	if m.current() != nil && m.collapsed[repoKey(m.snapshot.Repositories[m.rows[m.worktree].repo])] {
		toggle = "z expand"
	}
	var parts []uiControl
	switch m.focus {
	case 0:
		parts = append(parts, uiControl{"S sort", "key:S"})
		if m.current() != nil {
			repo := m.snapshot.Repositories[m.rows[m.worktree].repo]
			if m.ownedRepositories[monitor.RepositoryID(repo)] {
				parts = append(parts, uiControl{"y undo Yours", "key:y"})
			} else if repoGroup(repo) == "uncertain" {
				parts = append(parts, uiControl{"y mark Yours", "key:y"})
			}
			if !m.collapsed[repoKey(repo)] {
				if m.isExcluded(repo, *m.current()) {
					parts = append(parts, uiControl{"x restore", "key:x"})
				} else if m.repositoryGroup(repo) == "owned" {
					parts = append(parts, uiControl{"x exclude", "key:x"})
				}
			}
		}
		parts = append(parts, uiControl{toggle, "key:z"}, uiControl{m.worktreeToggleHint(), "key:w"}, uiControl{"t filter", "key:t"})
	case 1:
		parts = []uiControl{{"[ prev file", "key:["}, {"] next file", "key:]"}, {"s staged", "key:s"}, {"t filter", "key:t"}}
	case 2:
		parts = []uiControl{{"p prev hunk", "key:p"}, {"n next hunk", "key:n"}, {"e context", "key:e"}, {"v split", "key:v"}, {"f expand", "key:f"}}
	}
	return append(parts, uiControl{"H history", "key:H"}, uiControl{"/ search", "key:/"}, uiControl{"←/h pane", "key:left"}, uiControl{"→/l pane", "key:right"}, uiControl{"L layout", "key:L"}, uiControl{"? help", "key:?"})
}

func (m model) menuControls() []uiControl {
	pause := "Pause automatic refresh"
	if m.paused {
		pause = "Resume automatic refresh"
	}
	expand := "Expand diff"
	if m.full {
		expand = "Restore dashboard"
	}
	parts := []uiControl{
		{"Search repositories, worktrees, branches and files", "key:/"},
		{"Activity history: last " + fmt.Sprint(m.historyWindow()) + " hours", "key:H"},
		{"Focus worktrees", "pane:0"}, {"Focus files", "pane:1"}, {"Focus diff", "pane:2"},
		{"Change sort: " + m.sortMode(), "key:S"},
		{fmt.Sprintf("Change activity time scale: %d of %d, last %s", m.activityScale(), len(activityScales), shortSpan(m.activityStages().window)), "key:T"},
		{"Show all changes", "filter:"}, {"Show dirty worktrees", "filter:dirty"}, {"Show conflicts", "filter:conflicts"}, {"Show staged changes", "filter:staged"}, {"Show untracked files", "filter:untracked"},
		{"Toggle main / linked worktrees", "key:w"}, {"Expand / collapse repository", "worktree:z"},
	}
	if w := m.current(); w != nil {
		repo := m.snapshot.Repositories[m.rows[m.worktree].repo]
		if !m.collapsed[repoKey(repo)] {
			if m.isExcluded(repo, *w) {
				parts = append(parts, uiControl{"Restore excluded worktree", "worktree:x"})
			} else if m.repositoryGroup(repo) == "owned" {
				parts = append(parts, uiControl{"Exclude selected worktree", "worktree:x"})
			}
		}
		if m.ownedRepositories[monitor.RepositoryID(repo)] {
			parts = append(parts, uiControl{"Undo manual Yours classification", "worktree:y"})
		} else if repoGroup(repo) == "uncertain" {
			parts = append(parts, uiControl{"Mark repository as Yours", "worktree:y"})
		}
	}
	return append(parts, []uiControl{
		{"Switch columns / navigation above diff", "key:L"}, {expand, "key:f"}, {"Switch split / unified diff", "key:v"}, {"Switch staged / unstaged diff", "key:s"}, {"Expand / fold diff context", "key:e"},
		{"Previous changed file", "key:["}, {"Next changed file", "key:]"}, {"Previous diff hunk", "key:p"}, {"Next diff hunk", "key:n"}, {"Scroll diff left", "key:shift+left"}, {"Scroll diff right", "key:shift+right"},
		{"Inspect ownership and full paths", "key:i"}, {"Browse local branches", "key:b"}, {"Inspect Git configuration", "key:c"},
		{pause, "key:space"}, {"Refresh now", "key:r"}, {"Reset filters", "key:a"}, {"Reset pane sizes", "key:0"}, {"Help", "key:?"}, {"Quit", "key:q"},
	}...)
}
func (m model) menuStart() int { return max(0, m.menuIndex-(m.bodyHeight()-1)) }
func (m model) menuLines() []string {
	parts := m.menuControls()
	lines := []string{cyan + fmt.Sprintf(" MENU · %d/%d · click an action · Esc close", min(m.menuIndex+1, len(parts)), len(parts)) + reset}
	for i := m.menuStart(); i < len(parts) && len(lines) < m.bodyHeight()+1; i++ {
		text := "  " + parts[i].text
		if i == m.menuIndex {
			text = selected + selectionMark + " " + parts[i].text + reset
		}
		lines = append(lines, text)
	}
	return lines
}
func (m *model) menuKey(key tea.KeyPressMsg) tea.Cmd {
	switch key.String() {
	case "esc", "m":
		m.menu = false
	case "q", "ctrl+c":
		return m.activateAction("key:q")
	case "up", "k":
		m.menuIndex = max(0, m.menuIndex-1)
	case "down", "j":
		m.menuIndex = min(len(m.menuControls())-1, m.menuIndex+1)
	case "pgup":
		m.menuIndex = max(0, m.menuIndex-m.bodyHeight())
	case "pgdown":
		m.menuIndex = min(len(m.menuControls())-1, m.menuIndex+m.bodyHeight())
	case "home", "g":
		m.menuIndex = 0
	case "end", "G":
		m.menuIndex = len(m.menuControls()) - 1
	case "enter":
		return m.activateAction(m.menuControls()[min(m.menuIndex, len(m.menuControls())-1)].action)
	}
	return nil
}

func actionKey(key string) tea.KeyPressMsg {
	codes := map[string]rune{"esc": tea.KeyEscape, "up": tea.KeyUp, "down": tea.KeyDown, "left": tea.KeyLeft, "right": tea.KeyRight, "pgup": tea.KeyPgUp, "pgdown": tea.KeyPgDown, "enter": tea.KeyEnter, "space": tea.KeySpace}
	if code, ok := codes[key]; ok {
		return tea.KeyPressMsg{Code: code}
	}
	if key == "shift+left" {
		return tea.KeyPressMsg{Code: tea.KeyLeft, Mod: tea.ModShift}
	}
	if key == "shift+right" {
		return tea.KeyPressMsg{Code: tea.KeyRight, Mod: tea.ModShift}
	}
	return tea.KeyPressMsg{Code: []rune(key)[0]}
}
func (m *model) activateAction(action string) tea.Cmd {
	if action == "" {
		return nil
	}
	if action == "history-focus:list" || action == "history-focus:diff" {
		m.historyPreview.focused = action == "history-focus:diff"
		return nil
	}
	if action == "menu" {
		m.menu = !m.menu
		m.menuIndex = 0
		m.drag = 0
		return nil
	}
	if action == "search:clear" {
		m.query = ""
		m.searchIndex = 0
		m.findResults()
		return nil
	}
	if strings.HasPrefix(action, "history:") {
		switch action {
		case "history:12":
			m.setHistoryWindow(12)
		case "history:24":
			m.setHistoryWindow(24)
		case "history:48":
			m.setHistoryWindow(48)
		}
		return nil
	}
	if strings.HasPrefix(action, "scale:") {
		if scale, err := strconv.Atoi(strings.TrimPrefix(action, "scale:")); err == nil {
			m.setActivityScale(scale)
		} else {
			m.cycleActivityScale()
		}
		return nil
	}
	if m.menu {
		switch action {
		case "key:up", "key:down", "key:pgup", "key:pgdown", "key:enter", "key:esc":
			return m.menuKey(actionKey(strings.TrimPrefix(action, "key:")))
		}
	}
	if m.menu {
		m.menu = false
		m.help, m.branches, m.config, m.ownership, m.search, m.history = false, false, false, false, false, false
	}
	if strings.HasPrefix(action, "dashboard:") {
		m.search = false
		m.revealPane()
		action = "key:" + strings.TrimPrefix(action, "dashboard:")
	}
	if strings.HasPrefix(action, "pane:") {
		switch action {
		case "pane:0":
			m.focus, m.full = 0, false
		case "pane:1":
			m.focus, m.full = 1, false
		case "pane:2":
			m.focus = 2
		}
		return nil
	}
	if strings.HasPrefix(action, "scope:") {
		m.scope = strings.TrimPrefix(action, "scope:")
		m.savedScope, m.scopeSelected = m.scope, true
		m.search = false
		history := m.history
		m.revealPane()
		m.history, m.historyIndex = history, 0
		m.worktree, m.file, m.infoScroll = 0, 0, 0
		m.navManual, m.fileManual = false, false
		m.rebuildRows()
		return m.pickFile()
	}
	if strings.HasPrefix(action, "filter:") {
		m.search = false
		m.revealPane()
		m.filter = strings.TrimPrefix(action, "filter:")
		return m.refilter()
	}
	if strings.HasPrefix(action, "worktree:") {
		m.focus = 0
		action = "key:" + strings.TrimPrefix(action, "worktree:")
	}
	key := strings.TrimPrefix(action, "key:")
	next, cmd := m.update(actionKey(key))
	*m = next.(model)
	return cmd
}

// This is evaluated from the same controls that render the visible UI, so text
// inside a filename, branch or Git config value cannot create an action.
func (m model) chromeAction(x, y int) string {
	if y == 0 && x >= m.width-8 {
		return "menu"
	}
	if y == 0 {
		return controlAt(m.scaleControls(), "", x-(m.width-8-scaleWidth), scaleWidth)
	}
	if y == 1 {
		return controlAt(m.scopeControls(), "  ", x-1, m.width-1)
	}
	if y == 2 && !m.showBusy() && !m.history {
		return controlAt(m.filterControls(), " · ", x-1, m.width-1)
	}
	if y == m.height-1 {
		offset := 1
		if m.visibleDiffTruncated() {
			offset += ansi.StringWidth(" Preview truncated at 512 KiB · ")
		}
		return controlAt(m.footerControls(), " · ", x-offset, m.width-offset)
	}
	if m.menu || m.search {
		return ""
	}
	if m.history {
		if y == 4 {
			return controlAt(m.historyControls(), " · ", x-1, m.width-1)
		}
		if m.historyPreview.record.File != "" && y == 5 {
			panes := m.historyGeometry()
			if x >= panes[1].x-1 && x < panes[1].x+panes[1].w {
				if action := controlAt(m.historyDiffControls(), " · ", x-panes[1].x, panes[1].w); action != "" {
					return action
				}
				return "history-focus:diff"
			}
			if x >= 0 && x < panes[0].x+panes[0].w {
				return "history-focus:list"
			}
		}
		return ""
	}
	if m.help || m.config || m.branches || m.ownership {
		if y == 5 && x >= 1 && x < min(m.width, ansi.StringWidth(m.infoTitle())+1) {
			return "key:esc"
		}
		return ""
	}
	if y == 3 {
		return "key:i"
	}
	for i, p := range m.geometry() {
		if p.w == 0 || y != p.y-1 || x < p.x || x >= p.x+p.w {
			continue
		}
		if i == 2 {
			if action := controlAt(m.diffTitleControls(), " · ", x-p.x, p.w); action != "" {
				if action == "key:3" {
					return "pane:2"
				}
				return action
			}
			if x-p.x >= min(p.w, ansi.StringWidth(m.diffTitle())) {
				return ""
			}
		}
		return fmt.Sprintf("pane:%d", i)
	}
	return ""
}

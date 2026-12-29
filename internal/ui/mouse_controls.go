package ui

import (
	"fmt"
	"slices"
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
		return append(parts, uiControl{open, "key:enter"}, uiControl{"Esc live", "key:esc"}, uiControl{"m menu", "menu"})
	}
	if m.search {
		return []uiControl{{"↑ previous", "key:up"}, {"↓ next", "key:down"}, {"Enter jump", "key:enter"}, {"Clear", "search:clear"}, {"Esc close", "key:esc"}}
	}
	if m.help || m.config || m.branches || m.ownership {
		return []uiControl{{"↑ scroll", "key:up"}, {"↓ scroll", "key:down"}, {"PgUp", "key:pgup"}, {"PgDn", "key:pgdown"}, {"Esc return", "key:esc"}, {"m menu", "menu"}}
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
	parts = append(parts, uiControl{"H history", "key:H"}, uiControl{"/ search", "key:/"}, uiControl{"←/h pane", "key:left"}, uiControl{"→/l pane", "key:right"})
	if !m.narrow() {
		parts = append(parts, uiControl{"L layout", "key:L"})
	}
	return append(parts, uiControl{"? help", "key:?"})
}

// menuItem is one action in the menu. key is the shortcut that does the same
// from the dashboard, as Bubble Tea names it; the menu shows it and accepts it.
type menuItem struct{ group, key, text, action string }

func (i menuItem) keyLabel() string {
	switch i.key {
	case "space":
		return "Space"
	case "shift+left":
		return "Shift+←"
	case "shift+right":
		return "Shift+→"
	}
	return i.key
}

// menuItems lists the actions by group.
func (m model) menuItems() []menuItem {
	pause := "Pause automatic refresh"
	if m.paused {
		pause = "Resume automatic refresh"
	}
	expand := "Expand diff"
	if m.full {
		expand = "Restore dashboard"
	}
	changes := "all changes"
	if m.filter != "" {
		changes = m.filter
	}
	list := "All"
	for _, tab := range scopeTabs {
		if tab.key == m.scope {
			list = tab.label
		}
	}
	const view, filter, diff, repository, app = "View", "Filter", "Diff", "Repository", "App"
	items := []menuItem{
		{view, "/", "Search repositories, worktrees, branches, files", "key:/"},
		{view, "H", "Activity history: last " + fmt.Sprint(m.historyWindow()) + " hours", "key:H"},
		{view, "T", fmt.Sprintf("Change activity time scale: %d of %d, last %s", m.activityScale(), len(activityScales), shortSpan(m.activityStages().window)), "key:T"},
		{view, "S", "Change sort: " + m.sortMode(), "key:S"},
		{view, "L", "Switch columns / navigation above diff", "key:L"},
		{view, "0", "Reset pane sizes", "key:0"},
		{view, "1", "Focus worktrees", "key:1"}, {view, "2", "Focus files", "key:2"}, {view, "3", "Focus diff", "key:3"},
		{filter, "o", "Switch list: " + list, "key:o"},
		{filter, "t", "Cycle change filter: " + changes, "key:t"},
		{filter, "", "Show all changes", "filter:"}, {filter, "", "Show dirty worktrees", "filter:dirty"}, {filter, "", "Show conflicts", "filter:conflicts"}, {filter, "", "Show staged changes", "filter:staged"}, {filter, "", "Show untracked files", "filter:untracked"},
		{filter, "w", "Toggle main / linked worktrees", "key:w"},
		{filter, "a", "Reset filters", "key:a"},
		{diff, "v", "Switch split / unified diff", "key:v"},
		{diff, "s", "Switch staged / unstaged diff", "key:s"},
		{diff, "e", "Expand / fold diff context", "key:e"},
		{diff, "f", expand, "key:f"},
		{diff, "]", "Next changed file", "key:]"}, {diff, "[", "Previous changed file", "key:["},
		{diff, "n", "Next diff hunk", "key:n"}, {diff, "p", "Previous diff hunk", "key:p"},
		{diff, "shift+right", "Scroll diff right", "key:shift+right"}, {diff, "shift+left", "Scroll diff left", "key:shift+left"},
	}
	if w := m.current(); w != nil {
		// Name the target: from history or a full-screen diff the dashboard's
		// selection, which these act on, is out of sight.
		repo := m.snapshot.Repositories[m.rows[m.worktree].repo]
		name := safe(repositoryName(repo))
		branch := w.Branch
		if w.Detached || branch == "" {
			branch = shortPath(w.Path)
		}
		tree := name + " / " + safe(branch)
		items = append(items, menuItem{repository, "z", "Expand / collapse repository: " + name, "worktree:z"})
		if !m.collapsed[repoKey(repo)] {
			if m.isExcluded(repo, *w) {
				items = append(items, menuItem{repository, "x", "Restore excluded worktree: " + tree, "worktree:x"})
			} else if m.repositoryGroup(repo) == "owned" {
				items = append(items, menuItem{repository, "x", "Exclude selected worktree: " + tree, "worktree:x"})
			}
		}
		if m.ownedRepositories[monitor.RepositoryID(repo)] {
			items = append(items, menuItem{repository, "y", "Undo manual Yours classification: " + name, "worktree:y"})
		} else if repoGroup(repo) == "uncertain" {
			items = append(items, menuItem{repository, "y", "Mark repository as Yours: " + name, "worktree:y"})
		}
	}
	if m.narrow() {
		// The window decides the layout and the focus sizes the panes.
		items = slices.DeleteFunc(items, func(i menuItem) bool { return i.key == "L" || i.key == "0" })
	}
	return append(items,
		menuItem{repository, "i", "Inspect ownership and full paths", "key:i"},
		menuItem{repository, "b", "Browse local branches", "key:b"},
		menuItem{repository, "c", "Inspect Git configuration", "key:c"},
		menuItem{app, "r", "Refresh now", "key:r"},
		menuItem{app, "space", pause, "key:space"},
		menuItem{app, "?", "Help", "key:?"},
		menuItem{app, "q", "Quit", "key:q"},
	)
}

// menuRows lays the items out under their group headings: each row is an
// item's index i, or ^i for the heading above it.
func menuRows(items []menuItem) []int {
	var rows []int
	for i, item := range items {
		if i == 0 || item.group != items[i-1].group {
			rows = append(rows, ^i)
		}
		rows = append(rows, i)
	}
	return rows
}

// menuVisible is the menu's rows from the first one on screen, scrolled so the
// selected item is in view.
func (m model) menuVisible(items []menuItem) []int {
	rows := menuRows(items)
	at := slices.Index(rows, min(m.menuIndex, len(items)-1))
	start := max(0, at-(m.bodyHeight()-1))
	return rows[start:min(len(rows), start+m.bodyHeight())]
}

// pageMenu moves by a screenful of rows, headings included, so that paging
// shows every item.
func (m *model) pageMenu(direction int) {
	items := m.menuItems()
	rows := menuRows(items)
	at := slices.Index(rows, min(m.menuIndex, len(items)-1)) + direction*(m.bodyHeight()-1)
	at = max(0, min(at, len(rows)-1))
	if rows[at] < 0 {
		if direction < 0 && at > 0 {
			at--
		} else {
			at++
		}
	}
	m.menuIndex = rows[at]
}

// followMenuItem keeps the highlight on its action when a refresh adds or
// removes items: one that slid from Help to Quit would run on the next Enter.
func (m *model) followMenuItem(before []menuItem) {
	items := m.menuItems()
	if m.menuIndex < len(before) {
		action := before[m.menuIndex].action
		if at := slices.IndexFunc(items, func(i menuItem) bool { return i.action == action }); at >= 0 {
			m.menuIndex = at
		}
	}
	m.menuIndex = max(0, min(m.menuIndex, len(items)-1))
}

// menuItemAt is the item drawn on a row of the menu's body.
func (m model) menuItemAt(row int) (menuItem, bool) {
	items := m.menuItems()
	rows := m.menuVisible(items)
	if row < 0 || row >= len(rows) || rows[row] < 0 {
		return menuItem{}, false
	}
	return items[rows[row]], true
}

func (m model) menuLines() []string {
	items := m.menuItems()
	lines := []string{cyan + fmt.Sprintf(" MENU · %d/%d · click an action or press its key · Esc close", min(m.menuIndex+1, len(items)), len(items)) + reset}
	rows := m.menuVisible(items)
	for _, i := range rows {
		if i < 0 {
			lines = append(lines, bold+" "+items[^i].group+reset)
			continue
		}
		key := fmt.Sprintf("%-8s", items[i].keyLabel())
		if i == m.menuIndex {
			lines = append(lines, selected+selectionMark+"  "+key+items[i].text+reset)
		} else {
			lines = append(lines, "   "+muted+key+reset+items[i].text)
		}
	}
	return lines
}

// menuSettings change something and leave you where you were. The other
// actions go to the dashboard or to the view they name.
var menuSettings = map[string]bool{"key:T": true, "key:S": true, "key:L": true, "key:0": true, "key:v": true, "key:s": true, "key:e": true, "key:r": true, "key:space": true}

// menuPreviewKeys act on the diff open beside the history, when there is one.
var menuPreviewKeys = map[string]bool{"key:s": true, "key:v": true, "key:e": true, "key:n": true, "key:p": true, "key:shift+left": true, "key:shift+right": true}

// chooseFromMenu closes the menu and runs an action from it. Settings run on
// the dashboard underneath, whose keys they are, and then put back the view
// the menu was opened from.
func (m *model) chooseFromMenu(action string) tea.Cmd {
	m.menu = false
	preview := &m.historyPreview
	if m.history && (action == "key:o" || preview.record.File != "" && menuPreviewKeys[action]) {
		// History has these keys itself. The diff's need its pane focused and
		// the list's the other; either way the focus stays where it was.
		focused := preview.focused
		preview.focused = action != "key:o"
		cmd := m.activateAction(action)
		m.historyPreview.focused = focused
		return cmd
	}
	help, branches, config, ownership, search, history := m.help, m.branches, m.config, m.ownership, m.search, m.history
	m.help, m.branches, m.config, m.ownership, m.search, m.history = false, false, false, false, false, false
	cmd := m.activateAction(action)
	if menuSettings[action] {
		m.help, m.branches, m.config, m.ownership, m.search, m.history = help, branches, config, ownership, search, history
	}
	return cmd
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
		m.menuIndex = min(len(m.menuItems())-1, m.menuIndex+1)
	case "pgup":
		m.pageMenu(-1)
	case "pgdown":
		m.pageMenu(1)
	case "home", "g":
		m.menuIndex = 0
	case "end", "G":
		m.menuIndex = len(m.menuItems()) - 1
	case "enter":
		items := m.menuItems()
		return m.activateAction(items[min(m.menuIndex, len(items)-1)].action)
	default:
		for _, item := range m.menuItems() {
			if item.key != "" && item.key == key.String() {
				return m.activateAction(item.action)
			}
		}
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
		return m.chooseFromMenu(action)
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
		m.focus, m.full = 0, false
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

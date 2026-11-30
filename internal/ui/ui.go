package ui

import (
	"context"
	"fmt"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/abstractivemachines/branchwatch/internal/monitor"
)

type Options struct {
	Paths    []string
	Roots    []string
	Interval time.Duration
	Workers  int
	Offline  bool
}
type worktreeRow struct {
	repo int
	tree int
}
type snapshotMsg monitor.Snapshot
type refreshMsg struct {
	result   monitor.RefreshResult
	identity monitor.Identity
}
type tickMsg struct{}
type pulseMsg struct{}
type progressMsg monitor.Progress
type filesystemMsg struct {
	notice monitor.Notice
	open   bool
}
type diffMsg struct {
	generation int
	diff       monitor.Diff
	err        error
	prepared   *preparedDiff
	key        diffKey
	heights    [4]int
	memory     int
}

type model struct {
	ctx                                             context.Context
	opts                                            Options
	snapshot                                        monitor.Snapshot
	rows                                            []worktreeRow
	worktree, file, focus, width, height            int
	scroll, horizontal                              int
	busy, split, full, staged, branches, help       bool
	stacked                                         bool
	statePath, stateError                           string
	diff                                            monitor.Diff
	diffError                                       string
	diffBusy                                        bool
	generation                                      int
	cancelDiff                                      context.CancelFunc
	stream                                          []diffSection
	streamPath, streamFilter                        string
	loadingKey                                      diffKey
	pendingDiffEnd                                  diffKey
	watcher                                         *monitor.Watcher
	watchError                                      string
	pending, config                                 bool
	pendingRefresh                                  monitor.RefreshRequest
	lastIdentity                                    monitor.Identity
	paused                                          bool
	pausedDiff                                      bool
	infoScroll                                      int
	progress                                        monitor.Progress
	progressEvents                                  chan monitor.Progress
	identity                                        *monitor.IdentityProvider
	scope                                           string
	savedScope                                      string
	scopeSelected                                   bool
	sortBy                                          string
	excludedWorktrees, ownedRepositories            map[string]bool
	ownership                                       bool
	pulse                                           int
	pulseRunning                                    bool
	worktreePercent, filePercent, navigationPercent int
	filter                                          string
	linkedOnly, unfold                              bool
	collapsed                                       map[string]bool
	collapsedSelection                              map[string]string
	navTop, fileTop                                 int
	navManual, fileManual                           bool
	drag                                            int
	navigationDragOffset                            int
	menu                                            bool
	menuIndex                                       int
	search                                          bool
	query                                           string
	searchIndex                                     int
	searchResults                                   []searchResult
	activity                                        map[string]time.Time
	clock                                           time.Time
	ageRunning                                      bool
	ageDue                                          time.Time
	ageGeneration                                   uint64
	stats                                           map[string]monitor.FileStat
	statsPath                                       string
	statsStaged                                     bool
	statsError                                      string
	statsGeneration                                 int
	cancelStats                                     context.CancelFunc
	prepared                                        *preparedDiff
	diffKey                                         diffKey
	hunkHistory                                     map[diffKey]hunkHistory
	history                                         bool
	historyHours, historyIndex                      int
	historyMessage, historyPath, historyError       string
	historyRecords                                  map[string]activityRecord
	historyExpanded                                 map[string]bool
	historyCache                                    *historyViewCache
	historyPreview                                  historyDiffPreview
	historyDiffGeneration                           int
	cancelHistoryDiff                               context.CancelFunc
	historyWriter                                   *historyWriter
	historyRevision, historySaved                   uint64
	historySavePending, historySaving               bool
}

func Run(ctx context.Context, opts Options) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	m := model{ctx: ctx, opts: opts, width: 120, height: 30, busy: true, split: true}
	m.progressEvents = make(chan monitor.Progress, 1)
	m.identity = &monitor.IdentityProvider{}
	m.scope = "all"
	m.restoreUIState()
	m.restoreActivityHistory()
	if cached, err := monitor.LoadInventory("", opts.Paths, opts.Roots); err == nil {
		m.snapshot = cached
		m.rebuildRows()
	}
	var err error
	m.watcher, err = monitor.NewWatcher(ctx)
	if err != nil {
		m.watchError = err.Error()
	}
	final, runErr := tea.NewProgram(m, tea.WithContext(ctx)).Run()
	err = runErr
	if last, ok := final.(model); ok {
		if saveErr := last.flushHistory(); saveErr != nil {
			return fmt.Errorf("saving activity history: %w", saveErr)
		}
	}
	if ctx.Err() != nil {
		return nil
	}
	return err
}

func (m model) Init() tea.Cmd {
	var age tea.Cmd
	if m.hasActivityAges() {
		age = func() tea.Msg { return ageMsg(time.Now()) }
	}
	return tea.Batch(m.scan(), m.tick(), m.waitFilesystem(), m.waitProgress(), age)
}
func (m model) waitProgress() tea.Cmd {
	if m.progressEvents == nil {
		return nil
	}
	return func() tea.Msg {
		select {
		case p := <-m.progressEvents:
			return progressMsg(p)
		case <-m.ctx.Done():
			return nil
		}
	}
}
func (m model) waitFilesystem() tea.Cmd {
	if m.watcher == nil {
		return nil
	}
	return func() tea.Msg {
		select {
		case n, ok := <-m.watcher.Events:
			return filesystemMsg{notice: n, open: ok}
		case <-m.ctx.Done():
			return filesystemMsg{}
		}
	}
}
func (m model) scan() tea.Cmd {
	return m.refresh(monitor.RefreshRequest{Full: true})
}

func (m model) refresh(request monitor.RefreshRequest) tea.Cmd {
	owned := maps.Clone(m.ownedRepositories)
	return func() tea.Msg {
		report := func(p monitor.Progress) {
			if m.progressEvents == nil {
				return
			}
			select {
			case m.progressEvents <- p:
			default:
				select {
				case <-m.progressEvents:
				default:
				}
				select {
				case m.progressEvents <- p:
				default:
				}
			}
		}
		identity := m.lastIdentity
		if !m.opts.Offline && m.identity != nil && (request.Full || request.Configuration || request.Identity || len(request.Repositories)+len(request.Discovery) > 0 || m.snapshot.Cached || m.snapshot.SchemaVersion == 0) {
			if request.Identity {
				m.identity.Invalidate()
			}
			report(monitor.Progress{Phase: "Verifying GitHub account"})
			identity = m.identity.Get(m.ctx)
		}
		result := monitor.RefreshIncremental(m.ctx, m.snapshot, request, m.opts.Paths, m.opts.Roots, m.opts.Workers, identity, report, owned)
		if m.ctx.Err() == nil && result.SaveInventory && result.Snapshot.Complete {
			result.Snapshot.Warnings = slices.DeleteFunc(result.Snapshot.Warnings, func(w string) bool { return strings.HasPrefix(w, "Inventory cache: ") })
			if err := monitor.SaveInventory("", m.opts.Paths, m.opts.Roots, result.Snapshot); err != nil {
				result.Snapshot.Warnings = append(result.Snapshot.Warnings, "Inventory cache: "+err.Error())
			}
		}
		return refreshMsg{result: result, identity: identity}
	}
}
func (m model) tick() tea.Cmd {
	if m.opts.Interval <= 0 {
		return nil
	}
	return tea.Tick(m.opts.Interval, func(time.Time) tea.Msg { return tickMsg{} })
}
func pulseTick() tea.Cmd {
	return tea.Tick(80*time.Millisecond, func(time.Time) tea.Msg { return pulseMsg{} })
}

func (m model) current() *monitor.Worktree {
	if m.worktree < 0 || m.worktree >= len(m.rows) {
		return nil
	}
	r := m.rows[m.worktree]
	return &m.snapshot.Repositories[r.repo].Worktrees[r.tree]
}

func (m model) inventoryOnly() bool {
	return m.current() != nil && m.snapshot.Repositories[m.rows[m.worktree].repo].InventoryOnly
}

func (m model) changes() []monitor.Change {
	if w := m.current(); w != nil && w.Status != nil {
		changes := make([]monitor.Change, 0, len(w.Status.Changes))
		for _, c := range w.Status.Changes {
			if m.matchesChange(c) {
				changes = append(changes, c)
			}
		}
		sort.SliceStable(changes, func(i, j int) bool {
			a, b := filepath.Dir(changes[i].Path), filepath.Dir(changes[j].Path)
			if a != b {
				return a < b
			}
			return changes[i].Path < changes[j].Path
		})
		return changes
	}
	return nil
}

func (m *model) loadDiff(resetPosition bool) tea.Cmd {
	m.pausedDiff = m.paused
	staged := m.staged
	m.reconcileStream(nil)
	if m.file < 0 || m.file >= len(m.stream) {
		return nil
	}
	m.cancelStreamLoad()
	m.stream = slices.Clone(m.stream)
	section := &m.stream[m.file]
	if section.key.staged != staged {
		*section = diffSection{key: section.key, change: section.change}
		section.key.staged = staged
	}
	section.manual = true
	section.dirty = true
	if resetPosition {
		m.horizontal = 0
		m.jumpToDiffFile(m.file)
	}
	m.syncDiffSelection()
	return m.scheduleStream()
}

func (m *model) pickFile() tea.Cmd {
	m.pendingDiffEnd = diffKey{}
	m.pausedDiff = m.paused
	m.reconcileStream(nil)
	m.jumpToDiffFile(m.file)
	m.syncDiffSelection()
	cmd := m.scheduleStream()
	if w := m.current(); w == nil || m.statsPath != w.Path || m.statsStaged != m.staged {
		stats := m.loadStats()
		return tea.Batch(cmd, stats)
	}
	return cmd
}

func (m model) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	if m.history {
		m.cacheHistoryRows()
	}
	next, cmd := m.update(message)
	updated := next.(model)
	cmd = tea.Batch(cmd, updated.reconcileHistoryPreview(message))
	if updated.paused && m.paused && m.scroll != updated.scroll {
		updated.pausedDiff = true
	}
	if len(m.stream) > 0 && m.streamPath == updated.streamPath && m.streamFilter == updated.streamFilter && m.file == updated.file && m.streamShape() != updated.streamShape() {
		updated.restoreDiffAnchor(m.diffAnchor())
	}
	updated.syncDiffSelection()
	cmd = tea.Batch(cmd, updated.scheduleStream())
	if !reflect.DeepEqual(updated.excludedWorktrees, m.excludedWorktrees) || !reflect.DeepEqual(updated.ownedRepositories, m.ownedRepositories) {
		updated.historyCache = nil
	}
	if updated.history {
		updated.cacheHistoryRows()
		rows := updated.historyRows()
		if m.history {
			before := m.historyRows()
			if m.historyIndex < len(before) && updated.historyIndex == m.historyIndex && updated.historyWindow() == m.historyWindow() {
				for i, row := range rows {
					if row.key() == before[m.historyIndex].key() {
						updated.historyIndex = i
						break
					}
				}
			}
		}
		updated.historyIndex = max(0, min(updated.historyIndex, len(rows)-1))
	}
	if updated.menu {
		updated.menuIndex = max(0, min(updated.menuIndex, len(updated.menuControls())-1))
	}
	if updated.statePath != "" && updated.drag == 0 && (!reflect.DeepEqual(updated.uiState(), m.uiState()) || m.drag != 0) {
		updated.stateError = ""
		if err := saveUIState(updated.statePath, updated.uiState()); err != nil {
			updated.stateError = "Saving UI settings: " + err.Error()
		}
	}
	cmd = tea.Batch(cmd, updated.scheduleAgeTick())
	cmd = updated.scheduleHistorySave(cmd)
	return updated, cmd
}

func (m model) update(message tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := message.(type) {
	case historyDiffMsg:
		m.acceptHistoryDiff(diffMsg(msg))
		return m, nil
	case tea.PasteMsg:
		if m.search {
			m.appendQuery(msg.String())
		}
		return m, nil
	case historySaveMsg:
		return m.beginHistorySave()
	case historySavedMsg:
		m.historySaving = false
		m.historySaved = msg.revision
		m.historyError = ""
		if msg.err != nil {
			m.historyError = "Activity history: " + msg.err.Error()
		}
		return m, nil
	case timedAgeMsg:
		if msg.generation != m.ageGeneration {
			return m, nil
		}
		return m.update(ageMsg(msg.at))
	case ageMsg:
		m.ageRunning = false
		m.ageDue = time.Time{}
		m.clock = time.Time(msg)
		m.pruneActivity()
		return m, nil
	case statsMsg:
		if msg.generation == m.statsGeneration {
			m.stats = msg.stats
			m.statsError = ""
			if msg.err != nil {
				m.statsError = msg.err.Error()
			}
		}
		return m, nil
	case tea.MouseMsg:
		switch msg.(type) {
		case tea.MouseWheelMsg, tea.MouseClickMsg:
			m.pendingDiffEnd = diffKey{}
		}
		cmd := m.handleMouse(msg)
		return m, cmd
	case pulseMsg:
		if !m.busy {
			m.pulseRunning = false
			return m, nil
		}
		m.pulse++
		return m, pulseTick()
	case progressMsg:
		if m.busy {
			m.progress = monitor.Progress(msg)
			if !m.pulseRunning {
				m.pulseRunning = true
				return m, tea.Batch(m.waitProgress(), pulseTick())
			}
		}
		return m, m.waitProgress()
	case filesystemMsg:
		if !msg.open {
			m.watchError = "Filesystem watcher stopped"
			return m, nil
		}
		if msg.notice.HealthChanged {
			m.watchError = msg.notice.Error
		}
		if !msg.notice.Refresh {
			return m, m.waitFilesystem()
		}
		paths := msg.notice.Paths
		if len(msg.notice.Request.Files) > 0 {
			paths = msg.notice.Request.Files
		}
		m.recordActivity(paths)
		var age tea.Cmd
		request := msg.notice.Request
		if request.Empty() {
			request.Full = true
		}
		if m.busy || m.paused {
			m.pendingRefresh = m.pendingRefresh.Merge(request)
			m.pending = true
			return m, tea.Batch(m.waitFilesystem(), age)
		}
		m.busy = true
		return m, tea.Batch(m.refresh(request), m.waitFilesystem(), age)
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.clampDiffScroll()
	case tickMsg:
		if m.opts.Interval <= 0 {
			return m, nil
		}
		cmds := []tea.Cmd{m.tick()}
		if !m.busy && !m.paused {
			m.busy = true
			cmds = append(cmds, m.scan())
		} else if m.busy && !m.paused {
			m.pending = true
			m.pendingRefresh = m.pendingRefresh.Merge(monitor.RefreshRequest{Full: true})
		}
		return m, tea.Batch(cmds...)
	case refreshMsg:
		m.lastIdentity = msg.identity
		return m.applySnapshot(msg.result)
	case snapshotMsg:
		return m.applySnapshot(monitor.RefreshResult{Snapshot: monitor.Snapshot(msg), Full: true, UpdateWatches: true})
	case diffMsg:
		if msg.generation != m.generation {
			return m, nil
		}
		if len(m.stream) > 0 {
			m.acceptStreamDiff(msg)
			break
		}
		m.diffBusy = false
		m.diff, m.diffError = msg.diff, ""
		m.prepared = msg.prepared
		m.diffKey = msg.key
		if msg.err != nil {
			m.diffError = msg.err.Error()
		} else if !msg.diff.Truncated && !msg.diff.Binary && msg.prepared != nil {
			m.observeHunks(msg.key, msg.prepared)
		}
		m.scroll = min(m.scroll, max(0, len(m.renderRows())-1))
	case tea.KeyPressMsg:
		if key := msg.String(); key != "G" && key != "end" {
			m.pendingDiffEnd = diffKey{}
		}
		if m.menu {
			cmd := m.menuKey(msg)
			return m, cmd
		}
		if m.search {
			cmd := m.searchKey(msg)
			return m, cmd
		}
		if m.history {
			return m.historyKey(msg.String())
		}
		key := msg.String()
		if handled, cmd := m.polishKey(key); handled {
			return m, cmd
		}
		switch key {
		case "q", "ctrl+c":
			if m.cancelDiff != nil {
				m.cancelDiff()
			}
			return m, tea.Quit
		case "space":
			m.paused = !m.paused
			m.pausedDiff = false
			if m.paused {
				m.cancelStreamLoad()
				m.diffBusy = false
				if m.cancelStats != nil {
					m.cancelStats()
					m.cancelStats = nil
				}
				m.statsGeneration++
			} else if !m.busy {
				m.busy = true
				m.pending = false
				m.pendingRefresh = monitor.RefreshRequest{}
				return m, m.scan()
			} else {
				// The in-flight refresh may cover another worktree, and pausing
				// canceled previews. Reconcile after it finishes before going idle.
				m.pending = true
				m.pendingRefresh = m.pendingRefresh.Merge(monitor.RefreshRequest{Full: true})
			}
		case "H":
			m.history, m.historyMessage = true, ""
			m.help, m.branches, m.config, m.ownership, m.full = false, false, false, false, false
			m.clock = time.Now()
		case "m":
			m.menu, m.menuIndex = true, 0
		case "?":
			m.help = !m.help
			m.infoScroll = 0
		case "o", "a":
			if key == "a" {
				m.filter, m.linkedOnly, m.collapsed = "", false, nil
				m.scope = "all"
				m.focus = 0
				m.revealPane()
			} else {
				switch m.scope {
				case "owned":
					m.scope = "other"
				case "other":
					m.scope = "uncertain"
				case "uncertain":
					m.scope = "excluded"
				case "excluded":
					m.scope = "all"
				default:
					m.scope = "owned"
				}
			}
			m.scopeSelected = true
			m.savedScope = m.scope
			m.worktree, m.file, m.infoScroll = 0, 0, 0
			m.navManual, m.fileManual = false, false
			m.rebuildRows()
			cmd := m.pickFile()
			return m, cmd
		case "esc":
			m.revealPane()
		case "left", "h", "right", "l":
			if key == "left" || key == "h" {
				m.focus = max(0, m.focus-1)
			} else {
				m.focus = min(2, m.focus+1)
			}
			m.revealPane()
		case "tab":
			m.focus = (m.focus + 1) % 3
			m.revealPane()
		case "shift+tab":
			m.focus = (m.focus + 2) % 3
			m.revealPane()
		case "1":
			m.focus = 0
			m.revealPane()
		case "2":
			m.focus = 1
			m.revealPane()
		case "3", "enter":
			m.focus = 2
			m.revealPane()
		case "b":
			m.branches = !m.branches
			m.config, m.infoScroll = false, 0
			m.ownership, m.help = false, false
		case "c":
			m.config = !m.config
			m.branches, m.infoScroll = false, 0
			m.ownership, m.help = false, false
		case "i":
			m.ownership = !m.ownership
			m.branches, m.config, m.infoScroll = false, false, 0
			m.help = false
		case "f":
			m.full = !m.full
			m.focus = 2
			m.branches, m.config, m.help, m.ownership = false, false, false, false
			m.clampDiffScroll()
		case "L":
			m.stacked = !m.stacked
			m.revealPane()
		case "v":
			anchor := m.diffAnchor()
			m.split = !m.split
			if len(m.stream) > 0 {
				m.restoreDiffAnchor(anchor)
			} else {
				m.scroll = 0
			}
		case "s":
			m.staged = !m.staged
			cmd := m.loadDiff(true)
			stats := m.loadStats()
			return m, tea.Batch(cmd, stats)
		case "r":
			if !m.busy && !m.paused {
				m.busy = true
				return m, m.scan()
			} else if m.busy && !m.paused {
				m.pending = true
				m.pendingRefresh = m.pendingRefresh.Merge(monitor.RefreshRequest{Full: true})
			}
		case "shift+right":
			m.horizontal += 16
		case "shift+left":
			m.horizontal = max(0, m.horizontal-16)
		case "]":
			m.fileManual = false
			m.file = min(m.file+1, max(0, len(m.changes())-1))
			cmd := m.pickFile()
			return m, cmd
		case "[":
			m.fileManual = false
			m.file = max(0, m.file-1)
			cmd := m.pickFile()
			return m, cmd
		case "j", "down", "k", "up", "pgdown", "pgup", "g", "home", "G", "end":
			m.navManual, m.fileManual = false, false
			step := 1
			if key == "k" || key == "up" {
				step = -1
			}
			if key == "pgdown" {
				step = m.pageSize()
			}
			if key == "pgup" {
				step = -m.pageSize()
			}
			var ptr *int
			limit := 0
			if m.help || m.config || m.branches || m.ownership {
				ptr, limit = &m.infoScroll, len(m.infoLines())
			} else if m.focus == 0 {
				ptr, limit = &m.worktree, len(m.rows)
			} else if m.focus == 1 {
				ptr, limit = &m.file, len(m.changes())
			} else {
				ptr, limit = &m.scroll, m.diffRowCount()
			}
			before := *ptr
			if key == "g" || key == "home" {
				*ptr = 0
			} else if key == "G" || key == "end" {
				*ptr = max(0, limit-1)
				if ptr == &m.scroll && len(m.stream) > 0 {
					last := m.stream[len(m.stream)-1]
					if !last.ready || last.dirty {
						m.pendingDiffEnd = last.key
					}
				}
			} else if ptr == &m.scroll {
				m.scrollDiff(step)
			} else {
				*ptr = max(0, min(*ptr+step, limit-1))
			}
			if *ptr != before && m.focus < 2 && !m.help && !m.config && !m.branches && !m.ownership {
				if m.focus == 0 {
					m.file = 0
				}
				cmd := m.pickFile()
				return m, cmd
			}
		case "n", "p":
			direction := 1
			if key == "p" {
				direction = -1
			}
			m.jumpDiffHunk(direction)
		}
	}
	return m, nil
}

func (m *model) clampDiffScroll() {
	m.scroll = max(0, min(m.scroll, m.diffRowCount()-1))
}

func (m *model) revealPane() {
	m.history = false
	m.full, m.branches, m.config, m.help, m.ownership = false, false, false, false, false
	m.clampDiffScroll()
}

func (m model) bodyHeight() int {
	// The progress/selection row is always reserved so refreshing never moves
	// pane headings, changes viewport sizes, or shifts the selected rows.
	return max(1, m.height-8)
}

func (m model) paneHeights() (navigation, diff int) {
	navigation, diff = m.bodyHeight(), m.bodyHeight()
	if m.stacked && !m.full {
		// Reserve separate rows for the navigation borders and diff heading.
		available := diff - 2
		navigation = max(1, min(available-1, available*percent(m.navigationPercent, 34)/100))
		diff -= navigation + 2
	}
	return navigation, max(1, diff)
}

func (m model) pageSize() int {
	if m.help || m.config || m.branches || m.ownership {
		return m.bodyHeight()
	}
	navigation, diff := m.paneHeights()
	switch m.focus {
	case 0:
		return m.visiblePageEntries(0, navigation)
	case 1:
		return m.visiblePageEntries(1, navigation)
	default:
		rows, scroll := m.diffViewportRows(diff)
		_, pinned := diffViewport(rows, scroll, diff)
		return max(1, diff-len(pinned))
	}
}

func (m model) diffWidth() int {
	return m.geometry()[2].w
}
func (m model) renderRows() []diffRow {
	if len(m.stream) > 0 {
		return m.streamRows()
	}
	p := m.prepared
	if p == nil {
		p = prepareDiff(m.diff.Text, "")
	}
	rows := p.rows(m.split && m.diffWidth() >= 78, m.horizontal, !m.unfold)
	m.decorateHunks(rows, p)
	sizeDiffGutters(rows)
	return rows
}

func repoGroup(repo monitor.Repository) string {
	if repo.Ownership.Group == "owned" || repo.Ownership.Group == "other" {
		return repo.Ownership.Group
	}
	return "uncertain"
}
func (m model) scopeControls() []uiControl {
	counts := map[string]int{}
	for _, repo := range m.snapshot.Repositories {
		included := len(repo.Worktrees) == 0
		for _, w := range repo.Worktrees {
			if m.isExcluded(repo, w) {
				counts["excluded"]++
			} else {
				included = true
			}
		}
		if included {
			counts[m.repositoryGroup(repo)]++
		}
		counts["all"]++
	}
	parts := []uiControl{}
	for _, group := range []struct{ key, label string }{{"owned", "Yours"}, {"other", "Other"}, {"uncertain", "Uncertain"}, {"excluded", "Excluded"}, {"all", "All"}} {
		label := fmt.Sprintf("%s %d", group.label, counts[group.key])
		if m.scope == group.key || (m.scope == "" && group.key == "all") {
			label = selected + " " + label + " " + reset
		}
		parts = append(parts, uiControl{label, "scope:" + group.key})
	}
	return append(parts, uiControl{muted + "o list" + reset, "dashboard:o"}, uiControl{muted + "a reset" + reset, "dashboard:a"})
}
func (m model) scopeLine() string { return " " + controlText(m.scopeControls(), "  ") }

func (m model) infoTitle() string {
	if m.help {
		return "HELP · ↑↓ / PgUp / PgDown to scroll · Esc to return"
	}
	if m.config {
		return "GIT CONFIG · c to return · values follow Git precedence; later entries override earlier ones"
	}
	if m.ownership {
		return "OWNERSHIP EVIDENCE · i to return"
	}
	return "LOCAL BRANCHES · b to return"
}

func (m model) View() tea.View {
	if m.history {
		m.cacheHistoryRows()
	}
	if m.width < 60 || m.height < 12 {
		v := tea.NewView("Branchwatch needs a terminal at least 60 × 12.\nResize, or press q to quit.")
		v.AltScreen = true
		return v
	}
	var lines []string
	state := "LIVE"
	if m.busy {
		state = "SCANNING"
	}
	if !m.snapshot.Complete && !m.snapshot.ObservedAt.IsZero() {
		state = "PARTIAL"
	}
	if m.snapshot.Cached {
		state = "CACHED INVENTORY · VERIFYING"
	}
	if m.paused {
		state = "AUTO-REFRESH PAUSED"
	}
	stamp := "waiting for first snapshot"
	if !m.snapshot.ObservedAt.IsZero() {
		stamp = "observed " + m.snapshot.ObservedAt.Local().Format("15:04:05")
	}
	title := cyan + " BRANCHWATCH " + reset + state + muted + "  ·  " + stamp + "  ·  local Git" + reset
	lines = append(lines, fit(title, m.width-8)+cyan+" [Menu] "+reset)
	lines = append(lines, m.scopeLine())
	progress := ""
	if m.busy && !m.paused {
		progress = m.progressLine()
	} else if len(m.opts.Roots) > 0 {
		progress = muted + " Repositories under " + safe(strings.Join(m.opts.Roots, ", ")) + reset
	} else if len(m.opts.Paths) > 0 {
		progress = muted + " Selected repositories: " + safe(strings.Join(m.opts.Paths, ", ")) + reset
	}
	if !m.busy {
		progress = m.filterLine()
	}
	if m.history {
		progress = muted + " History follows the repository list above · 12 / 24 / 48 hours" + reset
	}
	lines = append(lines, progress)
	w := m.current()
	detail := "No worktrees found"
	if m.busy && m.snapshot.ObservedAt.IsZero() {
		detail = "Discovering repositories and worktrees…"
	} else if len(m.rows) == 0 {
		detail = "No worktrees in this list · press o to switch lists"
	}
	if w != nil {
		branch := w.Branch
		if w.Detached {
			branch = "detached " + short(w.Head)
		}
		r := m.snapshot.Repositories[m.rows[m.worktree].repo]
		detail = safe(repositoryName(r)) + " → " + worktreeKind(r, m.rows[m.worktree].tree) + " · " + shortPath(w.Path) + " · " + safe(branch)
		if w.Bare {
			detail = safe(repositoryName(r)) + " → bare repository · " + shortPath(w.Path)
		}
		if cs := m.changes(); m.file >= 0 && m.file < len(cs) {
			detail += " → " + safe(cs[m.file].Path)
		}
	}
	if m.history {
		detail = m.historyDetail()
	}
	lines = append(lines, " "+detail)
	if m.menu {
		lines = append(lines, m.menuLines()...)
	} else if m.history {
		lines = append(lines, m.historyLines()...)
	} else if m.help || m.branches || m.config || m.ownership {
		lines = append(lines, "", cyan+" "+m.infoTitle()+reset)
		info := m.infoLines()
		start := min(m.infoScroll, max(0, len(info)-1))
		lines = append(lines, info[start:]...)
	} else if m.search {
		lines = append(lines, m.searchLines()...)
	} else {
		lines = append(lines, m.dashboardLines()...)
	}
	footer := m.footer()
	if m.visibleDiffTruncated() {
		footer = " Preview truncated at 512 KiB · " + footer
	}
	errors := append([]string{}, m.snapshot.Warnings...)
	if m.historyError != "" {
		errors = append([]string{m.historyError}, errors...)
	}
	if m.stateError != "" {
		errors = append([]string{m.stateError}, errors...)
	}
	if m.watchError != "" {
		recovery := "; press r to refresh, or enable --interval"
		if m.opts.Interval > 0 {
			recovery = "; periodic reconciliation is active"
		}
		errors = append(errors, "Filesystem watcher: "+m.watchError+recovery)
	}
	for _, repo := range m.snapshot.Repositories {
		errors = append(errors, repo.Errors...)
	}
	if w != nil && w.Error != "" {
		errors = append(errors, w.Error)
	}
	visible, total := m.linkedCounts()
	status := fmt.Sprintf(" %d shown · linked worktrees %d/%d · %d repositories · filesystem events", len(m.rows), visible, total, len(m.snapshot.Repositories))
	if w != nil && m.focus != 0 {
		if changes := m.changes(); m.file >= 0 && m.file < len(changes) {
			if age := m.activityLabel(filepath.Join(w.Path, changes[m.file].Path)); age != "" {
				status += " · " + age
			}
		}
	}
	if m.statsError != "" {
		status = " Line counts: " + safe(m.statsError)
	}
	if m.opts.Interval > 0 {
		status += " + reconcile " + m.opts.Interval.String()
	}
	if w != nil && w.Locked {
		status += " · locked: " + safe(w.LockReason)
	}
	if len(errors) > 0 {
		status = red + " " + safe(errors[0]) + reset
	}
	for len(lines) < m.height-2 {
		lines = append(lines, "")
	}
	if len(lines) > m.height-2 {
		lines = lines[:m.height-2]
	}
	lines = append(lines, status, muted+footer+reset)
	for i := range lines {
		lines[i] = fit(lines[i], m.width)
	}
	v := tea.NewView(strings.Join(lines, "\n"))
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	return v
}

func (m model) title(s string, pane int) string {
	if m.focus == pane {
		return cyan + s + reset
	}
	return muted + s + reset
}

func (m model) infoLines() []string {
	if m.help {
		return []string{
			" Left/Right or h/l   Move between panes",
			" Tab / 1 / 2 / 3     Focus worktrees / files / diff",
			" Up / Down or k / j  Move selection or scroll",
			" /                   Fuzzy search all repos, branches, worktrees, changed files",
			" z                   Collapse / expand selected repository",
			" w                   Toggle linked worktrees only; keep other filters",
			" S                   Sort worktrees: updated / name / path (saved)",
			" x                   Exclude Yours worktree / restore excluded worktree",
			" y                   Mark uncertain repository Yours / undo manual choice",
			" t                   All / dirty / conflicts / staged / untracked",
			" a                   Reset every filter and expand repositories",
			" Ctrl+Left/Right     Resize focused navigation pane",
			" Ctrl+Up/Down        Resize navigation above diff",
			" 0                   Reset pane proportions",
			" Mouse               Select rows; click +/− to expand/collapse a repository",
			"                     Click tabs, filters, titles and footer controls",
			"                     Wheel to scroll; Shift+wheel scrolls diff horizontally",
			"                     Drag dividers; hold Shift for terminal text selection",
			" m / right-click     Open action menu (also the Menu button)",
			" e                   Expand / collapse unchanged diff context",
			" [ ]                 Previous / next file",
			" s                   Toggle unstaged / staged diff",
			" v                   Switch split / unified diff",
			" L (Shift+l)         Toggle columns / navigation above diff",
			" f                   Expand diff to full screen",
			" n p                 Next / previous hunk",
			" Shift+Left/Right     Scroll long lines horizontally",
			" PgUp/PgDown g G      Page / first / last row",
			" a                   Show and focus all discovered worktrees",
			" o                   Switch Yours / Other / Uncertain / Excluded / All",
			" i                   Inspect ownership evidence",
			" b                   Branch inventory",
			" c                   Git configuration and sources",
			" Space               Pause / resume automatic refresh",
			" r                   Refresh now",
			" ? / Esc             Toggle / close this help",
			" q                   Quit",
			"",
			" File glyphs: first column = index, second = worktree",
			" " + statusGlyph(".") + " unchanged   " + statusGlyph("?") + " untracked   " + statusGlyph("A") + " added   " + statusGlyph("M") + " modified",
			" " + statusGlyph("D") + " deleted     " + statusGlyph("R") + " renamed     " + statusGlyph("C") + " copied  " + statusGlyph("T") + " type changed",
			" " + statusGlyph("U") + " conflict    · Colored icon before name = file type",
			" ▌ selected",
			" Activity: ● cyan <10s · ◐ yellow <1m · ○ sienna 1–5m",
			"           ○ maroon 5–60m · brown 1–2h · dark blue 2–12h",
			"           Markers and dashboard ages disappear after 12 hours.",
			" H                   Activity history · 12 / 24 / 48 hours (saved window)",
			" History directories start collapsed; Enter / click expands, z toggles.",
			" History files: Enter / click opens a diff beside the list.",
			" Preview: h/l or Tab switches panes; [/] selects the history window.",
			"          j/k scrolls, s comparison, v layout, e context, n/p hunks.",
			"          Esc closes the preview; Esc again returns to the dashboard.",
			" Diff hunks: → added on right · ← removed from left · ↔ replaced",
			" Hunk dots/times track changed patch content since the previous view.",
			" First view establishes a baseline; arrows are indicators, not actions.",
			" Repository/directory markers include activity in their children.",
			" Based on observed file events and Git changes during this session.",
			" Startup inventory and old modification times do not count as activity.",
			" " + repoIcon + " repository · " + branchIcon + " branch (Nerd Font)",
			" Repository row = main worktree · " + worktreeIcon + " linked worktree",
			" Repository groups: − expanded    + collapsed",
			"",
			" Git is observed locally. Upstream comparisons use cached refs.",
		}
	}
	lines := []string{}
	if m.ownership {
		if m.current() == nil {
			return []string{" No repository selected"}
		}
		repo := m.snapshot.Repositories[m.rows[m.worktree].repo]
		lines = append(lines, " Repository: "+safe(repositoryName(repo)))
		if m.ownedRepositories[monitor.RepositoryID(repo)] {
			lines = append(lines, " Marked as Yours by you", " Use y in column 1 to return to automatic ownership", " Automatic assessment: "+repoGroup(repo))
		}
		if m.isExcluded(repo, *m.current()) {
			lines = append(lines, " Selected worktree is excluded · x restores it in column 1")
		}
		label := "Main worktree:"
		if len(repo.Worktrees) > 0 && repo.Worktrees[0].Bare {
			label = "Bare repository:"
		}
		lines = append(lines, m.repositoryPathLines(label, repositoryPath(repo))...)
		if w := m.current(); w.Path != repositoryPath(repo) {
			lines = append(lines, m.repositoryPathLines("Selected worktree:", w.Path)...)
		}
		lines = append(lines, "", " "+safe(repo.Ownership.Reason))
		for _, evidence := range repo.Ownership.Evidence {
			lines = append(lines, " • "+safe(evidence))
		}
		return lines
	}
	if m.config {
		if w := m.current(); w != nil {
			entries := w.Config
			if len(entries) == 0 {
				entries = m.snapshot.Repositories[m.rows[m.worktree].repo].Config
			}
			for _, entry := range entries {
				lines = append(lines, " "+safe(entry.Key)+" = "+safe(entry.Value), muted+"   "+safe(entry.Scope)+" · "+safe(entry.Origin)+reset)
			}
		}
		if len(lines) == 0 {
			lines = append(lines, " No configuration available for this worktree.")
		}
		return lines
	}
	for _, repo := range m.snapshot.Repositories {
		if !m.visible(repo) {
			continue
		}
		lines = append(lines, muted+" "+repoIcon+" "+safe(repositoryPath(repo))+reset)
		for _, b := range repo.Branches {
			marker := " "
			for _, w := range repo.Worktrees {
				if w.Branch == b.Name {
					marker = "●"
				}
			}
			tracking := b.Tracking
			if b.Upstream != "" {
				tracking = strings.TrimPrefix(b.Upstream, "refs/remotes/") + " " + tracking
			} else {
				tracking = "no upstream"
			}
			lines = append(lines, fmt.Sprintf(" %s %s %-28s %s  %s", marker, branchIcon, safe(b.Name), short(b.Head), safe(tracking)), muted+"       "+safe(b.Subject)+reset)
		}
	}
	return lines
}
func short(s string) string {
	if len(s) > 8 {
		return s[:8]
	}
	return s
}
func lineAt(lines []string, i int) string {
	if i >= 0 && i < len(lines) {
		return lines[i]
	}
	return ""
}

func (m model) applySnapshot(result monitor.RefreshResult) (tea.Model, tea.Cmd) {
	m.historyCache = nil
	if m.paused {
		m.busy = false
		m.pending = true
		return m, nil
	}
	path, file := "", ""
	if w := m.current(); w != nil {
		path = w.Path
	}
	if cs := m.changes(); m.file < len(cs) && m.file >= 0 {
		file = cs[m.file].Path
	}
	m.rememberCollapsedSelection()
	anchor := m.diffAnchor()
	m.recordSnapshotActivity(result.Snapshot)
	m.snapshot, m.busy = result.Snapshot, false
	m.clock = time.Now()
	m.pruneActivity()
	var age tea.Cmd
	if m.search {
		m.findResults()
	}
	if m.watcher != nil && result.UpdateWatches {
		m.watcher.UpdateResult(result, m.opts.Roots)
	}
	var rescan tea.Cmd
	if m.pending {
		m.pending, m.busy = false, true
		request := m.pendingRefresh
		if request.Empty() {
			request.Full = true
		}
		m.pendingRefresh = monitor.RefreshRequest{}
		rescan = m.refresh(request)
	}
	if !m.scopeSelected {
		m.scope = "all"
		for _, repo := range m.snapshot.Repositories {
			if m.repositoryGroup(repo) == "owned" {
				m.scope = "owned"
				break
			}
		}
		m.scopeSelected = true
	}
	m.rebuildRows()
	m.worktree = min(m.worktree, max(0, len(m.rows)-1))
	for i, r := range m.rows {
		if m.snapshot.Repositories[r.repo].Worktrees[r.tree].Path == path {
			m.worktree = i
			break
		}
	}
	m.file = min(m.file, max(0, len(m.changes())-1))
	for i, c := range m.changes() {
		if c.Path == file {
			m.file = i
			break
		}
	}
	changedTree := m.current() == nil || m.current().Path != path
	changed := changedTree
	nextFile := ""
	if cs := m.changes(); m.file < len(cs) {
		nextFile = cs[m.file].Path
	}
	changed = changed || nextFile != file
	if len(m.stream) > 0 && !changedTree {
		m.reconcileStream(&result)
		m.restoreDiffAnchor(anchor)
		m.syncDiffSelection()
		var stats tea.Cmd
		if result.Affects(path) {
			stats = m.loadStats()
		}
		return m, tea.Batch(m.scheduleStream(), stats, rescan, age)
	}
	if changed {
		generation := m.statsGeneration
		cmd := m.pickFile()
		var stats tea.Cmd
		if m.statsGeneration == generation {
			stats = m.loadStats()
		}
		return m, tea.Batch(cmd, stats, rescan, age)
	}
	var cmd, stats tea.Cmd
	if result.AffectsDiff(path, file) {
		cmd = m.loadDiff(false)
	}
	if result.Affects(path) {
		stats = m.loadStats()
	}
	return m, tea.Batch(cmd, stats, rescan, age)
}

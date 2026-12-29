package ui

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/abstractivemachines/perch/internal/monitor"
	"github.com/charmbracelet/x/ansi"
)

const historyRecordLimit = 8192

type activityRecord struct {
	RepoKey  string    `json:"repo_key"`
	RepoPath string    `json:"repo_path"`
	RepoName string    `json:"repo_name"`
	Group    string    `json:"group"`
	Worktree string    `json:"worktree,omitempty"`
	Branch   string    `json:"branch,omitempty"`
	TreeKind string    `json:"tree_kind,omitempty"`
	File     string    `json:"file,omitempty"`
	Action   string    `json:"action"`
	At       time.Time `json:"at"`
}

func (r activityRecord) key() string { return r.RepoKey + "\x00" + r.Worktree + "\x00" + r.File }
func (m model) historyWindow() int {
	switch m.historyHours {
	case 24, 48:
		return m.historyHours
	}
	return 12
}
func (m model) historyDuration() time.Duration { return time.Duration(m.historyWindow()) * time.Hour }

// historyCaptureLimit bounds the file records one observation adds. A status
// flood (a formatter run, an unignored build tree) would otherwise stall the
// UI and, sharing the newest timestamp, evict all older history from the
// record limit. The worktree row reports how many more changed paths were not
// recorded.
const historyCaptureLimit = 512

// Keep one latest observation per path. Repeated saves coalesce, and clean or
// removed paths stay discoverable without retaining their file contents.
func (m *model) captureHistory(touched map[string]bool, next, previous monitor.Snapshot) {
	if len(touched) == 0 {
		return
	}
	// Ancestor activity is for list badges, not additional file observations.
	ancestors := map[string]bool{}
	for path := range touched {
		for parent := filepath.Dir(path); parent != filepath.Dir(parent); parent = filepath.Dir(parent) {
			if !touched[parent] {
				break
			}
			ancestors[parent] = true
		}
	}
	// Each touched path belongs to its deepest containing worktree, so a linked
	// worktree nested in the main checkout records its files once, and the cost
	// grows with path depth rather than worktrees × touched paths.
	owner := func(snapshot monitor.Snapshot) func(string) string {
		trees := map[string]bool{}
		for _, repo := range snapshot.Repositories {
			if repo.InventoryOnly {
				continue
			}
			for _, w := range repo.Worktrees {
				if !w.Bare {
					trees[filepath.Clean(w.Path)] = true
				}
			}
		}
		return func(path string) string {
			for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
				if trees[dir] {
					return dir
				}
				if dir == filepath.Dir(dir) {
					return ""
				}
			}
		}
	}
	filesByTree := map[string]map[string]bool{}
	for _, snapshot := range []monitor.Snapshot{next, previous} {
		ownerOf := owner(snapshot)
		for path := range touched {
			if tree := ownerOf(path); tree != "" {
				if filesByTree[tree] == nil {
					filesByTree[tree] = map[string]bool{}
				}
				filesByTree[tree][path] = true
			}
		}
	}
	knownFiles := map[string]bool{}
	for _, snapshot := range []monitor.Snapshot{next, previous} {
		for _, repo := range snapshot.Repositories {
			for _, tree := range repo.Worktrees {
				if _, ok := filesByTree[filepath.Clean(tree.Path)]; !ok {
					continue
				}
				for _, change := range changesOf(tree) {
					knownFiles[filepath.Join(tree.Path, change.Path)] = true
				}
			}
		}
	}
	records := map[string]activityRecord{}
	summarized := map[string]bool{}
	budget := historyCaptureLimit
	capture := func(snapshot monitor.Snapshot, removed bool) {
		for _, repo := range snapshot.Repositories {
			if repo.InventoryOnly {
				continue
			}
			base := activityRecord{RepoKey: repoKey(repo), RepoPath: repositoryPath(repo), RepoName: repositoryName(repo), Group: m.repositoryGroup(repo), At: m.activityNow(), Action: "Git state changed"}
			put := func(r activityRecord) {
				if _, exists := records[r.key()]; !exists {
					records[r.key()] = r
				}
			}
			if touched[repoKey(repo)] {
				put(base)
			}
			for i, w := range repo.Worktrees {
				if w.Bare {
					continue
				}
				tree := base
				tree.Worktree, tree.Branch, tree.TreeKind = w.Path, w.Branch, worktreeKind(repo, i)
				if removed {
					tree.Action = "removed"
				} else if w.Missing {
					tree.Action = "missing"
				} else {
					tree.Action = "updated"
					if previous.SchemaVersion != 0 {
						existed := false
						for _, oldRepo := range previous.Repositories {
							for _, old := range oldRepo.Worktrees {
								existed = existed || old.Path == w.Path
							}
						}
						if !existed {
							tree.Action = "created"
						}
					}
				}
				if touched[w.Path] {
					put(tree)
				}
				paths := slices.Sorted(maps.Keys(filesByTree[filepath.Clean(w.Path)]))
				if len(paths) == 0 {
					continue
				}
				changes := map[string]monitor.Change{}
				for _, c := range changesOf(w) {
					changes[c.Path] = c
				}
				skipped := 0
				for _, path := range paths {
					rel, err := filepath.Rel(w.Path, path)
					if err != nil || !filepath.IsLocal(rel) || rel == "." || strings.Contains("/"+filepath.ToSlash(rel)+"/", "/.git/") {
						continue
					}
					if ancestors[path] && !knownFiles[path] {
						continue
					}
					record := tree
					record.File, record.Action = rel, "edited"
					if _, exists := records[record.key()]; exists {
						continue
					}
					if budget == 0 {
						// Count only paths Git reports as changed: checking the rest
						// (directories, vanished files) would cost the Lstat the
						// limit exists to avoid.
						if !removed && knownFiles[path] {
							skipped++
						}
						continue
					}
					info, statErr := os.Lstat(path)
					if statErr == nil && info.IsDir() {
						continue
					}
					if os.IsNotExist(statErr) && !knownFiles[path] {
						if _, known := m.historyRecords[record.key()]; !known {
							continue
						}
					}
					c, matched := changes[rel]
					if matched {
						switch {
						case strings.Contains(c.Index+c.Worktree, "D"):
							record.Action = "deleted"
						case c.Original != "":
							record.Action = "renamed"
						case c.Kind == "untracked" || strings.Contains(c.Index+c.Worktree, "A"):
							record.Action = "added"
						case strings.Contains(c.Index+c.Worktree, "U"):
							record.Action = "conflict"
						}
					}
					if os.IsNotExist(statErr) {
						record.Action = "deleted"
					}
					// A transition to clean should retain what was previously observed.
					if old, ok := m.historyRecords[record.key()]; ok && record.Action == "edited" && !matched && previous.SchemaVersion != 0 {
						record.Action = old.Action
					}
					records[record.key()] = record
					budget--
				}
				// Only the newer snapshot's pass counts skipped paths; the previous
				// snapshot sees the same paths again. The worktree keeps its own
				// action (updated, created, missing), with the count appended.
				if skipped > 0 && !summarized[tree.key()] {
					summarized[tree.key()] = true
					summary := tree
					summary.Action = fmt.Sprintf("%s · %d more changed paths not recorded", tree.Action, skipped)
					records[summary.key()] = summary
				}
			}
		}
	}
	capture(next, false)
	capture(previous, true)
	if len(records) == 0 {
		return
	}
	m.historyRecords = maps.Clone(m.historyRecords)
	if m.historyRecords == nil {
		m.historyRecords = map[string]activityRecord{}
	}
	for key, record := range records {
		m.historyRecords[key] = record
	}
	m.pruneHistory()
	m.historyRevision++
}
func changesOf(w monitor.Worktree) []monitor.Change {
	if w.Status == nil {
		return nil
	}
	return w.Status.Changes
}
func (m *model) pruneHistory() {
	now := m.activityNow()
	kept := make(map[string]activityRecord, len(m.historyRecords))
	for key, r := range m.historyRecords {
		if !r.At.IsZero() && !r.At.After(now) && now.Sub(r.At) < historyRetention {
			kept[key] = r
		}
	}
	if len(kept) > historyRecordLimit {
		keys := slices.Collect(maps.Keys(kept))
		slices.SortFunc(keys, func(a, b string) int {
			if c := kept[b].At.Compare(kept[a].At); c != 0 {
				return c
			}
			return strings.Compare(a, b)
		})
		for _, key := range keys[historyRecordLimit:] {
			delete(kept, key)
		}
	}
	m.historyRecords = kept
}

type historyRow struct {
	record    activityRecord
	directory string // Nonempty for directory summaries; "." is the worktree root.
	files     int
}

func historyDirectoryKey(r activityRecord, directory string) string {
	return "directory\x00" + r.RepoKey + "\x00" + r.Worktree + "\x00" + directory
}
func (r historyRow) key() string {
	if r.directory != "" {
		return historyDirectoryKey(r.record, r.directory)
	}
	return "record\x00" + r.record.key()
}

func (m model) historyAllowed(r activityRecord) bool {
	// Explicit discovery selections remain boundaries for saved observations.
	selected := len(m.opts.Paths)+len(m.opts.Roots) == 0
	for _, root := range m.opts.Roots {
		root, _ = filepath.Abs(root)
		selected = selected || activityWithin(root, r.RepoPath) || activityWithin(root, r.Worktree)
	}
	group := r.Group
	monitored, explicit := false, false
	excluded := false
	for _, repo := range m.snapshot.Repositories {
		if repoKey(repo) != r.RepoKey {
			continue
		}
		if repo.InventoryOnly {
			return false
		}
		monitored = true
		group = m.repositoryGroup(repo)
		selected = true // This live inventory already obeys the explicit discovery selection.
		if r.Worktree == "" && len(repo.Worktrees) > 0 {
			excluded = true
			for _, w := range repo.Worktrees {
				excluded = excluded && m.isExcluded(repo, w)
			}
		}
		for _, path := range m.opts.Paths {
			selected = selected || path == repo.Path || path == repo.CommonDir
			for _, w := range repo.Worktrees {
				selected = selected || path == w.Path
			}
		}
		for _, w := range repo.Worktrees {
			if w.Path == r.Worktree {
				excluded = m.isExcluded(repo, w)
			}
		}
	}
	for _, path := range m.opts.Paths {
		path, _ = filepath.Abs(path)
		explicit = explicit || path == r.RepoPath || path == r.Worktree || path == r.RepoKey
		selected = selected || explicit
	}
	if !selected || (group == "other" && !monitored && !explicit) {
		return false
	}
	if r.Worktree != "" {
		repo := monitor.Repository{CommonDir: r.RepoKey, Path: r.RepoPath}
		excluded = excluded || m.excludedWorktrees[monitor.WorktreeID(repo, monitor.Worktree{Path: r.Worktree})]
	}
	switch m.scope {
	case "excluded":
		return excluded
	case "", "all":
		return true
	default:
		return !excluded && group == m.scope
	}
}
func (m model) historyCurrent(r activityRecord) string {
	if m.snapshot.Cached || m.snapshot.SchemaVersion == 0 {
		return "not verified yet"
	}
	for _, repo := range m.snapshot.Repositories {
		if repoKey(repo) != r.RepoKey {
			continue
		}
		if r.Worktree == "" {
			return ""
		}
		for _, w := range repo.Worktrees {
			if w.Path != r.Worktree {
				continue
			}
			if r.File == "" {
				return "now " + w.State()
			}
			if w.Error != "" || w.Status == nil || w.Missing {
				return "current state unavailable"
			}
			for _, c := range w.Status.Changes {
				if c.Path == r.File {
					return "currently changed"
				}
			}
			return "now clean"
		}
		if !m.snapshot.Complete || len(repo.Errors) != 0 {
			return "current state unavailable"
		}
		return "worktree removed"
	}
	if m.snapshot.Complete {
		return "no longer discovered"
	}
	return "current state unavailable"
}

type historyViewCache struct {
	rows         []historyRow
	files, trees int
	revision     uint64
	count, hours int
	scope        string
	expires      time.Time
}

func (m model) validHistoryCache() bool {
	c := m.historyCache
	return c != nil && c.revision == m.historyRevision && c.count == len(m.historyRecords) && c.hours == m.historyWindow() && c.scope == m.scope && m.activityNow().Before(c.expires)
}
func (m *model) cacheHistoryRows() {
	if m.validHistoryCache() {
		return
	}
	m.historyCache = m.buildHistoryView()
}
func minTime(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}
func (m model) historyRows() []historyRow {
	if m.validHistoryCache() {
		return m.historyCache.rows
	}
	return m.buildHistoryRows()
}

// Compare observations by recency with a stable path-based tie-break. A file
// keeps its worktree identity even when its rows interleave with other worktrees.
func compareHistoryRecords(a, b activityRecord) int {
	if c := b.At.Compare(a.At); c != 0 {
		return c
	}
	if c := strings.Compare(a.RepoKey, b.RepoKey); c != 0 {
		return c
	}
	if c := strings.Compare(a.Worktree, b.Worktree); c != 0 {
		return c
	}
	return strings.Compare(a.File, b.File)
}
func (m model) buildHistoryRows() []historyRow {
	return m.buildHistoryView().rows
}

func (m model) buildHistoryView() *historyViewCache {
	// Summaries use their newest observation. Directory identities include the
	// worktree so matching relative paths never combine unrelated file activity.
	repos := map[string]activityRecord{}
	activity := map[string][]historyRow{}
	directories := map[string][]activityRecord{}
	trees := map[string]bool{}
	now, window := m.activityNow(), m.historyDuration()
	view := &historyViewCache{revision: m.historyRevision, count: len(m.historyRecords), hours: m.historyWindow(), scope: m.scope, expires: now.Add(window)}
	for _, r := range m.historyRecords {
		if elapsedAge(now, r.At, window) == "" || !m.historyAllowed(r) {
			continue
		}
		if old, ok := repos[r.RepoKey]; !ok || compareHistoryRecords(r, old) < 0 {
			repos[r.RepoKey] = r
		}
		// Counts and expiry include hidden files, not only the displayed rows.
		view.expires = minTime(view.expires, r.At.Add(window))
		if r.Worktree != "" {
			trees[r.Worktree] = true
			if r.File != "" {
				key := historyDirectoryKey(r, filepath.Dir(r.File))
				directories[key] = append(directories[key], r)
				view.files++
			} else {
				activity[r.RepoKey] = append(activity[r.RepoKey], historyRow{record: r})
			}
		}
	}
	view.trees = len(trees)
	for _, files := range directories {
		slices.SortFunc(files, compareHistoryRecords)
		latest := files[0]
		directory := filepath.Dir(latest.File)
		latest.File = ""
		activity[latest.RepoKey] = append(activity[latest.RepoKey], historyRow{record: latest, directory: directory, files: len(files)})
	}
	groups := slices.Collect(maps.Values(repos))
	slices.SortFunc(groups, compareHistoryRecords)
	rows := make([]historyRow, 0, len(m.historyRecords)+len(groups))
	for _, latest := range groups {
		header := latest
		header.Worktree, header.File, header.Branch, header.TreeKind = "", "", "", ""
		rows = append(rows, historyRow{record: header})
		entries := activity[latest.RepoKey]
		slices.SortFunc(entries, func(a, b historyRow) int {
			if c := compareHistoryRecords(a.record, b.record); c != 0 {
				return c
			}
			return strings.Compare(a.directory, b.directory)
		})
		for _, entry := range entries {
			rows = append(rows, entry)
			if entry.directory != "" && m.historyExpanded[entry.key()] {
				for _, file := range directories[entry.key()] {
					rows = append(rows, historyRow{record: file})
				}
			}
		}
	}
	view.rows = rows
	return view
}

// Format visible rows only; navigation and grouping need record metadata.
func historyWorktreeContext(r activityRecord) string {
	name := r.Branch
	if name == "" {
		name = shortPath(r.Worktree)
	}
	context := branchIcon + " " + safe(name)
	if r.Branch == "" {
		context = worktreeIcon + " " + safe(name)
	}
	if r.TreeKind != "" {
		context = "[" + safe(r.TreeKind) + "] " + context
	}
	return context
}
func (m model) historyRowText(r activityRecord) string {
	if r.Worktree == "" {
		return bold + cyan + repoIcon + " " + safe(r.RepoName) + reset + muted + " · " + shortPath(r.RepoPath) + reset
	}
	context := historyWorktreeContext(r)
	if r.File != "" {
		return "      " + fileTypeIcon(r.File).glyph + " " + safe(filepath.Base(r.File)) + " · " + safe(r.Action) + " · " + m.historyCurrent(r)
	}
	return "  " + worktreeIcon + " " + context + " · " + safe(r.Action) + " · " + m.historyCurrent(r)
}
func (m model) historyEntryText(row historyRow) string {
	if row.directory == "" {
		return m.historyRowText(row.record)
	}
	marker := "+"
	if m.historyExpanded[row.key()] {
		marker = "−"
	}
	count := fmt.Sprintf("%d files", row.files)
	if row.files == 1 {
		count = "1 file"
	}
	return "  " + marker + " " + folderIcon + " " + safe(filepath.ToSlash(row.directory)) + "/" + muted + " · " + historyWorktreeContext(row.record) + " · " + count + reset
}
func (m model) historyControls() []uiControl {
	parts := []uiControl{{"HISTORY", ""}}
	for _, hours := range []int{12, 24, 48} {
		label := fmt.Sprintf("%dh", hours)
		if hours == m.historyWindow() {
			label = listSelected + " " + label + " " + reset
		}
		parts = append(parts, uiControl{label, fmt.Sprintf("history:%d", hours)})
	}
	return append(parts, uiControl{muted + "repo ↓ / activity ↓" + reset, ""})
}
func (m model) historyDetail() string {
	if m.historyMessage != "" {
		return m.historyMessage
	}
	m.cacheHistoryRows()
	return fmt.Sprintf("Last %d hours · %d files · %d worktrees · observed activity", m.historyWindow(), m.historyCache.files, m.historyCache.trees)
}
func (m model) historyStart() int { return max(0, m.historyIndex-max(1, m.historyGeometry()[0].h)+1) }
func (m model) historyLines() []string {
	lines := []string{" " + controlText(m.historyControls(), " · ")}
	if m.historyPreview.record.File != "" {
		return append(lines, m.historyPreviewLines()...)
	}
	return append(lines, m.historyListLines(m.width, m.bodyHeight())...)
}
func (m model) historyListLines(width, height int) []string {
	var lines []string
	rows := m.historyRows()
	if len(rows) == 0 {
		return append(lines, muted+" No observed activity in this window. History builds as changes happen."+reset)
	}
	for i := m.historyStart(); i < len(rows) && len(lines) < height; i++ {
		row := rows[i]
		age := elapsedAge(m.activityNow(), row.record.At, m.historyDuration())
		if m.narrow() {
			age = m.fitAge(age)
		} else if (row.record.Worktree == "" || row.directory != "") && m.historyPreview.record.File == "" {
			age = "updated " + age
		}
		available := max(0, width-listGutterWidth-ansi.StringWidth(age)-4)
		text := fit(m.historyEntryText(row), available) + " · " + age
		if width < 40 && !m.narrow() {
			text = fit(m.historyEntryText(row), width-listGutterWidth)
		}
		if i == m.historyIndex {
			text = ansi.Strip(text)
		}
		lines = append(lines, m.listRow(text, row.record.At, i == m.historyIndex, 0, width))
	}
	return lines
}
func (m *model) setHistoryWindow(hours int) {
	if hours != 12 && hours != 24 && hours != 48 {
		return
	}
	m.historyHours, m.historyIndex, m.historyMessage = hours, 0, ""
	m.advanceClock(wallNow())
}
func (m model) historyKey(key string) (tea.Model, tea.Cmd) {
	if handled, cmd := m.historyPreviewKey(key); handled {
		return m, cmd
	}
	switch key {
	case "esc", "H":
		m.history = false
		m.historyMessage = ""
	case "q", "ctrl+c":
		return m, tea.Quit
	case "m":
		m.menu, m.menuIndex = true, 0
	case "?":
		m.history = false
		m.help = true
		m.infoScroll = 0
	case "tab", "right", "l", "shift+tab", "left", "h":
		hours := []int{12, 24, 48}
		index := slices.Index(hours, m.historyWindow())
		direction := 1
		if key == "shift+tab" || key == "left" || key == "h" {
			direction = 2
		}
		m.setHistoryWindow(hours[(index+direction)%3])
	case "up", "k", "down", "j", "pgup", "pgdown", "g", "home", "G", "end":
		delta := 1
		if key == "up" || key == "k" {
			delta = -1
		}
		if key == "pgup" {
			delta = -m.historyGeometry()[0].h
		}
		if key == "pgdown" {
			delta = m.historyGeometry()[0].h
		}
		if key == "g" || key == "home" {
			m.historyIndex = 0
		} else if key == "G" || key == "end" {
			m.historyIndex = max(0, len(m.historyRows())-1)
		} else {
			m.historyIndex = max(0, min(m.historyIndex+delta, len(m.historyRows())-1))
		}
		m.historyMessage = ""
	case "enter":
		cmd := m.openHistoryRow()
		return m, cmd
	case "z":
		m.toggleHistoryDirectory()
	case "o":
		// The same cycle as the dashboard: explicitly selected Other
		// repositories are monitored and have history of their own.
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
		m.savedScope, m.scopeSelected, m.historyIndex = m.scope, true, 0
		m.rebuildRows()
		m.worktree = max(0, min(m.worktree, len(m.rows)-1))
		m.file = 0
		cmd := m.pickFile()
		return m, cmd
	}
	return m, nil
}

func (m *model) toggleHistoryDirectory() {
	rows := m.historyRows()
	if m.historyIndex < 0 || m.historyIndex >= len(rows) {
		return
	}
	row := rows[m.historyIndex]
	if row.directory == "" {
		if row.record.File == "" {
			return
		}
		row.directory = filepath.Dir(row.record.File)
	}
	key := row.key()
	m.historyExpanded = maps.Clone(m.historyExpanded)
	if m.historyExpanded == nil {
		m.historyExpanded = map[string]bool{}
	}
	if m.historyExpanded[key] {
		delete(m.historyExpanded, key)
	} else {
		m.historyExpanded[key] = true
	}
	// Keep focus on the summary when its children disappear.
	for i, candidate := range rows {
		if candidate.key() == key {
			m.historyIndex = i
			break
		}
	}
	m.historyMessage = ""
	m.historyCache = nil
}

func (m *model) openHistoryRow() tea.Cmd {
	rows := m.historyRows()
	if m.historyIndex < 0 || m.historyIndex >= len(rows) {
		return nil
	}
	row := rows[m.historyIndex]
	if row.directory != "" {
		m.toggleHistoryDirectory()
		return nil
	}
	r := row.record
	if r.File != "" {
		m.historyPreview = historyDiffPreview{record: r, focused: true}
		m.historyMessage = ""
		return m.loadHistoryDiff()
	}
	if m.snapshot.Cached {
		m.historyMessage = "Live state is still loading."
		return nil
	}
	for ri, repo := range m.snapshot.Repositories {
		if repoKey(repo) != r.RepoKey {
			continue
		}
		for wi, w := range repo.Worktrees {
			if r.Worktree != "" && w.Path != r.Worktree {
				continue
			}
			if w.Missing || w.Error != "" {
				break
			}
			return m.openResult(searchResult{repo: ri, tree: wi, path: r.File})
		}
	}
	m.historyMessage = "This worktree is no longer available; its observed activity is retained."
	return nil
}

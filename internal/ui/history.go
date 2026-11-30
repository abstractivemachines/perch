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
	"github.com/abstractivemachines/branchwatch/internal/monitor"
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

// Keep one latest observation per path. Repeated saves coalesce, and clean or
// removed paths stay discoverable without retaining their file contents.
func (m *model) captureHistory(touched map[string]bool, next, previous monitor.Snapshot) {
	if len(touched) == 0 {
		return
	}
	records := map[string]activityRecord{}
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
				for path := range touched {
					rel, err := filepath.Rel(w.Path, path)
					if err != nil || !filepath.IsLocal(rel) || rel == "." || strings.Contains("/"+filepath.ToSlash(rel)+"/", "/.git/") {
						continue
					}
					if info, err := os.Lstat(path); err == nil && info.IsDir() {
						continue
					}
					record := tree
					record.File, record.Action = rel, "edited"
					matched := false
					for _, c := range changesOf(w) {
						if c.Path != rel {
							continue
						}
						matched = true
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
					if _, err := os.Lstat(path); os.IsNotExist(err) {
						record.Action = "deleted"
					}
					// A transition to clean should retain what was previously observed.
					if old, ok := m.historyRecords[record.key()]; ok && record.Action == "edited" && !matched && previous.SchemaVersion != 0 {
						record.Action = old.Action
					}
					put(record)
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
	record activityRecord
	text   string
}

func (m model) historyAllowed(r activityRecord) bool {
	// Explicit discovery selections remain boundaries for saved observations.
	selected := len(m.opts.Paths)+len(m.opts.Roots) == 0
	for _, root := range m.opts.Roots {
		root, _ = filepath.Abs(root)
		selected = selected || activityWithin(root, r.RepoPath) || activityWithin(root, r.Worktree)
	}
	group := r.Group
	excluded := false
	for _, repo := range m.snapshot.Repositories {
		if repoKey(repo) != r.RepoKey {
			continue
		}
		if repo.InventoryOnly {
			return false
		}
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
		selected = selected || path == r.RepoPath || path == r.Worktree || path == r.RepoKey
	}
	if !selected || group == "other" {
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
		return "worktree removed"
	}
	if m.snapshot.Complete {
		return "no longer discovered"
	}
	return "current state unavailable"
}
func (m model) historyRows() []historyRow {
	// Build groups from matching records so clean/removed worktrees survive live filters.
	records := map[string]activityRecord{}
	for key, r := range m.historyRecords {
		if elapsedAge(m.activityNow(), r.At, m.historyDuration()) != "" && m.historyAllowed(r) {
			records[key] = r
		}
	}
	repos := map[string]activityRecord{}
	trees := map[string]map[string]activityRecord{}
	files := map[string][]activityRecord{}
	for _, r := range records {
		if old, ok := repos[r.RepoKey]; !ok || r.At.After(old.At) {
			parent := r
			parent.Worktree, parent.File = "", ""
			repos[r.RepoKey] = parent
		}
		if r.Worktree == "" {
			continue
		}
		if trees[r.RepoKey] == nil {
			trees[r.RepoKey] = map[string]activityRecord{}
		}
		if old, ok := trees[r.RepoKey][r.Worktree]; !ok || r.At.After(old.At) {
			parent := r
			parent.File = ""
			trees[r.RepoKey][r.Worktree] = parent
		}
		if r.File != "" {
			files[r.RepoKey+"\x00"+r.Worktree] = append(files[r.RepoKey+"\x00"+r.Worktree], r)
		}
	}
	sorted := func(records []activityRecord) {
		slices.SortFunc(records, func(a, b activityRecord) int {
			if c := b.At.Compare(a.At); c != 0 {
				return c
			}
			return strings.Compare(a.key(), b.key())
		})
	}
	repoRows := slices.Collect(maps.Values(repos))
	sorted(repoRows)
	var rows []historyRow
	for _, repo := range repoRows {
		rows = append(rows, historyRow{repo, repoIcon + " " + safe(repo.RepoName) + " · " + shortPath(repo.RepoPath)})
		treeRows := slices.Collect(maps.Values(trees[repo.RepoKey]))
		sorted(treeRows)
		for _, tree := range treeRows {
			name := tree.Branch
			if name == "" {
				name = filepath.Base(tree.Worktree)
			}
			rows = append(rows, historyRow{tree, "  " + worktreeIcon + " " + safe(name) + " · " + safe(tree.Action) + " · " + m.historyCurrent(tree)})
			fileRows := files[tree.RepoKey+"\x00"+tree.Worktree]
			sorted(fileRows)
			for _, file := range fileRows {
				rows = append(rows, historyRow{file, "    " + fileTypeIcon(file.File).glyph + " " + safe(file.File) + " · " + safe(file.Action) + " · " + m.historyCurrent(file)})
			}
		}
	}
	return rows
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
	return parts
}
func (m model) historyDetail() string {
	if m.historyMessage != "" {
		return m.historyMessage
	}
	files, trees := map[string]bool{}, map[string]bool{}
	for _, row := range m.historyRows() {
		if row.record.File != "" {
			files[row.record.key()] = true
		}
		if row.record.Worktree != "" {
			trees[row.record.Worktree] = true
		}
	}
	return fmt.Sprintf("Last %d hours · %d files · %d worktrees · observed activity", m.historyWindow(), len(files), len(trees))
}
func (m model) historyStart() int { return max(0, m.historyIndex-max(1, m.bodyHeight())+1) }
func (m model) historyLines() []string {
	lines := []string{" " + controlText(m.historyControls(), " · ")}
	rows := m.historyRows()
	if len(rows) == 0 {
		return append(lines, muted+" No observed activity in this window. History builds as changes happen."+reset)
	}
	for i := m.historyStart(); i < len(rows) && len(lines) <= m.bodyHeight(); i++ {
		row := rows[i]
		age := elapsedAge(m.activityNow(), row.record.At, m.historyDuration())
		available := max(0, m.width-listGutterWidth-ansi.StringWidth(age)-4)
		text := fit(row.text, available) + " · " + age
		lines = append(lines, m.listRow(text, row.record.At, i == m.historyIndex, 0, m.width))
	}
	return lines
}
func (m *model) setHistoryWindow(hours int) {
	if hours != 12 && hours != 24 && hours != 48 {
		return
	}
	m.historyHours, m.historyIndex, m.historyMessage = hours, 0, ""
	m.clock = time.Now()
}
func (m model) historyKey(key string) (tea.Model, tea.Cmd) {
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
			delta = -m.bodyHeight()
		}
		if key == "pgdown" {
			delta = m.bodyHeight()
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
	case "o":
		switch m.scope {
		case "owned":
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
func (m *model) openHistoryRow() tea.Cmd {
	rows := m.historyRows()
	if m.historyIndex < 0 || m.historyIndex >= len(rows) {
		return nil
	}
	r := rows[m.historyIndex].record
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
			if r.File != "" {
				found := false
				for _, c := range changesOf(w) {
					found = found || c.Path == r.File
				}
				if !found {
					m.historyMessage = "No current diff for this file. History records activity, not saved file contents."
					return nil
				}
			}
			return m.openResult(searchResult{repo: ri, tree: wi, path: r.File})
		}
	}
	m.historyMessage = "This worktree is no longer available; its observed activity is retained."
	return nil
}

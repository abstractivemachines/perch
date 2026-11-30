package ui

import (
	"fmt"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/abstractivemachines/branchwatch/internal/monitor"
)

const activityWindow = 5 * time.Minute
const activityLimit = 4096

type ageMsg time.Time

func ageTick() tea.Cmd { return tea.Tick(time.Second, func(t time.Time) tea.Msg { return ageMsg(t) }) }

func (m model) activityNow() time.Time {
	if !m.clock.IsZero() {
		return m.clock
	}
	return time.Now()
}

func activityWithin(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && filepath.IsLocal(rel)
}

// Directory entries are aggregates of their descendants, including deleted
// paths. The activity gutter never needs another filesystem walk or Git query.
func addActivityPath(paths map[string]bool, root, path string) {
	root, path = filepath.Clean(root), filepath.Clean(path)
	if !activityWithin(root, path) {
		return
	}
	for {
		paths[path] = true
		if path == root {
			return
		}
		path = filepath.Dir(path)
	}
}

func (m *model) recordActivity(paths []string) {
	if m.paused || m.snapshot.Cached || len(paths) == 0 {
		return
	}
	type scope struct{ path, real string }
	var scopes []scope
	var metadata []string
	for _, repo := range m.snapshot.Repositories {
		if repo.CommonDir != "" {
			metadata = append(metadata, repo.CommonDir)
			if real, err := filepath.EvalSymlinks(repo.CommonDir); err == nil {
				metadata = append(metadata, real)
			}
		}
		if repo.InventoryOnly {
			continue
		}
		for _, w := range repo.Worktrees {
			if w.Bare || w.Missing {
				continue
			}
			real, err := filepath.EvalSymlinks(w.Path)
			if err != nil {
				real = w.Path
			}
			scopes = append(scopes, scope{w.Path, real})
		}
	}
	touched := map[string]bool{}
	for _, path := range paths {
		isMetadata := false
		for _, root := range metadata {
			isMetadata = isMetadata || activityWithin(root, path)
		}
		if isMetadata {
			continue
		}
		for _, w := range scopes {
			rel, err := filepath.Rel(w.path, path)
			if err != nil || !filepath.IsLocal(rel) {
				rel, err = filepath.Rel(w.real, path)
			}
			if err != nil || !filepath.IsLocal(rel) {
				continue
			}
			gitPath := "/" + filepath.ToSlash(rel) + "/"
			if strings.Contains(gitPath, "/.git/") {
				continue
			}
			addActivityPath(touched, w.path, filepath.Join(w.path, rel))
		}
	}
	m.mergeActivity(touched)
}

// A live baseline distinguishes newly observed Git changes from the initial
// inventory. Raw .git writes (locks, bookkeeping) never light every checkout.
func (m *model) recordSnapshotActivity(next monitor.Snapshot) {
	previous := m.snapshot
	if m.paused || previous.Cached || next.Cached || previous.SchemaVersion == 0 {
		return
	}
	oldRepos := map[string]monitor.Repository{}
	for _, repo := range previous.Repositories {
		oldRepos[repoKey(repo)] = repo
	}
	touched := map[string]bool{}
	for _, repo := range next.Repositories {
		if repo.InventoryOnly || repo.CommonDir == "" || len(repo.Errors) != 0 {
			continue
		}
		oldRepo, existed := oldRepos[repoKey(repo)]
		if existed && !oldRepo.InventoryOnly && (!slices.Equal(oldRepo.Branches, repo.Branches) || !reflect.DeepEqual(oldRepo.Config, repo.Config)) {
			touched[repoKey(repo)] = true
		}
		oldTrees := map[string]monitor.Worktree{}
		for _, w := range oldRepo.Worktrees {
			oldTrees[w.Path] = w
		}
		for _, w := range repo.Worktrees {
			old, known := oldTrees[w.Path]
			delete(oldTrees, w.Path)
			if !known {
				touched[w.Path] = true
				continue
			}
			if oldRepo.InventoryOnly || old.Error != "" || w.Error != "" {
				continue
			}
			if old.Head != w.Head || old.Branch != w.Branch || old.Detached != w.Detached || old.Operation != w.Operation || old.Locked != w.Locked || old.Missing != w.Missing || !reflect.DeepEqual(old.Config, w.Config) {
				touched[w.Path] = true
			}
			if old.Status == nil || w.Status == nil {
				continue
			}
			before := map[string]monitor.Change{}
			for _, c := range old.Status.Changes {
				before[c.Path] = c
			}
			for _, c := range w.Status.Changes {
				if prior, ok := before[c.Path]; !ok || prior != c {
					addActivityPath(touched, w.Path, filepath.Join(w.Path, c.Path))
				}
				delete(before, c.Path)
			}
			for name := range before {
				addActivityPath(touched, w.Path, filepath.Join(w.Path, name))
			}
		}
		if existed && !oldRepo.InventoryOnly && len(oldTrees) > 0 {
			touched[repoKey(repo)] = true
		}
	}
	m.mergeActivity(touched)
}

func (m *model) mergeActivity(paths map[string]bool) {
	if len(paths) == 0 {
		return
	}
	m.clock = time.Now()
	m.activity = maps.Clone(m.activity)
	if m.activity == nil {
		m.activity = map[string]time.Time{}
	}
	for path := range paths {
		m.activity[path] = m.clock
	}
	m.pruneActivity()
}

func (m *model) pruneActivity() {
	now := m.activityNow()
	var expired []string
	for path, at := range m.activity {
		if now.Sub(at) >= 24*time.Hour {
			expired = append(expired, path)
		}
	}
	if len(expired) != 0 {
		m.activity = maps.Clone(m.activity)
		for _, path := range expired {
			delete(m.activity, path)
		}
	}
	if len(m.activity) <= activityLimit {
		return
	}
	// Keep recent entries and their worktree/repository summaries when a burst
	// exceeds the display budget. Existing entries can still be refreshed.
	roots := map[string]bool{}
	for _, repo := range m.snapshot.Repositories {
		roots[repoKey(repo)] = true
		for _, w := range repo.Worktrees {
			roots[w.Path] = true
		}
	}
	paths := slices.Collect(maps.Keys(m.activity))
	slices.SortFunc(paths, func(a, b string) int {
		if n := m.activity[b].Compare(m.activity[a]); n != 0 {
			return n
		}
		if roots[a] != roots[b] {
			if roots[a] {
				return -1
			}
			return 1
		}
		return strings.Compare(a, b)
	})
	m.activity = maps.Clone(m.activity)
	for _, path := range paths[activityLimit:] {
		delete(m.activity, path)
	}
}

func (m model) hasRecentActivity() bool {
	now := m.activityNow()
	for _, at := range m.activity {
		if now.Sub(at) < activityWindow {
			return true
		}
	}
	for _, history := range m.hunkHistory {
		for _, hunk := range history.hunks {
			if !hunk.at.IsZero() && now.Sub(hunk.at) < activityWindow {
				return true
			}
		}
	}
	return false
}

func (m model) activityGlyph(at time.Time) string {
	if at.IsZero() || m.snapshot.Cached {
		return " "
	}
	age := m.activityNow().Sub(at)
	switch {
	case age < 10*time.Second:
		return "●"
	case age < time.Minute:
		return "◐"
	case age < activityWindow:
		return "○"
	default:
		return " "
	}
}

func (m model) activityMarker(at time.Time, active bool, restore string) string {
	glyph := m.activityGlyph(at)
	if glyph == " " || active {
		return glyph
	}
	color := cyan
	if glyph == "◐" {
		color = iconYellow
	} else if glyph == "○" {
		color = muted
	}
	return color + glyph + restore
}

func (m model) repositoryActivity(repo monitor.Repository) time.Time {
	if repo.InventoryOnly || m.snapshot.Cached {
		return time.Time{}
	}
	latest := m.activity[repoKey(repo)]
	for i, w := range repo.Worktrees {
		if !m.worktreeVisible(repo, w) || !m.matchesWorktree(w) || m.linkedOnly && worktreeKind(repo, i) != "linked" {
			continue
		}
		if at := m.activity[w.Path]; at.After(latest) {
			latest = at
		}
	}
	return latest
}

func (m model) activityLabel(path string) string {
	return m.activityTimeLabel(m.activity[path])
}

func (m model) activityTimeLabel(at time.Time) string {
	if m.activityGlyph(at) == " " {
		return ""
	}
	seconds := max(0, int(m.activityNow().Sub(at).Seconds()))
	if seconds < 60 {
		return fmt.Sprintf("%ds ago", seconds)
	}
	return fmt.Sprintf("%dm ago", seconds/60)
}

package ui

import (
	"maps"
	"sort"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/abstractivemachines/perch/internal/monitor"
)

func (m model) sortMode() string {
	if m.sortBy == "" {
		return "updated"
	}
	return m.sortBy
}

func (m model) repositoryGroup(repo monitor.Repository) string {
	if m.ownedRepositories[monitor.RepositoryID(repo)] {
		return "owned"
	}
	return repoGroup(repo)
}

func (m model) isExcluded(repo monitor.Repository, w monitor.Worktree) bool {
	return m.excludedWorktrees[monitor.WorktreeID(repo, w)]
}

func (m model) worktreeVisible(repo monitor.Repository, w monitor.Worktree) bool {
	excluded := m.isExcluded(repo, w)
	switch m.scope {
	case "", "all":
		return true
	case "excluded":
		return excluded
	default:
		return !excluded && m.scope == m.repositoryGroup(repo)
	}
}

// shownByFilters applies the change filter and linked-only mode, which hide
// worktrees within whichever list is selected.
func (m model) shownByFilters(repo monitor.Repository, i int) bool {
	return (!m.linkedOnly || worktreeKind(repo, i) == "linked") && m.matchesWorktree(repo.Worktrees[i])
}

func (m model) visible(repo monitor.Repository) bool {
	for _, w := range repo.Worktrees {
		if m.worktreeVisible(repo, w) {
			return true
		}
	}
	return len(repo.Worktrees) == 0 && (m.scope == "" || m.scope == "all" || m.scope == m.repositoryGroup(repo))
}

func (m model) worktreeUpdated(w monitor.Worktree) time.Time {
	updated := w.UpdatedAt
	if t := m.activity[w.Path]; t.After(updated) {
		updated = t
	}
	return updated
}

func (m *model) rebuildRows() {
	type group struct {
		repo    int
		rows    []worktreeRow
		updated time.Time
	}
	var groups []group
	for ri, repo := range m.snapshot.Repositories {
		g := group{repo: ri, updated: m.activity[repoKey(repo)]}
		for wi, w := range repo.Worktrees {
			if !m.worktreeVisible(repo, w) || !m.shownByFilters(repo, wi) {
				continue
			}
			g.rows = append(g.rows, worktreeRow{ri, wi})
			if t := m.worktreeUpdated(w); t.After(g.updated) {
				g.updated = t
			}
		}
		if len(g.rows) == 0 {
			continue
		}
		sort.SliceStable(g.rows, func(i, j int) bool {
			// The main/bare checkout is the repository's selectable header.
			// Keep keyboard order aligned with that header and its linked children.
			aPrimary := worktreeKind(repo, g.rows[i].tree) != "linked"
			bPrimary := worktreeKind(repo, g.rows[j].tree) != "linked"
			if aPrimary != bPrimary {
				return aPrimary
			}
			a, b := repo.Worktrees[g.rows[i].tree], repo.Worktrees[g.rows[j].tree]
			switch m.sortMode() {
			case "name":
				if strings.ToLower(a.Branch) != strings.ToLower(b.Branch) {
					return strings.ToLower(a.Branch) < strings.ToLower(b.Branch)
				}
				return a.Path < b.Path
			case "path":
				return a.Path < b.Path
			default:
				return m.worktreeUpdated(a).After(m.worktreeUpdated(b))
			}
		})
		groups = append(groups, g)
	}
	sort.SliceStable(groups, func(i, j int) bool {
		a, b := m.snapshot.Repositories[groups[i].repo], m.snapshot.Repositories[groups[j].repo]
		switch m.sortMode() {
		case "name":
			if strings.ToLower(repositoryName(a)) != strings.ToLower(repositoryName(b)) {
				return strings.ToLower(repositoryName(a)) < strings.ToLower(repositoryName(b))
			}
			return repositoryPath(a) < repositoryPath(b)
		case "path":
			return repositoryPath(a) < repositoryPath(b)
		default:
			return groups[i].updated.After(groups[j].updated)
		}
	})
	m.rows = nil
	for _, g := range groups {
		rows := g.rows
		repo := m.snapshot.Repositories[g.repo]
		if m.collapsed[repoKey(repo)] {
			representative := rows[0]
			for _, row := range rows {
				if repo.Worktrees[row.tree].Path == m.collapsedSelection[repoKey(repo)] {
					representative = row
					break
				}
			}
			rows = []worktreeRow{representative}
		}
		m.rows = append(m.rows, rows...)
	}
}

func (m *model) cycleSort() {
	m.rememberCollapsedSelection()
	path := ""
	if w := m.current(); w != nil {
		path = w.Path
	}
	switch m.sortMode() {
	case "updated":
		m.sortBy = "name"
	case "name":
		m.sortBy = "path"
	default:
		m.sortBy = "updated"
	}
	m.rebuildRows()
	for i, row := range m.rows {
		if m.snapshot.Repositories[row.repo].Worktrees[row.tree].Path == path {
			m.worktree = i
			break
		}
	}
	m.navManual = false
}

func (m *model) rememberCollapsedSelection() {
	if w := m.current(); w != nil {
		key := repoKey(m.snapshot.Repositories[m.rows[m.worktree].repo])
		if m.collapsed[key] {
			if m.collapsedSelection == nil {
				m.collapsedSelection = map[string]string{}
			}
			m.collapsedSelection[key] = w.Path
		}
	}
}

func togglePreference(set map[string]bool, key string) map[string]bool {
	next := maps.Clone(set)
	if next == nil {
		next = map[string]bool{}
	}
	if next[key] {
		delete(next, key)
	} else {
		next[key] = true
	}
	return next
}

func (m *model) toggleExcluded() tea.Cmd {
	w := m.current()
	if w == nil || m.focus != 0 {
		return nil
	}
	repo := m.snapshot.Repositories[m.rows[m.worktree].repo]
	if m.collapsed[repoKey(repo)] || (!m.isExcluded(repo, *w) && m.repositoryGroup(repo) != "owned") {
		return nil
	}
	m.excludedWorktrees = togglePreference(m.excludedWorktrees, monitor.WorktreeID(repo, *w))
	return m.refilter()
}

func (m *model) toggleOwned() tea.Cmd {
	if m.current() == nil || m.focus != 0 {
		return nil
	}
	repo := m.snapshot.Repositories[m.rows[m.worktree].repo]
	id := monitor.RepositoryID(repo)
	if !m.ownedRepositories[id] && repoGroup(repo) != "uncertain" {
		return nil
	}
	m.ownedRepositories = togglePreference(m.ownedRepositories, id)
	cmd := m.refilter()
	request := monitor.RefreshRequest{Repositories: []string{repo.Path}, Rewatch: true}
	if m.busy || m.paused {
		m.pending = true
		m.pendingRefresh = m.pendingRefresh.Merge(request)
		return cmd
	}
	m.busy = true
	return tea.Batch(cmd, m.refresh(request))
}

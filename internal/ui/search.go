package ui

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"
)

type searchResult struct {
	repo, tree          int
	path, branch, label string
	score               int
}

// Subsequence matching rewards contiguous characters and word boundaries.
func fuzzy(query, text string) (int, bool) {
	q, t := []rune(strings.ToLower(query)), []rune(strings.ToLower(text))
	if len(q) == 0 {
		return 0, true
	}
	n, score, previous := 0, 0, -2
	for i, r := range t {
		if r == q[n] {
			score += 10
			if i == previous+1 {
				score += 12
			}
			if i == 0 || strings.ContainsRune("/._- ", t[i-1]) {
				score += 8
			}
			previous = i
			n++
			if n == len(q) {
				return score - i/8, true
			}
		}
	}
	return 0, false
}
func (m *model) findResults() {
	var results []searchResult
	add := func(r searchResult) {
		if score, ok := fuzzy(m.query, r.label); ok {
			r.score = score
			results = append(results, r)
		}
	}
	for ri, repo := range m.snapshot.Repositories {
		name := repositoryName(repo)
		if len(repo.Worktrees) > 0 {
			add(searchResult{repo: ri, tree: 0, label: "repository · " + name + " · " + repositoryPath(repo)})
		}
		for wi, w := range repo.Worktrees {
			add(searchResult{repo: ri, tree: wi, label: worktreeKind(repo, wi) + " worktree · " + name + " · " + w.Branch + " · " + w.Path})
			if w.Status != nil {
				for _, c := range w.Status.Changes {
					add(searchResult{repo: ri, tree: wi, path: c.Path, label: "file · " + name + " · " + w.Branch + " · " + c.Path})
				}
			}
		}
		for _, b := range repo.Branches {
			wi := -1
			for i, w := range repo.Worktrees {
				if w.Branch == b.Name {
					wi = i
					break
				}
			}
			add(searchResult{repo: ri, tree: wi, branch: b.Name, label: "branch · " + name + " · " + b.Name})
		}
	}
	sort.SliceStable(results, func(i, j int) bool { return results[i].score > results[j].score })
	if len(results) > 300 {
		results = results[:300]
	}
	m.searchResults = results
	m.searchIndex = max(0, min(m.searchIndex, len(results)-1))
}
func (m *model) searchKey(key tea.KeyPressMsg) tea.Cmd {
	switch key.String() {
	case "esc":
		m.search = false
	case "ctrl+c":
		return tea.Quit
	case "enter":
		return m.jumpResult()
	case "up", "ctrl+p":
		m.searchIndex = max(0, m.searchIndex-1)
	case "down", "ctrl+n":
		m.searchIndex = min(max(0, len(m.searchResults)-1), m.searchIndex+1)
	case "pgdown":
		m.searchIndex = min(max(0, len(m.searchResults)-1), m.searchIndex+m.bodyHeight())
	case "pgup":
		m.searchIndex = max(0, m.searchIndex-m.bodyHeight())
	case "backspace":
		r := []rune(m.query)
		if len(r) > 0 {
			m.query = string(r[:len(r)-1])
		}
		m.searchIndex = 0
		m.findResults()
	default:
		text := key.Text
		if text == "" && key.Mod == 0 && unicode.IsPrint(key.Code) {
			text = string(key.Code)
		}
		m.appendQuery(text)
	}
	return nil
}

func (m *model) appendQuery(text string) {
	query := []rune(m.query)
	for _, r := range text {
		if len(query) >= 128 {
			break
		}
		if unicode.IsPrint(r) {
			query = append(query, r)
		}
	}
	m.query = string(query)
	m.searchIndex = 0
	m.findResults()
}
func (m *model) jumpResult() tea.Cmd {
	if m.searchIndex < 0 || m.searchIndex >= len(m.searchResults) {
		return nil
	}
	r := m.searchResults[m.searchIndex]
	return m.openResult(r)
}

func (m *model) openResult(r searchResult) tea.Cmd {
	m.search = false
	m.revealPane()
	m.scope, m.savedScope, m.scopeSelected = "all", "all", true
	m.filter, m.linkedOnly = "", false
	delete(m.collapsed, repoKey(m.snapshot.Repositories[r.repo]))
	m.rebuildRows()
	m.worktree = 0
	for i, row := range m.rows {
		if row.repo == r.repo && (row.tree == r.tree || r.tree < 0) {
			m.worktree = i
			break
		}
	}
	m.file, m.focus = 0, 0
	m.navManual, m.fileManual = false, false
	if r.path != "" {
		m.focus = 1
		for i, c := range m.changes() {
			if c.Path == r.path {
				m.file = i
				break
			}
		}
	}
	if r.branch != "" && r.tree < 0 {
		m.branches = true
		m.infoScroll = m.branchOffset(r.repo, r.branch)
	}
	return m.pickFile()
}

func (m model) branchResultAt(line int) (searchResult, bool) {
	for ri, repo := range m.snapshot.Repositories {
		if !m.visible(repo) {
			continue
		}
		if line == 0 && len(repo.Worktrees) > 0 {
			return searchResult{repo: ri, tree: 0}, true
		}
		line--
		for _, branch := range repo.Branches {
			if line == 0 || line == 1 {
				for wi, w := range repo.Worktrees {
					if w.Branch == branch.Name {
						return searchResult{repo: ri, tree: wi, branch: branch.Name}, true
					}
				}
				// A branch without a checkout remains in the read-only inventory.
				return searchResult{}, false
			}
			line -= 2
		}
	}
	return searchResult{}, false
}

func (m model) branchOffset(repoIndex int, name string) int {
	offset := 0
	for ri, repo := range m.snapshot.Repositories {
		if !m.visible(repo) {
			continue
		}
		offset++
		for _, branch := range repo.Branches {
			if ri == repoIndex && branch.Name == name {
				return offset
			}
			offset += 2
		}
	}
	return 0
}
func (m model) searchLines() []string {
	lines := []string{cyan + " / " + safe(m.query) + "▏" + reset + fmt.Sprintf(" · %d matches · all lists", len(m.searchResults))}
	start := max(0, m.searchIndex-(m.bodyHeight()-1))
	for i := start; i < len(m.searchResults) && len(lines) < m.bodyHeight()+1; i++ {
		r := m.searchResults[i]
		text := "  " + safe(r.label)
		if r.path != "" {
			text = "  file · " + safe(filepath.Base(r.path)) + " · " + safe(r.label)
		}
		if i == m.searchIndex {
			text = selected + selectionMark + " " + strings.TrimSpace(text) + reset
		}
		lines = append(lines, text)
	}
	if len(m.searchResults) == 0 {
		lines = append(lines, muted+" No matching repositories, branches, worktrees or changed files."+reset)
	}
	return lines
}

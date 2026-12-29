package ui

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/abstractivemachines/perch/internal/monitor"
	"github.com/charmbracelet/x/ansi"
)

func repositoryPath(repo monitor.Repository) string {
	// Git lists the main worktree first, even when discovery starts at a
	// linked checkout. Use the same identity in headings, context and search.
	if len(repo.Worktrees) > 0 {
		return repo.Worktrees[0].Path
	}
	return repo.Path
}

func repositoryName(repo monitor.Repository) string {
	return filepath.Base(repositoryPath(repo))
}

// worktreeDescription names the Git kind (by icon in a narrow window) and
// reserves room for the state, then the activity age: a long branch name
// shrinks to 12 cells, or 8 in a narrow window, before the age is dropped, or
// long branch names would hide the row's activity.
func (m model) worktreeDescription(repo monitor.Repository, index, width int, compact bool) string {
	w := repo.Worktrees[index]
	kind := worktreeKind(repo, index)
	branch := w.Branch
	if w.Detached {
		branch = "detached " + short(w.Head)
	}
	if branch == "" {
		branch = filepath.Base(w.Path)
	}
	state := w.State()
	if repo.InventoryOnly {
		state = "inventory only"
	}
	if m.snapshot.Cached {
		state = "cached"
	}
	if m.isExcluded(repo, w) {
		state = "excluded · " + state
	}
	lead, suffix := "["+kind+"] "+branchIcon+" ", " · "+safe(state)
	if m.narrow() && kind != "main" {
		lead = worktreeIcon + " " // Says linked in less room than the label.
	} else if m.narrow() || compact && kind == "main" {
		// The repository header already represents the main checkout. On
		// narrow panes, spend these cells on its branch and status instead.
		lead = branchIcon + " "
	}
	if kind == "bare" {
		lead, branch = "[bare]", ""
		if state == "bare" {
			suffix = ""
		}
	}
	branch = safe(branch)
	budget := width - ansi.StringWidth(lead+suffix)
	floor := min(12, ansi.StringWidth(branch))
	if m.narrow() {
		floor = min(8, ansi.StringWidth(branch))
	}
	if w.Detached {
		floor = ansi.StringWidth(branch) // the hash is all that identifies the checkout
	}
	if age := m.activityLabel(w.Path); !repo.InventoryOnly && age != "" && budget-m.ageRoom(age) >= floor {
		suffix += m.ageSuffix(age)
		budget -= m.ageRoom(age)
	}
	text := lead + branch + suffix
	if budget >= min(4, ansi.StringWidth(branch)) {
		text = lead + ansi.Truncate(branch, max(0, budget), "…") + suffix
	}
	return ansi.Truncate(text, max(0, width), "…")
}

func (m model) repositoryHeading(repo monitor.Repository, index, linked, width int, collapsed, active bool) string {
	marker := "−"
	if collapsed {
		marker = "+"
	}
	style := cyan
	if active {
		style = ""
	}
	prefix := marker + " " + repoIcon + " "
	name := safe(repositoryName(repo))
	available := max(0, width-listGutterWidth-ansi.StringWidth(prefix))
	detail := ""
	if index >= 0 {
		nameBudget := min(12, ansi.StringWidth(name))
		budget := max(0, available-nameBudget-2)
		compact := worktreeKind(repo, index) == "main" && ansi.StringWidth(m.worktreeDescription(repo, index, available, false)) > budget
		if compact {
			budget = max(budget, min(20, max(0, available-min(2, ansi.StringWidth(name))-2)))
		}
		detail = m.worktreeDescription(repo, index, budget, compact)
		if m.narrow() && available-ansi.StringWidth(detail)-2 < min(7, ansi.StringWidth(name)) {
			// The marker already shows recent activity; an age would leave the
			// repository a one-letter name.
			ageless := m
			ageless.activity = nil
			detail = ageless.worktreeDescription(repo, index, budget, compact)
		}
		if detail != "" {
			available -= ansi.StringWidth(detail) + 2
		}
	}
	// Keep both the name and its parent directory when there is room. The
	// main directory's basename is already the name, so do not repeat it.
	contextWidth := min(12, max(0, available-14))
	name = ansi.Truncate(name, max(1, available-contextWidth), "…")
	remaining := available - ansi.StringWidth(name) - 2
	parent := filepath.Dir(repositoryPath(repo))
	count := fmt.Sprintf(" · %d linked", linked)
	if linked == 0 || remaining-ansi.StringWidth(count) < min(12, ansi.StringWidth(shortPath(parent))+1) {
		count = ""
	}
	location := ""
	if remaining-ansi.StringWidth(count) >= 6 {
		location = compactRepositoryParent(repositoryPath(repo), remaining-ansi.StringWidth(count))
	}
	text := style + prefix + name
	if location != "" {
		if !active {
			text += muted
		}
		text += "  " + location
	}
	if detail != "" {
		if !active {
			text += reset
		}
		text += "  " + detail
	}
	text += count
	if !active {
		text += reset
	}
	return m.listRow(text, m.repositoryActivity(repo), active, 0, width)
}

func compactRepositoryParent(path string, width int) string {
	parent := filepath.Dir(path)
	separator := string(filepath.Separator)
	if parent == separator {
		return ansi.Truncate(parent, max(0, width), "")
	}
	text := shortPath(parent)
	if ansi.StringWidth(text+separator) > width {
		parts := strings.Split(text, separator)
		for i := len(parts) - 2; i > 0; i-- {
			if parts[i] == ".cache" {
				context := strings.Join([]string{"…", parts[i-1], ".cache", "…", ""}, separator)
				if ansi.StringWidth(context) <= width {
					return context
				}
			}
		}
	}
	return ansi.Truncate(compactRepositoryPath(parent, max(0, width-1))+separator, max(0, width), "")
}

func compactRepositoryPath(path string, width int) string {
	if width <= 0 {
		return ""
	}
	text := shortPath(path)
	if ansi.StringWidth(text) <= width {
		return text
	}
	separator := string(filepath.Separator)
	parts := strings.Split(text, separator)
	// Retain the containing project and cache directory instead of a long
	// generated run name, e.g. …/vector/.cache/…/source. This describes the
	// location only; it does not infer that the repository is disposable.
	for i := len(parts) - 2; i > 0; i-- {
		if parts[i] == ".cache" && i+1 < len(parts)-1 {
			context := strings.Join([]string{"…", parts[i-1], parts[i], "…", parts[len(parts)-1]}, separator)
			if ansi.StringWidth(context) <= width {
				return context
			}
		}
	}
	// Prefer complete trailing directories so owner/repository remains legible.
	for i := 1; i < len(parts)-1; i++ {
		context := "…" + separator + strings.Join(parts[i:], separator)
		if ansi.StringWidth(context) <= width {
			return context
		}
	}
	return tail(text, width)
}

func (m model) repositoryPathLines(label, path string) []string {
	lines := []string{" " + label}
	for _, line := range strings.Split(ansi.Hardwrap(shortPath(path), max(1, m.infoWidth()-3), true), "\n") {
		lines = append(lines, "   "+line)
	}
	return lines
}

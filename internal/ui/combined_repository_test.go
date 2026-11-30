package ui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/abstractivemachines/branchwatch/internal/monitor"
	"github.com/charmbracelet/x/ansi"
)

func combinedRepositoryModel() model {
	m := testModel()
	m.width, m.stacked, m.scopeSelected = 220, true, true
	m.snapshot.Repositories = []monitor.Repository{{Path: "/src/team/project", Ownership: monitor.Ownership{Group: "owned"}, Worktrees: []monitor.Worktree{
		{Path: "/src/team/project", Branch: "trunk", Kind: "main", Status: &monitor.Status{Unstaged: 1, Changes: []monitor.Change{{Path: "main.txt", Index: ".", Worktree: "M"}}}},
		{Path: "/worktrees/topic", Branch: "topic", Kind: "linked", Status: &monitor.Status{Untracked: 1, Changes: []monitor.Change{{Path: "linked.txt", Kind: "untracked", Index: "?", Worktree: "?"}}}},
	}}}
	m.rebuildRows()
	return m
}

func TestCombinedRepositoryHeaderSelectsMainAndPreservesLinkedCollapse(t *testing.T) {
	m := combinedRepositoryModel()
	entries := m.navigationLines()
	header := ansi.Strip(entries[0].text)
	if len(entries) != 2 || !strings.Contains(header, "project  /src/team/") || !strings.Contains(header, "[main] "+branchIcon+" trunk · changed") || strings.Contains(header, "/src/team/project") {
		t.Fatalf("main checkout was not combined with parent context: %+v", entries)
	}
	m = press(m, 'j')
	if m.current().Path != "/worktrees/topic" || m.changes()[0].Path != "linked.txt" {
		t.Fatal("down did not select the linked checkout")
	}
	p := m.geometry()[0]
	click := func(x int) {
		next, _ := m.Update(tea.MouseClickMsg{X: p.x + x, Y: p.y, Button: tea.MouseLeft})
		m = next.(model)
	}
	click(10)
	if m.current().Path != "/src/team/project" || m.changes()[0].Path != "main.txt" || m.collapsed["/src/team/project"] {
		t.Fatal("header text did not select main independently of disclosure")
	}
	for _, column := range []int{0, 1, 2, 3} {
		m = press(m, 'j')
		click(column)
		if m.current().Path != "/src/team/project" || m.collapsed["/src/team/project"] {
			t.Fatalf("clicking selection/activity gutter column %d toggled disclosure", column)
		}
	}
	m = press(m, 'j')
	click(4)
	if !m.collapsed["/src/team/project"] || m.current().Path != "/worktrees/topic" || !strings.Contains(m.navigationLines()[0].text, "[linked] "+branchIcon+" topic") {
		t.Fatal("collapse describes a different checkout than its diff")
	}
	click(4)
	if m.collapsed["/src/team/project"] || m.current().Path != "/worktrees/topic" || len(m.navigationLines()) != 2 {
		t.Fatal("expand lost selected linked checkout")
	}
	m = press(m, 'k')
	if m.current().Path != "/src/team/project" {
		t.Fatal("up skipped the selectable main header")
	}
	if m.cancelDiff != nil {
		m.cancelDiff()
	}
	if m.cancelStats != nil {
		m.cancelStats()
	}
}

func TestCombinedRepositoryFiltersDoNotExposeHiddenMain(t *testing.T) {
	for _, filter := range []string{"linked", "dirty", "excluded"} {
		t.Run(filter, func(t *testing.T) {
			m := combinedRepositoryModel()
			repo := m.snapshot.Repositories[0]
			switch filter {
			case "linked":
				m.linkedOnly = true
			case "dirty":
				m.filter = "dirty"
				m.snapshot.Repositories[0].Worktrees[0].Status = &monitor.Status{}
			case "excluded":
				m.scope = "excluded"
				m.excludedWorktrees = map[string]bool{monitor.WorktreeID(repo, repo.Worktrees[1]): true}
			}
			m.rebuildRows()
			entries := m.navigationLines()
			if len(m.rows) != 1 || len(entries) != 2 || !entries[0].contextOnly || strings.Contains(entries[0].text, "[main]") || m.current().Path != "/worktrees/topic" {
				t.Fatalf("filtered main leaked into navigation: %+v", entries)
			}
			m = press(m, 'z')
			if m.current().Path != "/worktrees/topic" || !strings.Contains(m.navigationLines()[0].text, "[linked]") {
				t.Fatal("collapse switched to hidden main")
			}
			m = press(m, 'z')
			if m.current().Path != "/worktrees/topic" {
				t.Fatal("expansion selected hidden main")
			}
			if m.cancelDiff != nil {
				m.cancelDiff()
			}
			if m.cancelStats != nil {
				m.cancelStats()
			}
		})
	}
	m := combinedRepositoryModel()
	m.scope = "owned"
	m = press(m, 'x')
	if m.current().Path != "/worktrees/topic" || !m.navigationLines()[0].contextOnly {
		t.Fatal("excluding the combined main row hid its linked checkout")
	}
	m.scope = "excluded"
	m.rebuildRows()
	m.worktree = 0
	if len(m.navigationLines()) != 1 || !strings.Contains(m.navigationLines()[0].text, "[main]") {
		t.Fatal("excluded main has no selectable header")
	}
	m = press(m, 'x')
	if len(m.rows) != 0 {
		t.Fatal("restoring main widened the excluded filter")
	}
	if m.cancelDiff != nil {
		m.cancelDiff()
	}
	if m.cancelStats != nil {
		m.cancelStats()
	}
}

func TestCombinedRepositorySpecialStatesAndWidths(t *testing.T) {
	m := combinedRepositoryModel()
	repo := m.snapshot.Repositories[0]
	for _, variant := range []string{"detached", "bare", "cached", "inventory", "hostile"} {
		r := repo
		r.Worktrees = append([]monitor.Worktree(nil), repo.Worktrees...)
		m.snapshot.Cached = false
		switch variant {
		case "detached":
			r.Worktrees[0].Detached = true
			r.Worktrees[0].Head = "abcdef1234567890"
		case "bare":
			r.Worktrees[0].Bare = true
		case "cached":
			m.snapshot.Cached = true
		case "inventory":
			r.InventoryOnly = true
		case "hostile":
			r.Worktrees[0].Branch = "bad\x1b]52;clipboard\a\u202e"
			r.Worktrees[0].Operation = "bad\x1b[2J"
			r.Worktrees[0].Path = "/bad\x1b[2J/name"
		}
		for width := 1; width < 130; width++ {
			text := m.repositoryHeading(r, 0, 1, width, false, true)
			if ansi.StringWidth(text) > width || strings.ContainsAny(ansi.Strip(text), "\x1b\a\u202e\n") {
				t.Fatalf("%s heading unsafe at %d: %q", variant, width, text)
			}
		}
		text := ansi.Strip(m.repositoryHeading(r, 0, 1, 120, false, true))
		wants := map[string]string{"detached": "detached abcdef12", "bare": "[bare]", "cached": "cached", "inventory": "inventory only"}
		if want := wants[variant]; want != "" && !strings.Contains(text, want) {
			t.Fatalf("missing %s state: %q", variant, text)
		}
		if variant == "bare" && strings.Contains(text, branchIcon) {
			t.Fatal("bare repository presented as a branch checkout")
		}
	}
}

func TestCombinedRepositoryKeepsMainBranchAndStatusAtDefaultWidths(t *testing.T) {
	for _, width := range []int{120, 160, 180} {
		m := combinedRepositoryModel()
		m.width, m.stacked = width, false
		w := &m.snapshot.Repositories[0].Worktrees[0]
		w.Path = "/src/team/branchwatch"
		w.Branch = "main"
		text := ansi.Strip(m.navigationLines()[0].text)
		if !strings.Contains(text, branchIcon+" main · changed") {
			t.Fatalf("main branch/status lost at width %d: %q", width, text)
		}
		if ansi.StringWidth(text) > m.geometry()[0].w {
			t.Fatal("compact main header overflowed")
		}
	}
}

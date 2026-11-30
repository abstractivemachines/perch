package ui

import (
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/abstractivemachines/branchwatch/internal/monitor"
	"github.com/charmbracelet/x/ansi"
)

func TestRepositoryContextDistinguishesNamesAndIndentsChildren(t *testing.T) {
	m := testModel()
	m.width, m.stacked = 164, true
	m.snapshot.Repositories = []monitor.Repository{
		{Path: "/worktrees/topic", Worktrees: []monitor.Worktree{
			{Path: "/projects/vector/.cache/long-generated-run/source", Branch: "main", Kind: "main"},
			{Path: "/worktrees/topic", Branch: "topic", Kind: "linked"},
		}},
		{Path: "/projects/another/source", Worktrees: []monitor.Worktree{{Path: "/projects/another/source", Branch: "main", Kind: "main"}}},
	}
	m.rebuildRows()
	entries := m.navigationLines()
	if len(entries) != 3 || !strings.Contains(ansi.Strip(entries[0].text), "source  …/vector/.cache/…/") || !strings.Contains(ansi.Strip(entries[2].text), "source  /projects/another/") {
		t.Fatalf("same-named repositories lack distinct context: %+v", entries)
	}
	for _, i := range []int{1} {
		prefix, _, _ := strings.Cut(ansi.Strip(entries[i].text), "[")
		if ansi.StringWidth(prefix) != 10 {
			t.Fatalf("worktree %d is not indented beneath its repository: %q", i, entries[i].text)
		}
	}
	m = press(m, 'w')
	if len(m.rows) != 1 || !strings.Contains(ansi.Strip(m.navigationLines()[0].text), "/projects/vector/.cache/") || strings.Contains(m.navigationLines()[0].text, "[main]") {
		t.Fatal("linked-only filtering lost the main checkout context")
	}
	m.query = "repository source vector"
	m.findResults()
	if len(m.searchResults) != 1 || !strings.Contains(m.searchResults[0].label, "/projects/vector/.cache/") {
		t.Fatal("repository search uses discovered linked path instead of its main checkout")
	}
}

func TestRepositoryContextMouseAndCollapsedSelection(t *testing.T) {
	for _, column := range []int{4} {
		m := testModel()
		p := m.geometry()[0]
		next, _ := m.Update(tea.MouseClickMsg{X: p.x + column, Y: p.y, Button: tea.MouseLeft})
		m = next.(model)
		if !m.collapsed["/repo"] {
			t.Fatalf("clicking repository heading column %d did not collapse its group", column)
		}
		if len(m.navigationLines()) != 1 || !strings.Contains(ansi.Strip(m.worktreeLines(1)[0]), "▌   + "+repoIcon+" repo") || !strings.Contains(m.worktreeLines(1)[0], branchIcon+" main") {
			t.Fatal("collapsed group does not keep its name and location on one row")
		}
		if !strings.Contains(m.footer(), "z expand") {
			t.Fatal("collapsed group lost its expand hint")
		}
	}
	m := testModel()
	m.snapshot.Repositories = append(m.snapshot.Repositories, monitor.Repository{Path: "/other", Worktrees: []monitor.Worktree{{Path: "/other"}}})
	m.collapsed = map[string]bool{"/repo": true, "/other": true}
	m.rebuildRows()
	m.worktree = 1
	visible := m.worktreeLines(1)
	if !strings.Contains(ansi.Strip(visible[0]), "▌   + "+repoIcon+" other") || !strings.Contains(visible[0], branchIcon+" other") {
		t.Fatal("scrolling to a collapsed group leaves its location offscreen")
	}
}

func TestRepositoryPathsStayReadableBoundedAndEscaped(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := filepath.Join(home, "src", "abstractivemachines", "branchwatch")
	if got := compactRepositoryPath(path, 34); got != "…/abstractivemachines/branchwatch" {
		t.Fatalf("owner/name lost in normal path: %q", got)
	}
	for _, path := range []string{
		path, "/projects/vector/.cache/long-generated-run/source", "/项目/非常长的文件夹/项目名", "/bad\x1b]52;clipboard\a/name\u202e", "/", "",
	} {
		for width := 1; width < 70; width++ {
			got := compactRepositoryPath(path, width)
			if ansi.StringWidth(got) > width || strings.ContainsAny(got, "\x1b\a\u202e") {
				t.Fatalf("unsafe or overflowing path at width %d: %q", width, got)
			}
			for _, collapsed := range []bool{false, true} {
				heading := (model{}).repositoryHeading(monitor.Repository{Path: path}, -1, 42, width, collapsed, true)
				if ansi.StringWidth(heading) > width || strings.ContainsAny(ansi.Strip(heading), "\x1b\a\u202e\n") {
					t.Fatalf("unsafe or overflowing inline heading at width %d: %q", width, heading)
				}
			}
		}
	}
	m := testModel()
	m.width, m.ownership = 60, true
	main := "/projects/vector/.cache/" + strings.Repeat("long-run-", 20) + "/source"
	linked := "/worktrees/topic"
	m.snapshot.Repositories[0].Path = linked
	m.snapshot.Repositories[0].Worktrees = []monitor.Worktree{{Path: main}, {Path: linked, Kind: "linked"}}
	m.rebuildRows()
	m.worktree = 1
	lines := m.infoLines()
	var joined strings.Builder
	for _, line := range lines {
		if ansi.StringWidth(line) > m.width {
			t.Fatalf("repository location remains truncated: %q", line)
		}
		joined.WriteString(strings.TrimSpace(line))
	}
	if !strings.Contains(joined.String(), main) || !strings.Contains(joined.String(), linked) {
		t.Fatal("full main and selected worktree paths are not recoverable in the info view")
	}
}

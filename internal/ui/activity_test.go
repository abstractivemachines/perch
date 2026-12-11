package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/abstractivemachines/perch/internal/monitor"
	"github.com/charmbracelet/x/ansi"
)

func activityModel() model {
	m := combinedRepositoryModel()
	m.snapshot.SchemaVersion = 1
	m.snapshot.Repositories[0].CommonDir = "/src/team/project/.git"
	return m
}

func copyActivitySnapshot(s monitor.Snapshot) monitor.Snapshot {
	s.Repositories = slices.Clone(s.Repositories)
	for i := range s.Repositories {
		r := &s.Repositories[i]
		r.Branches, r.Config, r.Worktrees = slices.Clone(r.Branches), slices.Clone(r.Config), slices.Clone(r.Worktrees)
		for j := range r.Worktrees {
			w := &r.Worktrees[j]
			w.Config = slices.Clone(w.Config)
			if w.Status != nil {
				status := *w.Status
				status.Changes = slices.Clone(status.Changes)
				w.Status = &status
			}
		}
	}
	return s
}

func TestActivityGuttersRollUpLinkedTreesAndDirectoriesWithoutMovingRows(t *testing.T) {
	m := activityModel()
	m.snapshot.Repositories[0].Worktrees[1].Status.Changes[0].Path = "src/main.go"
	before := m.navigationLines()
	m.recordActivity([]string{"/worktrees/topic/src/main.go"})
	entries := m.navigationLines()
	if []rune(ansi.Strip(entries[0].text))[2] != '●' || []rune(ansi.Strip(entries[1].text))[2] != '●' {
		t.Fatal("linked activity missing from child/header gutter")
	}
	for i := range entries {
		icon := repoIcon
		if i == 1 {
			icon = worktreeIcon
		}
		left, _, _ := strings.Cut(ansi.Strip(before[i].text), icon)
		right, _, _ := strings.Cut(ansi.Strip(entries[i].text), icon)
		if ansi.StringWidth(left) != ansi.StringWidth(right) {
			t.Fatal("activity shifted worktree icon or indentation")
		}
	}
	m.collapsed = map[string]bool{repoKey(m.snapshot.Repositories[0]): true}
	m.rebuildRows()
	if lines := m.navigationLines(); len(lines) != 1 || []rune(ansi.Strip(lines[0].text))[2] != '●' {
		t.Fatal("collapsed header hid linked activity")
	}
	m.collapsed = nil
	m.rebuildRows()
	m.worktree = 1
	for width := 18; width <= 80; width++ {
		files := m.fileEntries(width)
		if len(files) != 2 || []rune(ansi.Strip(files[0].text))[2] != '●' || []rune(ansi.Strip(files[1].text))[2] != '●' {
			t.Fatal("file activity missing from file/directory gutter")
		}
		for _, line := range files {
			if ansi.StringWidth(line.text) > width {
				t.Fatal("activity overflowed file pane")
			}
		}
		if _, body, ok := strings.Cut(files[1].text, listSelected); !ok || strings.Count(body, reset) != 1 {
			t.Fatal("marker color interrupted selection highlight")
		}
	}
	m.focus = 1
	if !strings.Contains(ansi.Strip(m.View().Content), " · 0s ago") {
		t.Fatal("selected file lacks activity age")
	}
}

func TestSelectedActivityKeepsColorAndAlignedGutter(t *testing.T) {
	m := activityModel()
	m.snapshot.Repositories[0].Worktrees[1].Status.Changes = []monitor.Change{
		{Path: "README.md", Index: ".", Worktree: "M"},
		{Path: "src/main.go", Index: "A", Worktree: "M"},
	}
	m.recordActivity([]string{"/src/team/project/main.txt", "/worktrees/topic/README.md", "/worktrees/topic/src/main.go"})
	start := m.clock
	for _, tc := range []struct {
		age   time.Duration
		glyph string
		color string
		label string
	}{{0, "●", cyan, "0s ago"}, {20 * time.Second, "●", cyan, "20s ago"}, {15 * time.Minute, "◐", iconYellow, "15m ago"}, {30 * time.Minute, "○", activitySienna, "30m ago"}, {time.Hour, "○", activityMaroon, "1h ago"}, {2 * time.Hour, "○", activityBrown, "2h ago"}, {5 * time.Hour, "○", activityDarkBlue, "5h ago"}, {12 * time.Hour, " ", "", ""}} {
		m.clock = start.Add(tc.age)
		check := func(text string, active bool) {
			t.Helper()
			plain := ansi.Strip(text)
			if ansi.Cut(plain, 2, 3) != tc.glyph || ansi.Cut(plain, 1, 2) != " " || ansi.Cut(plain, 3, 4) != " " {
				t.Fatalf("activity does not have a separate aligned cell: %q", plain)
			}
			if !active {
				return
			}
			gutter, body, highlighted := strings.Cut(text, listSelected)
			if !highlighted || !strings.HasPrefix(plain, selectionMark) || strings.Count(body, reset) != 1 {
				t.Fatalf("selection lost its rail or uninterrupted highlight: %q", text)
			}
			if tc.glyph != " " && !strings.Contains(gutter, tc.color+tc.glyph+reset) {
				t.Fatalf("selected activity color was removed or placed inside the selection highlight: %q", text)
			}
		}
		for selection := range m.rows {
			m.worktree = selection
			for _, row := range m.navigationLines() {
				check(row.text, row.index == selection)
				if !row.group {
					plain := ansi.Strip(row.text)
					if strings.Contains(plain, "activity ") || tc.label != "" && !strings.HasSuffix(plain, " · "+tc.label) || tc.label == "" && strings.Contains(plain, " ago") {
						t.Fatalf("wrong worktree timing label: %q", plain)
					}
				}
			}
		}
		m.worktree = 1
		for file := range m.changes() {
			m.file = file
			for width := 1; width <= 80; width++ {
				for _, row := range m.fileEntries(width) {
					if ansi.StringWidth(row.text) > width {
						t.Fatalf("file row overflow at width %d: %q", width, row.text)
					}
					if width >= 18 {
						check(row.text, !row.group && row.index == file)
					}
					if !row.group {
						plain := ansi.Strip(row.text)
						if strings.Contains(plain, "activity ") || width == 80 && tc.label != "" && !strings.HasSuffix(plain, " · "+tc.label) || (width == 18 || tc.label == "") && strings.Contains(plain, " ago") {
							t.Fatalf("file timing did not fit or fade correctly at width %d: %q", width, plain)
						}
					}
				}
			}
		}
	}
}

func TestActivityFadesWithoutScanningOrReorderingAndStopsTicking(t *testing.T) {
	m := activityModel()
	m.recordActivity([]string{"/worktrees/topic/linked.txt"})
	start, rows := m.clock, slices.Clone(m.rows)
	m.ageRunning = true
	for _, tc := range []struct {
		age   time.Duration
		glyph string
	}{{0, "●"}, {10*time.Minute - time.Second, "●"}, {10 * time.Minute, "◐"}, {25*time.Minute - time.Second, "◐"}, {25 * time.Minute, "○"}, {time.Hour, "○"}, {2 * time.Hour, "○"}, {12 * time.Hour, " "}} {
		next, cmd := m.Update(ageMsg(start.Add(tc.age)))
		m = next.(model)
		if m.activityGlyph(start) != tc.glyph || !slices.Equal(rows, m.rows) || m.busy {
			t.Fatal("age changed data/sort or used wrong recency threshold")
		}
		if tc.age < activityWindow && cmd == nil {
			t.Fatal("marker stopped aging early")
		}
		if tc.age == activityWindow && (cmd != nil || m.ageRunning || m.activityLabel("/worktrees/topic") != "") {
			t.Fatal("idle markers kept clock running")
		}
		if ansi.StringWidth(m.activityMarker(start, false, reset)) != 1 {
			t.Fatal("marker changed gutter width")
		}
	}
}

func TestActivityBaselineAndMetadataBookkeepingStayQuiet(t *testing.T) {
	m := activityModel()
	next := copyActivitySnapshot(m.snapshot)
	next.Repositories[0].Worktrees[0].UpdatedAt = time.Now()
	m.recordSnapshotActivity(next)
	m.recordActivity([]string{"/src/team/project/.git/index.lock", "/src/team/project/.git/HEAD", "/unrelated/file"})
	if len(m.activity) != 0 {
		t.Fatal("timestamp, scan or bookkeeping created activity")
	}
	for _, cached := range []bool{false, true} {
		m = activityModel()
		m.snapshot.Cached = cached
		if !cached {
			m.snapshot = monitor.Snapshot{}
		}
		m.recordSnapshotActivity(next)
		if len(m.activity) != 0 {
			t.Fatal("startup/cached inventory marked existing changes as new activity")
		}
	}
	m = activityModel()
	m.paused = true
	m.recordActivity([]string{"/src/team/project/main.txt"})
	next.Repositories[0].Worktrees[0].Head = "new"
	m.recordSnapshotActivity(next)
	if len(m.activity) != 0 {
		t.Fatal("paused observations changed activity")
	}
}

func TestGitObservationsMarkStagingCommitsAndNewWorktrees(t *testing.T) {
	m := activityModel()
	next := copyActivitySnapshot(m.snapshot)
	next.Repositories[0].Worktrees[0].Status.Changes[0].Index = "M"
	next.Repositories[0].Worktrees[0].Status.Changes[0].Worktree = "."
	m.recordSnapshotActivity(next)
	if m.activityGlyph(m.activity["/src/team/project/main.txt"]) != "●" || m.snapshot.Repositories[0].Worktrees[0].Status.Changes[0].Index != "." {
		t.Fatal("staging activity missing or previous snapshot mutated")
	}
	m.snapshot = next
	next = copyActivitySnapshot(m.snapshot)
	next.Repositories[0].Worktrees[0].Head = "committed"
	next.Repositories[0].Worktrees[0].Status = &monitor.Status{}
	m.recordSnapshotActivity(next)
	if m.activityGlyph(m.activity["/src/team/project"]) != "●" {
		t.Fatal("commit/clean transition did not mark checkout")
	}
	m.snapshot = next
	next = copyActivitySnapshot(m.snapshot)
	next.Repositories[0].Worktrees = append(next.Repositories[0].Worktrees, monitor.Worktree{Path: "/elsewhere/new", Kind: "linked"})
	updated, cmd := m.Update(refreshMsg{result: monitor.RefreshResult{Snapshot: next}})
	m = updated.(model)
	if m.activityGlyph(m.activity["/elsewhere/new"]) != "●" || !m.ageRunning || cmd == nil {
		t.Fatal("new checkout did not start activity aging")
	}
	cancelModel(m)
	m.activity = nil
	next = copyActivitySnapshot(m.snapshot)
	next.Repositories[0].Branches = []monitor.Branch{{Name: "new-branch", Head: "committed"}}
	m.recordSnapshotActivity(next)
	if m.activityGlyph(m.activity[repoKey(next.Repositories[0])]) != "●" {
		t.Fatal("branch inventory activity missing from repository")
	}
}

func TestActivityHonorsPassiveRepositoriesAndVisibleFileFilter(t *testing.T) {
	m := activityModel()
	m.snapshot.Repositories[0].Worktrees[0].Status.Changes = []monitor.Change{{Path: "src/staged.go", Index: "M", Worktree: "."}, {Path: "src/unstaged.go", Index: ".", Worktree: "M"}}
	m.recordActivity([]string{"/src/team/project/src/unstaged.go"})
	m.filter = "staged"
	if strings.Contains(ansi.Strip(m.fileEntries(80)[0].text), "●") {
		t.Fatal("directory marker included a file hidden by the filter")
	}
	m.snapshot.Repositories[0].InventoryOnly = true
	m.recordActivity([]string{"/src/team/project/src/staged.go"})
	if !m.repositoryActivity(m.snapshot.Repositories[0]).IsZero() || !m.activity["/src/team/project/src/staged.go"].IsZero() {
		t.Fatal("Other repository gained live activity")
	}
	for _, line := range m.navigationLines() {
		if strings.Contains(ansi.Strip(line.text), "●") {
			t.Fatal("passive worktree showed live marker")
		}
	}
}

func TestActivityResolvesSourceAliasesAndBoundsBurstStorage(t *testing.T) {
	root := t.TempDir()
	real, alias := filepath.Join(root, "real"), filepath.Join(root, "alias")
	if err := os.Mkdir(real, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, alias); err != nil {
		t.Fatal(err)
	}
	m := testModel()
	m.snapshot.Repositories[0].Worktrees[0].Path = alias
	m.recordActivity([]string{filepath.Join(real, "nested", "file.txt")})
	if m.activity[filepath.Join(alias, "nested", "file.txt")].IsZero() || m.activity[alias].IsZero() {
		t.Fatal("real event path did not map to displayed checkout")
	}
	paths := map[string]bool{alias: true}
	for i := 0; i < activityLimit+300; i++ {
		paths[filepath.Join(alias, fmt.Sprintf("file-%05d", i))] = true
	}
	before := m.activity
	m.mergeActivity(paths)
	if len(m.activity) > activityLimit || m.activity[alias].IsZero() || len(before) != 3 {
		t.Fatal("burst exceeded budget, dropped summary, or mutated previous state")
	}
	newest := filepath.Join(alias, "zz-newest")
	m.recordActivity([]string{newest})
	if m.activity[newest].IsZero() {
		t.Fatal("full budget stopped recording new activity")
	}
}

// Activity is the dashboard's purpose: a tight file row gives up its
// addition/deletion counts before its age, and its age before the filename's
// 12-cell floor (an ellipsis and its last 11 characters). The age's room is
// the widest age of its unit, ` · 59m ago`, one cell more than ` · 1m ago`.
func TestTightFileRowsKeepTheAgeBeforeCounts(t *testing.T) {
	m := testModel()
	name := "a-long-file-name-for-the-tight-row-check.md"
	w := &m.snapshot.Repositories[0].Worktrees[0]
	w.Status.Changes = []monitor.Change{{Path: name, Index: ".", Worktree: "M", Kind: "tracked"}, {Path: "b.md", Index: ".", Worktree: "M", Kind: "tracked"}}
	m.statsPath, m.stats = w.Path, map[string]monitor.FileStat{name: {Added: 9}}
	now := time.Now()
	m.clock = now
	m.activity = map[string]time.Time{filepath.Join(w.Path, name): now.Add(-time.Minute), filepath.Join(w.Path, "b.md"): now.Add(-time.Minute)}
	row := func(width int, file string) string {
		t.Helper()
		for _, line := range m.fileLines(5, width) {
			if strings.Contains(ansi.Strip(line), file) {
				return line
			}
		}
		t.Fatalf("%s missing at width %d", file, width)
		return ""
	}
	// At width 28 the name has 18 cells: its floor plus the 6-cell counts.
	const floor = " …ow-check.md "
	for _, tc := range []struct {
		width            int
		counts, age, min bool
	}{
		{27, false, false, false}, {28, true, false, true}, {31, true, false, false},
		{32, false, true, true}, {37, false, true, false}, {38, true, true, true}, {100, true, true, false},
	} {
		text := ansi.Strip(row(tc.width, "check.md"))
		if strings.Contains(text, "+9 −0") != tc.counts || strings.Contains(text, "· 1m ago") != tc.age || strings.Contains(text, floor) != tc.min || !strings.Contains(text, "check.md") {
			t.Fatalf("width %d: want counts=%t age=%t name at its floor=%t, got %q", tc.width, tc.counts, tc.age, tc.min, text)
		}
	}
	if line := row(100, "b.md"); !strings.Contains(line, muted+" · 1m ago") {
		t.Fatalf("an unselected row's age is not muted: %q", line)
	}
	for _, age := range []time.Duration{5 * time.Second, 15 * time.Second, 3 * time.Minute, 15 * time.Minute} {
		m.activity[filepath.Join(w.Path, name)] = now.Add(-age)
		if text := ansi.Strip(row(32, "check.md")); !strings.Contains(text, floor+"· ") {
			t.Fatalf("age %s: the row reflowed or lost its age: %q", age, text)
		}
	}
}

func TestTightWorktreeRowsKeepTheAgeBeforeTheBranch(t *testing.T) {
	m := testModel()
	branch := "feature/a-long-branch-name-for-the-row"
	repo := &m.snapshot.Repositories[0]
	repo.Worktrees = append(repo.Worktrees,
		monitor.Worktree{Path: "/repo-linked", Branch: branch, Status: &monitor.Status{Unstaged: 1}},
		monitor.Worktree{Path: "/repo-short", Branch: "fix-it", Status: &monitor.Status{Unstaged: 1}},
		monitor.Worktree{Path: "/repo-detached", Detached: true, Head: "0123456789abcdef", Status: &monitor.Status{Unstaged: 1}})
	now := time.Now()
	m.clock = now
	m.activity = map[string]time.Time{"/repo-linked": now.Add(-time.Minute), "/repo-short": now.Add(-time.Minute), "/repo-detached": now.Add(-time.Minute)}
	lead := ansi.StringWidth("[linked] " + branchIcon + " ")
	state, room, floor := ansi.StringWidth(" · changed"), ansi.StringWidth(" · 59m ago"), 12
	for _, tc := range []struct {
		index, width int
		branch       string
		state, age   bool
	}{
		// Below 4 cells for the branch, the state is cut instead.
		{1, lead + state + 3, branch[:state+2] + "…", false, false},
		{1, lead + state + 4, branch[:3] + "…", true, false},
		{1, lead + state + room + floor - 1, branch[:room+floor-2] + "…", true, false},
		{1, lead + state + room + floor, branch[:floor-1] + "…", true, true},
		{1, lead + state + room + len(branch) - 1, branch[:len(branch)-2] + "…", true, true},
		{1, lead + state + room + len(branch), branch, true, true},
		// A branch shorter than the floor is never shortened for the age.
		{2, lead + state + room + len("fix-it") - 1, "fix-it", true, false},
		{2, lead + state + room + len("fix-it"), "fix-it", true, true},
		// A detached checkout keeps its whole hash.
		{3, lead + state + room + len("detached 01234567") - 1, "detached 01234567", true, false},
		{3, lead + state + room + len("detached 01234567"), "detached 01234567", true, true},
	} {
		text := m.worktreeDescription(*repo, tc.index, tc.width, false)
		if ansi.StringWidth(text) > tc.width || !strings.Contains(text, " "+tc.branch) || strings.Contains(text, " · changed") != tc.state || strings.Contains(text, " · 1m ago") != tc.age {
			t.Fatalf("row %d width %d: want branch %q state=%t age=%t, got %q", tc.index, tc.width, tc.branch, tc.state, tc.age, text)
		}
	}
	// The branch keeps its cut while the age ticks within a unit.
	for _, tc := range []struct {
		ages  []time.Duration
		room  int
		label string
	}{
		{[]time.Duration{5 * time.Second, 15 * time.Second, 3 * time.Minute, 15 * time.Minute}, room, "ago"},
		{[]time.Duration{time.Hour, time.Hour + time.Minute, 11*time.Hour + 59*time.Minute}, ansi.StringWidth(" · 11h 59m ago"), "h"},
	} {
		for _, age := range tc.ages {
			m.activity["/repo-linked"] = now.Add(-age)
			text := m.worktreeDescription(*repo, 1, lead+state+tc.room+floor, false)
			if !strings.Contains(text, " "+branch[:floor-1]+"… · changed · ") || !strings.HasSuffix(text, " ago") || !strings.Contains(text, tc.label) {
				t.Fatalf("age %s: the row reflowed or lost its age: %q", age, text)
			}
		}
	}
	repo.InventoryOnly = true
	if text := m.worktreeDescription(*repo, 1, 200, false); strings.Contains(text, "ago") {
		t.Fatalf("an inventory-only row shows an age: %q", text)
	}
}

package ui

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/abstractivemachines/branchwatch/internal/monitor"
	"github.com/charmbracelet/x/ansi"
)

func seedStream(m *model) {
	text := m.diff.Text
	m.reconcileStream(nil)
	for i := range m.stream {
		s := &m.stream[i]
		s.diff = monitor.Diff{Text: text}
		s.prepared = prepareDiff(text, s.key.path)
		s.ready = true
		for shape := range s.heights {
			s.heights[shape] = len(s.prepared.rows(shape&1 != 0, 0, shape&2 == 0))
		}
	}
	m.syncDiffSelection()
}

func streamModel() model {
	m := testModel()
	m.opts.Interval = 0
	m.scopeSelected = true
	m.width, m.height, m.stacked = 180, 40, true
	m.snapshot.Repositories[0].Worktrees[0].Status = &monitor.Status{Unstaged: 3, Changes: []monitor.Change{
		{Path: "a.txt", Index: ".", Worktree: "M", Kind: "tracked"},
		{Path: "b.txt", Index: ".", Worktree: "M", Kind: "tracked"},
		{Path: "sub/c.txt", Index: ".", Worktree: "M", Kind: "tracked"},
	}}
	seedStream(&m)
	m.statsPath = "/repo"
	return m
}

func TestDiffStreamFileSelectionJumpsAndScrollFollows(t *testing.T) {
	m := streamModel()
	m.file = 1
	if cmd := m.pickFile(); cmd != nil {
		t.Fatal("cached selection issued a new read")
	}
	at := m.scroll
	if at == 0 || m.diffAnchor().path != "b.txt" {
		t.Fatal("file selection did not jump to its section")
	}
	m.focus = 2
	next, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	m = next.(model)
	if cmd != nil || m.file != 0 || m.scroll != at-1 {
		t.Fatal("scrolling above a file did not select the preceding file")
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnd})
	m = next.(model)
	if m.file != 2 || m.diffKey.path != "sub/c.txt" {
		t.Fatal("End did not reach the last file")
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyHome})
	m = next.(model)
	if m.file != 0 || m.scroll != 0 {
		t.Fatal("Home did not return to the first file")
	}
	// Wheel events operate on the pane under the pointer, even when another pane
	// owns keyboard focus. They must update the file selection too.
	m.file = 1
	m.pickFile()
	m.focus = 0
	p := m.geometry()[2]
	next, _ = m.Update(tea.MouseWheelMsg{X: p.x + 2, Y: p.y + 2, Button: tea.MouseWheelUp})
	m = next.(model)
	if m.file != 0 || m.focus != 0 {
		t.Fatal("mouse scrolling did not follow the stream independently of focus")
	}
}

func TestStreamPinnedHeadersStayWithinTheirFile(t *testing.T) {
	m := streamModel()
	m.file = 1
	m.pickFile()
	rows := m.renderRows()
	for height := 1; height <= 5; height++ {
		start, pinned := diffViewport(rows, m.scroll, height)
		if len(pinned) >= height {
			t.Fatalf("height %d leaves no body row", height)
		}
		if height > 1 && (len(pinned) != 1 || !pinned[0].fileHeader || pinned[0].fileIndex != 1 || start != m.scroll+1) {
			t.Fatal("previous file's hunk leaked into the next header")
		}
	}
	m.scroll += 3
	_, pinned := diffViewport(rows, m.scroll, 8)
	if len(pinned) != 3 || !pinned[0].fileHeader || !pinned[1].hunk || !pinned[2].hunkDetails {
		t.Fatalf("missing file/hunk headers: %+v", pinned)
	}
	for _, row := range pinned {
		if row.fileIndex != 1 {
			t.Fatal("wrong file in pinned rows")
		}
	}
}

func TestStreamEarlierFileRefreshKeepsReadingAnchor(t *testing.T) {
	m := streamModel()
	m.file = 1
	m.pickFile()
	m.scroll += 3
	old := m.diffAnchor()
	m.generation = 19
	m.loadingKey = m.stream[0].key
	text := "@@ -1,40 +1,40 @@\n" + strings.Repeat("-old\n", 40) + strings.Repeat("+new\n", 40)
	m.acceptStreamDiff(diffMsg{generation: 19, key: m.loadingKey, diff: monitor.Diff{Text: text}, prepared: prepareDiff(text, "a.txt")})
	if got := m.diffAnchor(); got != old || m.file != 1 {
		t.Fatalf("updating earlier file moved reader: %v -> %v", old, got)
	}
	if m.scroll <= 10 {
		t.Fatal("fixture did not grow the preceding section")
	}
}

func TestStreamRefreshInvalidatesOnlyAffectedFile(t *testing.T) {
	m := streamModel()
	m.file = 1
	m.pickFile()
	m.scroll += 3
	anchor := m.diffAnchor()
	before := m.stream[1].prepared
	next, _ := m.Update(refreshMsg{result: monitor.RefreshResult{Snapshot: m.snapshot, Worktrees: []string{"/repo"}, Files: []string{"/repo/a.txt"}}})
	got := next.(model)
	defer cancelModel(got)
	if got.loadingKey.path != "a.txt" || !got.stream[0].dirty || got.stream[1].dirty || got.stream[1].prepared != before || got.diffAnchor() != anchor {
		t.Fatal("unselected changed file was not selectively refreshed or reader moved")
	}
	m = streamModel()
	next, cmd := m.Update(refreshMsg{result: monitor.RefreshResult{Snapshot: m.snapshot, Worktrees: []string{"/other"}, Files: []string{"/other/a.txt"}}})
	if cmd != nil || next.(model).cancelDiff != nil {
		t.Fatal("unrelated filesystem event read the stream")
	}
}

func TestStreamDropsLateResultsAndReconcilesRemovedFiles(t *testing.T) {
	m := streamModel()
	staleKey := m.stream[0].key
	m.generation = 20
	next, _ := m.Update(diffMsg{generation: 19, key: staleKey, diff: monitor.Diff{Text: "stale contents"}})
	m = next.(model)
	if strings.Contains(m.View().Content, "stale contents") {
		t.Fatal("stale completion entered stream")
	}
	m.file = 1
	m.pickFile()
	snapshot := m.snapshot
	snapshot.Repositories = slices.Clone(snapshot.Repositories)
	snapshot.Repositories[0].Worktrees = slices.Clone(snapshot.Repositories[0].Worktrees)
	status := *snapshot.Repositories[0].Worktrees[0].Status
	status.Changes = []monitor.Change{status.Changes[0], status.Changes[2]}
	snapshot.Repositories[0].Worktrees[0].Status = &status
	next, _ = m.Update(refreshMsg{result: monitor.RefreshResult{Snapshot: snapshot, Worktrees: []string{"/repo"}, Files: []string{"/repo/b.txt"}}})
	m = next.(model)
	defer cancelModel(m)
	if len(m.stream) != 2 || m.diffAnchor().path != "sub/c.txt" {
		t.Fatal("removed file left stale contents or selected a random row")
	}
	for _, s := range m.stream {
		if s.key.path == "b.txt" {
			t.Fatal("removed section retained")
		}
	}
}

func TestStreamSideToggleAffectsOnlyCurrentFile(t *testing.T) {
	m := streamModel()
	m.file = 1
	m.pickFile()
	first, third := m.stream[0].prepared, m.stream[2].prepared
	next, _ := m.Update(tea.KeyPressMsg{Code: 's'})
	m = next.(model)
	defer cancelModel(m)
	if !m.stream[1].key.staged || !m.stream[1].manual || m.stream[0].key.staged || m.stream[2].key.staged || m.stream[0].prepared != first || m.stream[2].prepared != third || m.diffAnchor().path != "b.txt" {
		t.Fatal("switching sides replaced other sections or jumped to the top")
	}
	m.reconcileStream(nil)
	if !m.stream[1].key.staged {
		t.Fatal("file comparison choice lost on reselect")
	}
}

func TestStreamErrorAndBinarySectionsDoNotHideOtherFiles(t *testing.T) {
	m := streamModel()
	m.loadingKey = m.stream[0].key
	m.acceptStreamDiff(diffMsg{key: m.loadingKey, err: errors.New("missing\x1b[2Jfile")})
	m.stream[1].diff = monitor.Diff{Text: "Binary file (new file)\n", Binary: true}
	m.stream[1].prepared = prepareDiff(m.stream[1].diff.Text, "b.txt")
	view := strings.Join(m.diffLines(100), "\n")
	if !strings.Contains(view, "missing\\x1b[2Jfile") || !strings.Contains(view, "Binary file") || !strings.Contains(view, "sub/c.txt") || strings.Contains(view, "\x1b[2J") {
		t.Fatal("file-specific failure hid the stream or leaked terminal controls")
	}
}

func TestStreamCacheEvictionKeepsOtherFileOffsets(t *testing.T) {
	m := streamModel()
	m.height = 12
	prototype := m.stream[0]
	for i := 3; i < streamCacheFiles+5; i++ {
		section := prototype
		section.key.path = fmt.Sprintf("file-%d.txt", i)
		m.stream = append(m.stream, section)
	}
	m.file = 50
	m.jumpToDiffFile(m.file)
	m.syncDiffSelection()
	anchor, scroll := m.diffAnchor(), m.scroll
	m.evictDiffSections()
	if m.diffAnchor() != anchor || m.scroll != scroll {
		t.Fatal("cache eviction moved the reading position")
	}
	count, evicted := 0, 0
	for _, s := range m.stream {
		if s.ready {
			count++
		} else {
			evicted++
		}
	}
	if count > streamCacheFiles || evicted == 0 {
		t.Fatal("cache did not evict distant previews")
	}
	m.jumpToDiffFile(0)
	m.syncDiffSelection()
	cmd := m.scheduleStream()
	defer cancelModel(m)
	if cmd == nil || m.loadingKey.path != m.stream[0].key.path {
		t.Fatal("returning to evicted section did not reload it")
	}
}

func TestStreamRealGitLoadsNearbyFilesAndComparisonSides(t *testing.T) {
	root := t.TempDir()
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(root, "absent-config"))
	git := func(args ...string) {
		t.Helper()
		c := exec.Command("git", append([]string{"-C", root}, args...)...)
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-b", "main")
	git("config", "user.email", "stream@example.invalid")
	git("config", "user.name", "Stream Test")
	write("a.txt", "baseline\n")
	write("b.txt", "baseline\n")
	git("add", ".")
	git("commit", "-m", "baseline")
	write("a.txt", "staged edit\n")
	git("add", "a.txt")
	write("b.txt", "working edit\n")
	write("c.txt", "untracked edit\n")
	m := testModel()
	m.opts = Options{Paths: []string{root}, Workers: 1, Offline: true}
	m.width, m.height, m.stacked = 180, 40, true
	m.snapshot = monitor.Refresh(m.ctx, m.opts.Paths, nil, 1, monitor.Identity{}, nil)
	m.rebuildRows()
	m.reconcileStream(nil)
	defer func() { cancelModel(m) }()
	reads := []string{}
	for i := 0; i < 10; i++ {
		cmd := m.scheduleStream()
		if cmd == nil {
			break
		}
		msg := cmd().(diffMsg)
		if msg.err != nil {
			t.Fatal(msg.err)
		}
		reads = append(reads, msg.key.path)
		m.acceptStreamDiff(msg)
	}
	if !slices.Equal(reads, []string{"a.txt", "b.txt", "c.txt"}) {
		t.Fatalf("unexpected preview reads %v", reads)
	}
	if !m.stream[0].key.staged || m.stream[1].key.staged || m.stream[2].key.staged {
		t.Fatal("mixed staged/working/new files chose wrong comparison sides")
	}
	view := ansi.Strip(strings.Join(m.diffLines(100), "\n"))
	for _, want := range []string{"staged edit", "working edit", "untracked edit"} {
		if !strings.Contains(view, want) {
			t.Fatalf("stream missing %q", want)
		}
	}
	if m.scheduleStream() != nil {
		t.Fatal("idle stream re-read unchanged files")
	}
	m.file = 2
	m.pickFile()
	if m.diffAnchor().path != "c.txt" || !strings.Contains(strings.Join(m.diffLines(12), "\n"), "untracked edit") {
		t.Fatal("file click did not land on real diff")
	}
}

func TestStreamResizeKeepsFileAndOffset(t *testing.T) {
	m := streamModel()
	m.file = 2
	m.pickFile()
	m.scroll += 3
	anchor := m.diffAnchor()
	next, _ := m.Update(tea.WindowSizeMsg{Width: 65, Height: 25})
	got := next.(model)
	if after := got.diffAnchor(); after.path != anchor.path || after.line != anchor.line || anchor.line < 0 {
		t.Fatalf("narrow layout moved reader: %+v -> %+v", anchor, after)
	}
	for _, line := range strings.Split(got.View().Content, "\n") {
		if ansi.StringWidth(line) > 65 {
			t.Fatal("stream overflows narrow pane")
		}
	}
}

func BenchmarkDiffStreamView(b *testing.B) {
	m := streamModel()
	m.diff.Text = "@@ -1,100 +1,100 @@\n" + strings.Repeat("-an old line with some words\n", 100) + strings.Repeat("+a new line with some words\n", 100)
	seedStream(&m)
	for i := 3; i < 64; i++ {
		section := m.stream[0]
		section.key.path = fmt.Sprintf("file-%d.txt", i)
		m.stream = append(m.stream, section)
	}
	b.ResetTimer()
	for b.Loop() {
		_ = m.diffLines(25)
	}
}

func TestPausedStreamStillAllowsExplicitNavigation(t *testing.T) {
	m := streamModel()
	m.stream[2].ready = false
	m.paused = true
	if m.scheduleStream() != nil {
		t.Fatal("pause scheduled automatic preview reads")
	}
	m.file = 2
	if m.pickFile() == nil || m.loadingKey.path != "sub/c.txt" {
		t.Fatal("explicit navigation cannot inspect files while paused")
	}
	cancelModel(m)
}

func TestStreamMouseFoldUsesWindowOffsetInLaterFile(t *testing.T) {
	m := streamModel()
	text := "@@ -1,30 +1,30 @@\n" + strings.Repeat(" context\n", 30)
	s := &m.stream[1]
	s.diff = monitor.Diff{Text: text}
	s.prepared = prepareDiff(text, "b.txt")
	s.heights = [4]int{}
	m.file = 1
	m.pickFile()
	m.scroll += 3
	p := m.geometry()[2]
	rows, scroll := m.diffViewportRows(p.h)
	start, pinned := diffViewport(rows, scroll, p.h)
	at := -1
	for i := start; i < len(rows) && i-start+len(pinned) < p.h; i++ {
		if rows[i].fold {
			at = i
			break
		}
	}
	if at < 0 {
		t.Fatal("fixture has no visible fold")
	}
	next, _ := m.Update(tea.MouseClickMsg{X: p.x + 3, Y: p.y + len(pinned) + at - start, Button: tea.MouseLeft})
	got := next.(model)
	if !got.unfold || got.diffAnchor().path != "b.txt" {
		t.Fatal("fold click in a later file used the wrong stream offset")
	}
}

func TestStreamJumpPrioritizesSelectedFileOverPendingNeighbor(t *testing.T) {
	m := streamModel()
	m.stream[0].ready, m.stream[1].ready = false, false
	m.scheduleStream()
	previous := m.generation
	if m.loadingKey.path != "a.txt" {
		t.Fatal("fixture loaded wrong file")
	}
	m.file = 1
	m.pickFile()
	defer cancelModel(m)
	if m.loadingKey.path != "b.txt" || m.generation == previous {
		t.Fatal("selected file was blocked behind a neighbor preview")
	}
	next, _ := m.Update(diffMsg{generation: previous, key: m.stream[0].key, diff: monitor.Diff{Text: "stale"}})
	got := next.(model)
	if got.stream[0].ready || got.diffAnchor().path != "b.txt" {
		t.Fatal("canceled completion changed the selected stream")
	}
}

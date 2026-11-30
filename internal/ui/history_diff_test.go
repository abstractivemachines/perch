package ui

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/abstractivemachines/branchwatch/internal/monitor"
	"github.com/charmbracelet/x/ansi"
)

func historyDiffFixture(t *testing.T) model {
	t.Helper()
	root := t.TempDir()
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(root, "absent-config"))
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, path), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-b", "main")
	git("config", "user.email", "history@example.invalid")
	git("config", "user.name", "History Test")
	for _, name := range []string{"staged.txt", "working.txt", "deleted.txt", "renamed.txt", "clean.txt"} {
		write(name, "baseline\n")
	}
	git("add", ".")
	git("commit", "-m", "baseline")
	write("staged.txt", "staged edit\n")
	git("add", "staged.txt")
	write("working.txt", "working edit\n"+strings.Repeat("more edits\n", 100))
	write("untracked.txt", "untracked edit\n")
	if err := os.Remove(filepath.Join(root, "deleted.txt")); err != nil {
		t.Fatal(err)
	}
	git("mv", "renamed.txt", "moved.txt")
	m := testModel()
	m.opts = Options{Paths: []string{root}, Workers: 1, Offline: true}
	m.snapshot = monitor.Refresh(m.ctx, m.opts.Paths, nil, 1, monitor.Identity{}, nil)
	m.history, m.scope, m.scopeSelected = true, "all", true
	m.clock = time.Now()
	m.historyRecords = map[string]activityRecord{}
	m.rebuildRows()
	repo := m.snapshot.Repositories[0]
	for _, name := range []string{"staged.txt", "working.txt", "deleted.txt", "moved.txt", "untracked.txt", "clean.txt"} {
		r := activityRecord{RepoKey: repoKey(repo), RepoPath: root, RepoName: "fixture", Group: "owned", Worktree: root, Branch: "main", TreeKind: "main", File: name, Action: "edited", At: m.clock.Add(-time.Minute)}
		m.historyRecords[r.key()] = r
	}
	expandHistoryDirectories(&m)
	return m
}

func selectHistoryPreviewFile(t *testing.T, m *model, file string, mouse bool) tea.Cmd {
	t.Helper()
	m.historyPreview.focused = false
	found := false
	for i, row := range m.historyRows() {
		if row.record.File == file {
			m.historyIndex, found = i, true
			break
		}
	}
	if !found {
		t.Fatalf("file %s not in history", file)
	}
	var message tea.Msg = tea.KeyPressMsg{Code: tea.KeyEnter}
	if mouse {
		p := m.historyGeometry()[0]
		message = tea.MouseClickMsg{X: p.x + 10, Y: p.y + m.historyIndex - m.historyStart(), Button: tea.MouseLeft}
	}
	next, cmd := m.update(message)
	*m = next.(model)
	return cmd
}

func finishHistoryDiff(t *testing.T, m *model, cmd tea.Cmd) {
	t.Helper()
	if cmd == nil {
		t.Fatal("history selection did not request a diff")
	}
	msg := cmd().(historyDiffMsg)
	if msg.err != nil {
		t.Fatal(msg.err)
	}
	next, _ := m.Update(msg)
	*m = next.(model)
}

func TestHistoryPreviewReadsRealGitAndKeepsDashboardSelection(t *testing.T) {
	base := historyDiffFixture(t)
	for _, mouse := range []bool{false, true} {
		for _, tc := range []struct {
			file, patch string
			staged      bool
		}{
			{"staged.txt", "+staged edit", true},
			{"working.txt", "+working edit", false},
			{"deleted.txt", "-baseline", false},
			{"untracked.txt", "+untracked edit", false},
			{"moved.txt", "rename from renamed.txt", true},
		} {
			m := base
			m.scope, m.filter, m.linkedOnly = "owned", "conflicts", true
			finishHistoryDiff(t, &m, selectHistoryPreviewFile(t, &m, tc.file, mouse))
			p := m.historyPreview
			if !m.history || p.section.key.path != tc.file || p.section.key.staged != tc.staged || !strings.Contains(p.section.diff.Text, tc.patch) {
				t.Fatalf("mouse=%v file=%s wrong preview: %+v", mouse, tc.file, p)
			}
			if m.worktree != base.worktree || m.file != base.file || m.focus != base.focus || m.diff.Text != base.diff.Text || m.filter != "conflicts" || !m.linkedOnly || m.scope != "owned" {
				t.Fatal("history preview changed the live dashboard selection or filters")
			}
			view := ansi.Strip(m.View().Content)
			if !strings.Contains(view, "HISTORY") || !strings.Contains(view, "DIFF") || !strings.Contains(view, tc.file) {
				t.Fatal("history and selected diff are not visible together")
			}
			cancelModel(m)
		}
	}
}

func TestHistoryPreviewStaleLoadsAndClose(t *testing.T) {
	m := historyDiffFixture(t)
	first := selectHistoryPreviewFile(t, &m, "working.txt", false)
	second := selectHistoryPreviewFile(t, &m, "staged.txt", true)
	if first == nil || second == nil {
		// Calling a nil command panicked and aborted the rest of the package.
		t.Fatal("history selection did not request a diff")
	}
	stale := first().(historyDiffMsg)
	finishHistoryDiff(t, &m, second)
	next, _ := m.Update(stale)
	m = next.(model)
	if m.historyPreview.section.key.path != "staged.txt" || !strings.Contains(m.historyPreview.section.diff.Text, "+staged edit") {
		t.Fatal("old load replaced the newly selected file")
	}
	pending := selectHistoryPreviewFile(t, &m, "working.txt", false)
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = next.(model)
	if !m.history || m.historyPreview.record.File != "" || m.cancelHistoryDiff != nil {
		t.Fatal("Escape did not close just the preview")
	}
	next, _ = m.Update(pending())
	m = next.(model)
	if m.historyPreview.record.File != "" {
		t.Fatal("closed preview reopened when its read completed")
	}
	cancelModel(m)
}

func TestHistoryPreviewKeysMouseGeometryAndResize(t *testing.T) {
	m := historyDiffFixture(t)
	finishHistoryDiff(t, &m, selectHistoryPreviewFile(t, &m, "working.txt", false))
	defer func() { cancelModel(m) }()
	index := m.historyIndex
	next, _ := m.Update(tea.KeyPressMsg{Code: 'j'})
	m = next.(model)
	if m.historyPreview.scroll == 0 || m.historyIndex != index {
		t.Fatal("diff navigation moved the history selection")
	}
	p := m.historyGeometry()[1]
	before := m.historyPreview.scroll
	next, _ = m.Update(tea.MouseWheelMsg{X: p.x + 3, Y: p.y + 3, Button: tea.MouseWheelDown})
	m = next.(model)
	if m.historyPreview.scroll <= before || m.historyIndex != index {
		t.Fatal("wheel over preview moved history instead of diff")
	}
	next, _ = m.Update(tea.MouseWheelMsg{X: p.x + 3, Y: p.y + 3, Button: tea.MouseWheelRight})
	m = next.(model)
	if m.historyPreview.horizontal == 0 {
		t.Fatal("horizontal wheel did not pan preview")
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: 'h'})
	m = next.(model)
	if m.historyPreview.focused || m.historyWindow() != 12 {
		t.Fatal("left navigation changed time window instead of focusing history")
	}
	p = m.historyGeometry()[0]
	next, _ = m.Update(tea.MouseWheelMsg{X: p.x + 3, Y: p.y + 2, Button: tea.MouseWheelUp})
	m = next.(model)
	if m.historyIndex == index || m.historyPreview.record.File != "working.txt" {
		t.Fatal("history wheel did not navigate independently")
	}
	for _, width := range []int{60, 80, 110, 180, 240} {
		for _, height := range []int{12, 20, 40} {
			next, _ = m.Update(tea.WindowSizeMsg{Width: width, Height: height})
			m = next.(model)
			lines := strings.Split(m.View().Content, "\n")
			if len(lines) != height {
				t.Fatal("history preview height overflow")
			}
			for _, line := range lines {
				if ansi.StringWidth(line) > width {
					t.Fatal("history preview width overflow")
				}
			}
		}
	}
}

func TestHistoryPreviewCleanFilesRefreshAndScope(t *testing.T) {
	m := historyDiffFixture(t)
	if cmd := selectHistoryPreviewFile(t, &m, "clean.txt", false); cmd != nil || !strings.Contains(m.historyPreview.message, "No current diff") || !m.history {
		t.Fatal("clean file did not explain its unavailable diff beside history")
	}
	finishHistoryDiff(t, &m, selectHistoryPreviewFile(t, &m, "working.txt", false))
	path := filepath.Join(m.historyPreview.record.Worktree, "working.txt")
	if err := os.WriteFile(path, []byte("newer working edit\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if cmd := m.reconcileHistoryPreview(refreshMsg{result: monitor.RefreshResult{Worktrees: []string{"/unrelated"}}}); cmd != nil {
		t.Fatal("unrelated refresh reread history diff")
	}
	finishHistoryDiff(t, &m, m.reconcileHistoryPreview(refreshMsg{result: monitor.RefreshResult{Worktrees: []string{m.historyPreview.record.Worktree}, Files: []string{path}}}))
	if !strings.Contains(m.historyPreview.section.diff.Text, "+newer working edit") {
		t.Fatal("relevant file event left stale history diff")
	}
	m.scope = "excluded"
	m.reconcileHistoryPreview(ageMsg(m.clock))
	if m.historyPreview.record.File != "" || m.cancelHistoryDiff != nil {
		t.Fatal("preview survived moving outside its ownership scope")
	}
	cancelModel(m)
}

func TestHistoryPreviewModesAndCommittedFile(t *testing.T) {
	m := historyDiffFixture(t)
	finishHistoryDiff(t, &m, selectHistoryPreviewFile(t, &m, "staged.txt", false))
	next, cmd := m.update(tea.KeyPressMsg{Code: 's'})
	m = next.(model)
	finishHistoryDiff(t, &m, cmd)
	if m.historyPreview.section.key.staged || m.historyPreview.section.diff.Text != "" {
		t.Fatal("comparison switch retained the staged patch")
	}
	next, cmd = m.update(tea.KeyPressMsg{Code: 's'})
	m = next.(model)
	finishHistoryDiff(t, &m, cmd)
	if !m.historyPreview.section.key.staged || !strings.Contains(m.historyPreview.section.diff.Text, "+staged edit") {
		t.Fatal("comparison switch did not restore the staged patch")
	}
	root := m.historyPreview.record.Worktree
	commit := exec.Command("git", "-C", root, "commit", "-m", "commit staged changes")
	if out, err := commit.CombinedOutput(); err != nil {
		t.Fatalf("commit: %v %s", err, out)
	}
	snapshot := monitor.Refresh(m.ctx, m.opts.Paths, nil, 1, monitor.Identity{}, nil)
	next, _ = m.Update(snapshotMsg(snapshot))
	m = next.(model)
	if !m.history || !strings.Contains(m.historyPreview.message, "No current diff") || m.historyPreview.section.diff.Text != "" || m.cancelHistoryDiff != nil {
		t.Fatal("committed file kept displaying its stale patch")
	}
	cancelModel(m)
}

func TestHistoryPreviewWaitsForLiveStateAndExpires(t *testing.T) {
	m := historyDiffFixture(t)
	m.snapshot.Cached = true
	if cmd := selectHistoryPreviewFile(t, &m, "staged.txt", false); cmd != nil || !strings.Contains(m.historyPreview.message, "loading") {
		t.Fatal("cached inventory launched a preview before live verification")
	}
	m.snapshot.Cached = false
	finishHistoryDiff(t, &m, m.reconcileHistoryPreview(snapshotMsg(m.snapshot)))
	if !m.historyPreview.section.ready {
		t.Fatal("live verification did not load the selected file")
	}
	m.clock = m.historyPreview.record.At.Add(12 * time.Hour)
	m.reconcileHistoryPreview(ageMsg(m.clock))
	if m.historyPreview.record.File != "" {
		t.Fatal("history preview outlived its selected window")
	}
	cancelModel(m)
}

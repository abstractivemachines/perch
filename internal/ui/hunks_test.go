package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/abstractivemachines/branchwatch/internal/monitor"
	"github.com/charmbracelet/x/ansi"
)

const hunkFixture = "@@ -1,2 +1,2 @@\n-old\n+new\n context\n@@ -40,1 +40,2 @@\n other\n+added\n@@ -90,2 +91,1 @@\n-deleted\n last\n"

func TestHunkDirectionsAndContentFingerprints(t *testing.T) {
	p := prepareDiff(hunkFixture, "file.txt")
	if len(p.hunks) != 3 {
		t.Fatalf("missing hunks: %+v", p.hunks)
	}
	for i, arrow := range []string{"◀━▶", "━━▶", "◀━━"} {
		gutter := ansi.Strip(p.hunks[i].gutter())
		if !strings.HasPrefix(gutter, "│"+arrow+" ") {
			t.Fatalf("hunk %d has incorrect direction", i)
		}
		details := ansi.Strip(p.hunks[i].details(" ", "", diffGutterWidth))
		want := fmt.Sprintf("│+%d −%d│", p.hunks[i].added, p.hunks[i].deleted)
		if details != want || strings.ContainsAny(gutter, "+−") {
			t.Fatalf("counts did not move to their own compact row: %q / %q", gutter, details)
		}
		if strings.Contains(gutter, "  ") {
			t.Fatalf("hunk fields retained artificial spacing: %q", gutter)
		}
	}
	shifted := strings.ReplaceAll(hunkFixture, "@@ -40,1 +40,2 @@", "@@ -43,1 +44,2 @@ functionName")
	shifted = strings.ReplaceAll(shifted, " other\n", " different context\n")
	q := prepareDiff(shifted, "file.txt")
	for i := range p.hunks {
		if p.hunks[i].fingerprint != q.hunks[i].fingerprint {
			t.Fatal("range/context shift changed the hunk fingerprint")
		}
	}
	before := prepareDiff("@@ -1 +1 @@\n-same\n\\ No newline at end of file\n+same\n", "")
	after := prepareDiff("@@ -1 +1 @@\n-same\n+same\n\\ No newline at end of file\n", "")
	if before.hunks[0].fingerprint == after.hunks[0].fingerprint {
		t.Fatal("newline-only changes were conflated")
	}
}

func TestHunkActivityOnlyMarksChangedContentAndSurvivesLineShifts(t *testing.T) {
	m := testModel()
	key := diffKey{worktree: "/repo", path: "file.txt"}
	m.observeHunks(key, prepareDiff(hunkFixture, ""))
	for _, hunk := range m.hunkHistory[key].hunks {
		if !hunk.at.IsZero() {
			t.Fatal("first view invented hunk activity")
		}
	}
	before := m.hunkHistory
	changed := strings.Replace(hunkFixture, "+new\n", "+newer\n", 1)
	m.observeHunks(key, prepareDiff(changed, ""))
	first := m.hunkHistory[key].hunks[0].at
	if first.IsZero() || !m.hunkHistory[key].hunks[1].at.IsZero() || !m.hunkHistory[key].hunks[2].at.IsZero() || !before[key].hunks[0].at.IsZero() {
		t.Fatal("activity contaminated unchanged hunks or the previous model")
	}
	m.observeHunks(key, prepareDiff(strings.ReplaceAll(changed, "@@ -1,2 +1,2 @@", "@@ -5,2 +8,2 @@"), ""))
	if m.hunkHistory[key].hunks[0].at != first {
		t.Fatal("unchanged hunk's age reset after a line shift")
	}
	for _, other := range []diffKey{
		{worktree: "/elsewhere", path: key.path}, {worktree: key.worktree, path: "other.txt"},
		{worktree: key.worktree, path: key.path, staged: true},
		{worktree: key.worktree, path: key.path, original: "old.txt"},
		{worktree: key.worktree, path: key.path, kind: "untracked"},
	} {
		m.observeHunks(other, prepareDiff(changed, ""))
		if !m.hunkHistory[other].hunks[0].at.IsZero() {
			t.Fatal("another comparison inherited hunk activity")
		}
	}
	m.ageRunning = true
	next, cmd := m.Update(ageMsg(first.Add(time.Minute)))
	m = next.(model)
	if cmd == nil || m.busy || m.activityTimeLabel(first) != "1m ago" {
		t.Fatal("hunk clock failed to age independently of filesystem activity")
	}
	if _, ok := cmd().(ageMsg); !ok {
		t.Fatal("hunk clock scheduled work other than presentation aging")
	}
	next, cmd = m.Update(ageMsg(first.Add(activityWindow)))
	if cmd != nil || next.(model).ageRunning || next.(model).activityTimeLabel(first) != "" {
		t.Fatal("hunk activity did not expire and stop its timer")
	}
}

func TestHunkHistoryHandlesDuplicatesAndBoundsMemory(t *testing.T) {
	m := testModel()
	key := diffKey{worktree: "/repo", path: "file.txt"}
	hunk := "@@ -0,0 +1 @@\n+same\n"
	m.observeHunks(key, prepareDiff(hunk+hunk, ""))
	m.observeHunks(key, prepareDiff(hunk+hunk+hunk, ""))
	history := m.hunkHistory[key]
	if !history.hunks[0].at.IsZero() || !history.hunks[1].at.IsZero() || history.hunks[2].at.IsZero() {
		t.Fatal("duplicate matching did not consume individual prior hunks")
	}
	p := prepareDiff(strings.Repeat(hunk, 100), "")
	for i := 0; i < diffHistoryLimit+5; i++ {
		m.observeHunks(diffKey{worktree: "/repo", path: fmt.Sprint(i)}, p)
	}
	count := 0
	for _, history := range m.hunkHistory {
		count += len(history.hunks)
	}
	if len(m.hunkHistory) > diffHistoryLimit || count > diffHunkLimit {
		t.Fatal("hunk history grew past its memory budget")
	}
	m.observeHunks(key, &preparedDiff{hunks: make([]diffHunk, diffHunkLimit+1)})
	if _, ok := m.hunkHistory[key]; ok {
		t.Fatal("oversized comparison retained an incomplete baseline")
	}
	m = testModel()
	for i := 0; i < diffHistoryLimit+5; i++ {
		m.observeHunks(diffKey{worktree: "/repo", path: fmt.Sprint(i)}, &preparedDiff{})
	}
	if len(m.hunkHistory) != diffHistoryLimit {
		t.Fatal("empty comparison histories exceeded the file limit")
	}
}

func TestHunkResultsIgnoreStaleFailedAndIncompleteDiffs(t *testing.T) {
	m := testModel()
	key := diffKey{worktree: "/repo", path: "file.txt"}
	initial := prepareDiff(hunkFixture, "")
	changedText := strings.Replace(hunkFixture, "+new\n", "+changed\n", 1)
	changed := prepareDiff(changedText, "")
	m.observeHunks(key, initial)
	m.generation = 4
	for _, message := range []diffMsg{
		{generation: 3, key: key, prepared: changed},
		{generation: 4, key: key, prepared: changed, err: errors.New("failed read")},
		{generation: 4, key: key, prepared: changed, diff: monitor.Diff{Truncated: true}},
		{generation: 4, key: key, prepared: changed, diff: monitor.Diff{Binary: true}},
	} {
		next, _ := m.Update(message)
		m = next.(model)
		if m.hunkHistory[key].hunks[0].fingerprint != initial.hunks[0].fingerprint {
			t.Fatal("unreliable diff replaced the observation baseline")
		}
	}
	m.snapshot.Cached = true
	m.observeHunks(key, changed)
	if m.hunkHistory[key].hunks[0].fingerprint != initial.hunks[0].fingerprint {
		t.Fatal("cached data became a live hunk baseline")
	}
	m.snapshot.Cached, m.paused = false, true
	m.observeHunks(key, changed)
	if !m.hunkHistory[key].hunks[0].at.IsZero() {
		t.Fatal("paused browsing reported activity")
	}
}

func TestHunkGutterWidthsPinnedHeadersAndMouseFolds(t *testing.T) {
	m := testModel()
	m.full, m.focus, m.generation = true, 2, 1
	key := diffKey{worktree: "/repo", path: "file.txt"}
	text := "@@ -1,10 +1,10 @@\n-old\n+new\n" + strings.Repeat(" context\n", 8)
	m.observeHunks(key, prepareDiff(text, ""))
	text = strings.Replace(text, "+new\n", "+changed\n", 1)
	next, cmd := m.Update(diffMsg{generation: 1, key: key, prepared: prepareDiff(text, ""), diff: monitor.Diff{Text: text}})
	m = next.(model)
	if cmd == nil || !m.ageRunning {
		t.Fatal("newly changed diff did not start activity aging")
	}
	for _, width := range []int{60, 80, 110, 160} {
		for _, split := range []bool{false, true} {
			m.width, m.split = width, split
			rows := m.renderRows()
			for _, row := range rows {
				line := renderDiffRow(row, m.diffWidth())
				if ansi.StringWidth(line) != m.diffWidth() {
					t.Fatalf("diff gutter overflow at width %d: %q", width, line)
				}
				if row.hunk || row.hunkDetails {
					gutterWidth := row.gutterSize(m.diffWidth())
					start := 0
					if row.split {
						start = (m.diffWidth() - gutterWidth) / 2
					}
					gutter := ansi.Cut(ansi.Strip(line), start, start+gutterWidth)
					arrow := "◀━▶"
					if m.diffWidth() < 120 {
						arrow = "↔"
					}
					wants := []string{arrow, "CHANGED"}
					if row.hunkDetails {
						wants = []string{"●", "0s", "+1", "−1"}
					}
					for _, want := range wants {
						if !strings.Contains(gutter, want) {
							t.Fatalf("hunk status %q not inside the fixed gutter: %q", want, gutter)
						}
					}
					if !strings.HasPrefix(gutter, "│") || !strings.HasSuffix(gutter, "│") {
						t.Fatalf("hunk status does not share one border: %q", gutter)
					}
					if (row.hunk && strings.Contains(gutter, "+1")) || (row.hunkDetails && strings.Contains(gutter, "CHANGED")) {
						t.Fatalf("hunk label and counts were not stacked: %q", gutter)
					}
					outside := ansi.Cut(ansi.Strip(line), 0, start) + ansi.Cut(ansi.Strip(line), start+gutterWidth, m.diffWidth())
					if strings.Contains(outside, "CHANGED") {
						t.Fatal("hunk label leaked into a code pane")
					}
				}
			}
			m.scroll = 0
			lines := m.diffLines(20)
			if strings.Count(strings.Join(lines, "\n"), "@@ -1,10") != 1 {
				t.Fatal("pinned hunk header appeared twice")
			}
			m.scroll = 1
			pinned := m.diffLines(5)
			if !strings.Contains(pinned[0], "CHANGED") || !strings.Contains(pinned[1], "●") || !strings.Contains(pinned[1], "0s") {
				t.Fatal("scrolled hunk lost its pinned status")
			}
			for _, scroll := range []int{0, 1, 2, 3} {
				m.scroll, m.unfold = scroll, false
				p := m.geometry()[2]
				found := false
				for y, line := range m.diffLines(p.h) {
					if strings.Contains(line, "unchanged lines") {
						clicked := clickAt(m, p.x+4, p.y+y)
						if !clicked.unfold {
							t.Fatal("gutter/header layout displaced the fold mouse target")
						}
						found = true
					}
				}
				if !found {
					t.Fatal("fixture did not expose its fold")
				}
			}
		}
	}
	// Scrolling horizontally changes only code, never the hunk status column.
	m.width, m.split, m.horizontal = 160, true, 12
	pinned := m.diffLines(5)
	if !strings.Contains(ansi.Strip(pinned[0]), "◀━▶ CHANGED") || !strings.Contains(ansi.Strip(pinned[1]), "● +1 −1 0s") {
		t.Fatal("horizontal scrolling moved the pinned hunk status")
	}
	narrow := ansi.Strip(renderDiffRow(m.renderRows()[1], 10))
	if ansi.StringWidth(narrow) != 10 || !strings.HasPrefix(narrow, "│● ") || !strings.HasSuffix(narrow, "│") {
		t.Fatalf("narrow status block lost its closing border: %q", narrow)
	}
	// A short pane must still expose code instead of filling with pinned rows.
	m.horizontal = 0
	for _, height := range []int{1, 2, 3} {
		m.scroll = 2
		lines := m.diffLines(height)
		if len(lines) != height || !strings.Contains(ansi.Strip(lines[height-1]), "changed") {
			t.Fatalf("height %d hid the first code row behind pinned status: %q", height, lines)
		}
		if height > 1 && !strings.Contains(lines[0], "CHANGED") {
			t.Fatalf("height %d lost its pinned label", height)
		}
		if height == 3 && !strings.Contains(lines[1], "●") {
			t.Fatal("three-row pane lost pinned activity")
		}
	}
}

func TestHunkActivityWithRealGitDiffAndStaging(t *testing.T) {
	root := t.TempDir()
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(root, "absent-global"))
	git := func(args ...string) {
		t.Helper()
		command := exec.Command("git", append([]string{"-C", root, "-c", "user.name=Test", "-c", "user.email=test@example.invalid"}, args...)...)
		if out, err := command.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	git("init", "-b", "main")
	lines := make([]string, 100)
	for i := range lines {
		lines[i] = fmt.Sprintf("original line %03d", i)
	}
	write := func() {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, "file.txt"), []byte(strings.Join(lines, "\n")+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write()
	git("add", "file.txt")
	git("commit", "-m", "Baseline")
	lines[4], lines[85] = "first changed block", "second changed block"
	write()
	m := testModel()
	m.ctx = context.Background()
	m.snapshot.Repositories[0].Worktrees[0].Path = root
	defer func() { cancelModel(m) }()
	load := func(reset bool) {
		t.Helper()
		command := m.loadDiff(reset)
		if command == nil {
			t.Fatal("missing diff command")
		}
		message := command().(diffMsg)
		if message.err != nil {
			t.Fatal(message.err)
		}
		next, _ := m.Update(message)
		m = next.(model)
	}
	load(true)
	if len(m.prepared.hunks) != 2 || m.hasRecentActivity() {
		t.Fatal("real Git diff did not establish two quiet hunks")
	}
	lines[4] = "first block edited again"
	write()
	load(false)
	history := m.hunkHistory[m.diffKey]
	if len(history.hunks) != 2 || history.hunks[0].at.IsZero() || !history.hunks[1].at.IsZero() {
		t.Fatal("real Git edit did not isolate the changed hunk")
	}
	git("add", "file.txt")
	m.staged = true
	load(true)
	for _, hunk := range m.hunkHistory[m.diffKey].hunks {
		if !hunk.at.IsZero() {
			t.Fatal("first staged view inherited unstaged activity")
		}
	}
}

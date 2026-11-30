package ui

import (
	tea "charm.land/bubbletea/v2"
	"fmt"
	"github.com/abstractivemachines/branchwatch/internal/monitor"
	"strings"
	"testing"
	"time"
)

func TestReviewHunkJumpDuplicate(t *testing.T) {
	m := streamModel()
	m.focus = 2
	before := strings.Join(m.diffLines(12), "\n")
	next, _ := m.Update(tea.KeyPressMsg{Code: 'n'})
	got := next.(model)
	t.Logf("n scroll %d -> %d, equal viewport=%t", m.scroll, got.scroll, before == strings.Join(got.diffLines(12), "\n"))
	if before == strings.Join(got.diffLines(12), "\n") {
		t.Fatal("n did not move visible viewport")
	}
}
func reviewHeavyStream(lines, files int) model {
	m := streamModel()
	m.focus = 2
	m.split = false
	patch := "@@ -0,0 +1," + fmt.Sprint(lines) + " @@\n" + strings.Repeat("+a short added line\n", lines)
	prepared := prepareDiff(patch, "a.txt")
	heights := [4]int{}
	for shape := range heights {
		heights[shape] = len(prepared.plans[shape].rows)
	}
	m.stream = nil
	for i := 0; i < files; i++ {
		m.stream = append(m.stream, diffSection{key: diffKey{worktree: "/repo", path: fmt.Sprintf("file-%d.txt", i)}, change: monitor.Change{Path: fmt.Sprintf("file-%d.txt", i)}, diff: monitor.Diff{Text: patch}, prepared: prepared, ready: true, heights: heights})
	}
	m.syncDiffSelection()
	return m
}
func BenchmarkReviewHunkNavigationCachedFiles(b *testing.B) {
	for _, files := range []int{1, 16} {
		b.Run(fmt.Sprint(files), func(b *testing.B) {
			m := reviewHeavyStream(20000, files)
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				next, _ := m.Update(tea.KeyPressMsg{Code: 'n'})
				_ = next
			}
		})
	}
}
func BenchmarkReviewHistoryKey(b *testing.B) {
	for _, count := range []int{100, 8000} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			m := streamModel()
			m.history = true
			m.historyRecords = map[string]activityRecord{}
			m.snapshot.SchemaVersion = 1
			m.clock = time.Now()
			changes := []monitor.Change{}
			for i := 0; i < count; i++ {
				path := fmt.Sprintf("file-%05d.txt", i)
				changes = append(changes, monitor.Change{Path: path})
				r := activityRecord{RepoKey: "/repo", RepoPath: "/repo", RepoName: "repo", Group: "owned", Worktree: "/repo", File: path, At: m.clock.Add(-time.Hour)}
				m.historyRecords[r.key()] = r
			}
			m.snapshot.Repositories[0].Worktrees[0].Status.Changes = changes
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				next, _ := m.Update(tea.KeyPressMsg{Code: 'j'})
				m = next.(model)
				_ = m.View()
			}
		})
	}
}

func BenchmarkReviewTinyLines(b *testing.B) {
	m := reviewHeavyStream(1, 1)
	patch := "@@ -0,0 +1,170000 @@\n" + strings.Repeat("+x\n", 170000)
	p := prepareDiff(patch, "tiny.txt")
	s := &m.stream[0]
	s.diff.Text = patch
	s.prepared = p
	for shape := range s.heights {
		s.heights[shape] = len(p.plans[shape].rows)
	}
	m.syncDiffSelection()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		m.scroll = 0
		m.scrollDiff(3)
		_ = m.diffLines(25)
	}
}

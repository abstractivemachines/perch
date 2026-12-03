package ui

import (
	"context"
	"maps"
	"path/filepath"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/abstractivemachines/perch/internal/monitor"
)

// A hunk is timed only against an earlier observation of its file's diff, so
// files that change in monitored worktrees are diffed in the background as
// they change, not just the previews on screen. These bounds keep the cost
// proportional to activity: one batch at a time of at most baselineLimit
// diffs, a bounded queue behind it, and a deadline per batch.
const baselineLimit = 32
const baselinePendingLimit = 1024
const baselinePathLimit = 4096
const baselineDeadline = 10 * time.Second

// freshWindow bounds how long a newly changed file waits for its first
// observation to time every hunk; later, its times would mislead.
const freshWindow = time.Minute

type baselineFile struct{ worktree, path string }

type baselineJob struct {
	key    diffKey
	change monitor.Change
	fresh  bool // unchanged in the previous live snapshot, so every hunk is new
}

type baselineResult struct {
	key   diffKey
	hunks []diffHunk
}

type baselineMsg struct {
	queued  time.Time // when the batch's diffs were read
	results []baselineResult
}

// noteBaselinePaths remembers paths with new activity until the next applied
// snapshot says which of them are changed files.
func (m *model) noteBaselinePaths(paths map[string]bool) {
	m.baselinePaths = maps.Clone(m.baselinePaths)
	if m.baselinePaths == nil {
		m.baselinePaths = map[string]bool{}
	}
	for path := range paths {
		if len(m.baselinePaths) >= baselinePathLimit {
			break
		}
		m.baselinePaths[path] = true
	}
}

// queueBaselines adds the changed files among the remembered paths to the
// queue and marks newly changed ones fresh. previous is the snapshot this
// refresh replaced: freshness needs the state before the change.
func (m *model) queueBaselines(previous monitor.Snapshot) tea.Cmd {
	paths := m.baselinePaths
	m.baselinePaths = nil
	if len(paths) != 0 && !m.snapshot.Cached {
		now := m.advanceClock(wallNow())
		m.baselinePending = maps.Clone(m.baselinePending)
		if m.baselinePending == nil {
			m.baselinePending = map[baselineFile]bool{}
		}
		m.freshHunks = maps.Clone(m.freshHunks)
		if m.freshHunks == nil {
			m.freshHunks = map[diffKey]time.Time{}
		}
		maps.DeleteFunc(m.freshHunks, func(_ diffKey, at time.Time) bool { return now.Sub(at) >= freshWindow })
		for _, job := range baselineJobs(previous, m.snapshot, paths, m.filter) {
			file := baselineFile{job.key.worktree, job.key.path}
			if !m.baselinePending[file] && len(m.baselinePending) >= baselinePendingLimit {
				continue
			}
			m.baselinePending[file] = true
			if job.fresh {
				m.freshHunks[job.key] = now
			}
		}
	}
	return m.dispatchBaselines()
}

// dispatchBaselines starts the next batch unless one is running: overlapping
// batches multiply the git processes, and a slower batch could land last.
// Files the diff pane is about to load are left to it; files no longer
// changed leave the queue.
func (m *model) dispatchBaselines() tea.Cmd {
	if m.baselineBusy || len(m.baselinePending) == 0 || m.snapshot.Cached {
		return nil
	}
	shown := map[diffKey]bool{}
	for _, i := range m.wantedDiffSections() {
		shown[m.stream[i].key] = true
	}
	var jobs []baselineJob
	waiting := map[baselineFile]bool{}
	for _, job := range baselineJobs(monitor.Snapshot{}, m.snapshot, nil, m.filter) {
		file := baselineFile{job.key.worktree, job.key.path}
		switch {
		case !m.baselinePending[file] || shown[job.key]:
		case len(jobs) < baselineLimit:
			jobs = append(jobs, job)
		default:
			waiting[file] = true
		}
	}
	m.baselinePending = waiting
	if len(jobs) == 0 {
		return nil
	}
	m.baselineBusy = true
	ctx, queued := m.ctx, m.advanceClock(wallNow())
	return func() tea.Msg { return readBaselines(ctx, queued, jobs) }
}

// baselineJobs lists the changed files in monitored worktrees, only those at
// paths when paths is not nil. Keys follow the diff pane's default side for
// the filter, or a baseline would land in a comparison the pane never shows;
// a manual s toggle is not seen.
func baselineJobs(previous, next monitor.Snapshot, paths map[string]bool, filter string) []baselineJob {
	before := map[string]map[string]bool{}
	if !previous.Cached && previous.SchemaVersion != 0 {
		for _, repo := range previous.Repositories {
			if repo.InventoryOnly {
				continue
			}
			for _, w := range repo.Worktrees {
				if w.Status == nil || w.Error != "" {
					continue
				}
				changed := map[string]bool{}
				for _, c := range w.Status.Changes {
					changed[c.Path] = true
				}
				before[w.Path] = changed
			}
		}
	}
	var jobs []baselineJob
	for _, repo := range next.Repositories {
		if repo.InventoryOnly || repo.CommonDir == "" || len(repo.Errors) != 0 {
			continue
		}
		for _, w := range repo.Worktrees {
			if w.Status == nil || w.Error != "" {
				continue
			}
			changed, seen := before[w.Path]
			for _, c := range changesOf(w) {
				// A collapsed untracked directory has no single diff, and the
				// staged filter shows no file without a staged side.
				if strings.HasSuffix(c.Path, "/") || (paths != nil && !paths[filepath.Join(w.Path, c.Path)]) {
					continue
				}
				if filter == "staged" && (c.Index == "." || c.Index == "?" || c.Kind == "conflict") {
					continue
				}
				key := diffKey{worktree: w.Path, path: c.Path, original: c.Original, kind: c.Kind, staged: defaultStaged(c, filter)}
				// A renamed file's old hunks are not new if it was changed before.
				fresh := seen && !changed[c.Path] && (c.Original == "" || !changed[c.Original])
				jobs = append(jobs, baselineJob{key: key, change: c, fresh: fresh})
			}
		}
	}
	return jobs
}

func readBaselines(ctx context.Context, queued time.Time, jobs []baselineJob) tea.Msg {
	ctx, cancel := context.WithTimeout(ctx, baselineDeadline)
	defer cancel()
	msg := baselineMsg{queued: queued}
	for _, job := range jobs {
		if ctx.Err() != nil {
			break
		}
		diff, err := monitor.FileDiff(ctx, job.key.worktree, job.change, job.key.staged)
		if err != nil || diff.Truncated || diff.Binary {
			continue
		}
		msg.results = append(msg.results, baselineResult{key: job.key, hunks: hunkFingerprints(diff.Text)})
	}
	return msg
}

// acceptBaselines skips a file observed at or after the batch was read: an
// older diff would restamp its newer hunks as new. That observation already
// used the file's fresh mark.
func (m *model) acceptBaselines(msg baselineMsg) {
	m.baselineBusy = false
	for _, result := range msg.results {
		if history, ok := m.hunkHistory[result.key]; ok && !history.seen.Before(msg.queued) {
			continue
		}
		m.observeHunkList(result.key, result.hunks, msg.queued)
	}
}

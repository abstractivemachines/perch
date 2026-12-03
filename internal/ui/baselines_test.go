package ui

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/abstractivemachines/perch/internal/monitor"
)

func baselineSnapshot(changes map[string][]monitor.Change, inventory ...string) monitor.Snapshot {
	snapshot := monitor.Snapshot{SchemaVersion: 1, Complete: true}
	for path, list := range changes {
		repo := monitor.Repository{Path: path, CommonDir: filepath.Join(path, ".git"), Worktrees: []monitor.Worktree{{Path: path, Status: &monitor.Status{Changes: list}}}}
		for _, other := range inventory {
			repo.InventoryOnly = repo.InventoryOnly || other == path
		}
		snapshot.Repositories = append(snapshot.Repositories, repo)
	}
	return snapshot
}

func edited(path string) monitor.Change {
	return monitor.Change{Path: path, Index: ".", Worktree: "M", Kind: "tracked"}
}

// Only changed files with new activity in live worktrees are diffed, keyed as
// the diff pane keys them; a file clean in the previous live snapshot is fresh.
func TestBaselineJobsPickChangedFilesWithActivity(t *testing.T) {
	staged := monitor.Change{Path: "s.go", Index: "M", Worktree: ".", Kind: "tracked"}
	previous := baselineSnapshot(map[string][]monitor.Change{"/r": {edited("a.go")}, "/o": {edited("x.go")}}, "/o")
	next := baselineSnapshot(map[string][]monitor.Change{"/r": {edited("a.go"), edited("b.go"), edited("c.go"), staged, {Path: "dir/", Index: "?", Worktree: "?", Kind: "untracked"}}, "/o": {edited("x.go")}}, "/o")
	paths := map[string]bool{"/r/a.go": true, "/r/b.go": true, "/r/s.go": true, "/r/dir": true, "/o/x.go": true, "/r": true}
	jobs := baselineJobs(previous, next, paths, "")
	got := map[string]baselineJob{}
	for _, job := range jobs {
		got[job.key.path] = job
	}
	if len(jobs) != 3 || got["a.go"].fresh || !got["b.go"].fresh || !got["s.go"].key.staged || got["b.go"].key.staged || got["b.go"].key.worktree != "/r" {
		t.Fatalf("wrong jobs: %+v", jobs)
	}
	// Without a live previous snapshot nothing is known to be fresh.
	previous.Cached = true
	for _, job := range baselineJobs(previous, next, paths, "") {
		if job.fresh {
			t.Fatalf("fresh without a live previous snapshot: %+v", job)
		}
	}
	// Under the staged filter the pane shows only files with a staged side,
	// keyed by that side.
	if jobs := baselineJobs(previous, next, paths, "staged"); len(jobs) != 1 || jobs[0].key.path != "s.go" || !jobs[0].key.staged {
		t.Fatalf("staged filter: %+v", jobs)
	}
	// A rename is fresh only if its old path was unchanged too.
	renamed := baselineSnapshot(map[string][]monitor.Change{"/r": {{Path: "new.go", Original: "a.go", Index: "R", Worktree: ".", Kind: "rename"}, {Path: "moved.go", Original: "clean.go", Index: "R", Worktree: ".", Kind: "rename"}}})
	previous.Cached = false
	fresh := map[string]bool{}
	for _, job := range baselineJobs(previous, renamed, map[string]bool{"/r/new.go": true, "/r/moved.go": true}, "") {
		fresh[job.key.path] = job.fresh
	}
	if fresh["new.go"] || !fresh["moved.go"] {
		t.Fatalf("rename freshness: %+v", fresh)
	}
	// Repositories and worktrees that failed to read are skipped.
	broken := baselineSnapshot(map[string][]monitor.Change{"/e": {edited("e.go")}, "/n": {edited("n.go")}, "/w": {edited("w.go")}})
	for i := range broken.Repositories {
		switch broken.Repositories[i].Path {
		case "/e":
			broken.Repositories[i].Errors = []string{"unreadable"}
		case "/n":
			broken.Repositories[i].CommonDir = ""
		case "/w":
			broken.Repositories[i].Worktrees[0].Error = "unreadable"
		}
	}
	if jobs := baselineJobs(previous, broken, map[string]bool{"/e/e.go": true, "/n/n.go": true, "/w/w.go": true}, ""); len(jobs) != 0 {
		t.Fatalf("unreadable repositories queued: %+v", jobs)
	}
}

func TestFreshBaselineTimesEveryHunkAndAFirstViewDoesNot(t *testing.T) {
	m := testModel()
	m.clock = time.Now()
	hunks := hunkFingerprints("@@ -1 +1 @@\n-old\n+new\n@@ -9 +9 @@\n-a\n+b\n")
	if len(hunks) != 2 {
		t.Fatalf("hunks: %+v", hunks)
	}
	fresh := diffKey{worktree: "/repo", path: "new.go", kind: "tracked"}
	m.freshHunks = map[diffKey]time.Time{fresh: m.clock}
	m.observeHunkList(fresh, hunks, time.Time{})
	for _, h := range m.hunkHistory[fresh].hunks {
		if h.at.IsZero() {
			t.Fatal("hunk of a newly changed file was not timed")
		}
	}
	first := diffKey{worktree: "/repo", path: "old.go", kind: "tracked"}
	m.observeHunkList(first, hunks, time.Time{})
	for _, h := range m.hunkHistory[first].hunks {
		if !h.at.IsZero() {
			t.Fatal("a first view of an already-changed file was timed")
		}
	}
	if len(m.freshHunks) != 0 {
		t.Fatal("a fresh mark survived its first observation")
	}
}

// One batch runs at a time, at most baselineLimit files, across worktrees;
// the rest wait for the next batch instead of being dropped.
func TestBaselineBatchesRunOneAtATimeAndCarryTheRest(t *testing.T) {
	m := testModel()
	m.clock = time.Now()
	many := map[string][]monitor.Change{}
	m.baselinePending = map[baselineFile]bool{}
	for i := range baselineLimit + 8 {
		root, name := fmt.Sprintf("/w%d", i%2), fmt.Sprintf("f%02d.go", i)
		many[root] = append(many[root], edited(name))
		m.baselinePending[baselineFile{root, name}] = true
	}
	m.snapshot = baselineSnapshot(many)
	if m.dispatchBaselines() == nil || !m.baselineBusy || len(m.baselinePending) != 8 {
		t.Fatalf("first batch: busy=%t waiting=%d", m.baselineBusy, len(m.baselinePending))
	}
	if m.dispatchBaselines() != nil {
		t.Fatal("a second batch started while one was running")
	}
	m.acceptBaselines(baselineMsg{queued: m.clock})
	if m.dispatchBaselines() == nil || len(m.baselinePending) != 0 {
		t.Fatalf("the waiting files were not dispatched: waiting=%d", len(m.baselinePending))
	}
	// Files no longer changed, and files the diff pane is about to load, leave
	// the queue without a background diff.
	m.acceptBaselines(baselineMsg{queued: m.clock})
	m.snapshot = baselineSnapshot(map[string][]monitor.Change{"/w0": {edited("shown.go")}})
	m.stream = []diffSection{{key: diffKey{worktree: "/w0", path: "shown.go", kind: "tracked"}}}
	m.baselinePending = map[baselineFile]bool{{"/w0", "shown.go"}: true, {"/w0", "gone.go"}: true}
	if m.dispatchBaselines() != nil || len(m.baselinePending) != 0 {
		t.Fatalf("shown or vanished files were diffed or kept: %+v", m.baselinePending)
	}
}

// A view after the batch was queued already holds the current hunks; an older
// background diff must not replace them.
func TestBaselinesSkipFilesViewedAfterTheyWereQueued(t *testing.T) {
	m := testModel()
	queued := time.Now()
	m.clock = queued
	key := diffKey{worktree: "/repo", path: "file.txt", kind: "tracked"}
	current := hunkFingerprints("@@ -1 +1 @@\n-old\n+current\n")
	m.hunkHistory = map[diffKey]hunkHistory{key: {seen: queued.Add(time.Second), hunks: []observedHunk{{current[0].fingerprint, queued}}}}
	stale := hunkFingerprints("@@ -1 +1 @@\n-old\n+stale\n")
	m.acceptBaselines(baselineMsg{queued: queued, results: []baselineResult{{key: key, hunks: stale}}})
	if got := m.hunkHistory[key].hunks; len(got) != 1 || got[0].fingerprint != current[0].fingerprint {
		t.Fatal("an older background diff replaced a newer view")
	}
	// A view at the same instant (the clock holds still when the wall clock
	// steps back) is newer too.
	m.hunkHistory[key] = hunkHistory{seen: queued, hunks: m.hunkHistory[key].hunks}
	m.acceptBaselines(baselineMsg{queued: queued, results: []baselineResult{{key: key, hunks: stale}}})
	if got := m.hunkHistory[key].hunks; got[0].fingerprint != current[0].fingerprint {
		t.Fatal("a background diff read at the same instant replaced the view")
	}
	// Read after the last view, the batch applies and is timed when it was
	// read, even if the dashboard paused meanwhile.
	m.hunkHistory[key] = hunkHistory{seen: queued.Add(-time.Second), hunks: m.hunkHistory[key].hunks}
	m.paused = true
	m.acceptBaselines(baselineMsg{queued: queued, results: []baselineResult{{key: key, hunks: stale}}})
	if got := m.hunkHistory[key]; len(got.hunks) != 1 || got.hunks[0].fingerprint != stale[0].fingerprint || !got.hunks[0].at.Equal(queued) || !got.seen.Equal(queued) {
		t.Fatalf("a baseline read after the last view was not applied at its read time: %+v", got)
	}
	// A later batch is judged by when it was read, not when the earlier one landed.
	later := hunkFingerprints("@@ -1 +1 @@\n-old\n+later\n")
	m.clock = queued.Add(time.Minute)
	m.acceptBaselines(baselineMsg{queued: queued.Add(time.Second), results: []baselineResult{{key: key, hunks: later}}})
	if got := m.hunkHistory[key].hunks; got[0].fingerprint != later[0].fingerprint {
		t.Fatal("a later batch was skipped behind an earlier one")
	}
}

// A background baseline and the diff pane must fingerprint a file the same
// way, or the pane's first view would mark every baselined hunk as new.
func TestBackgroundBaselineMatchesTheDiffPane(t *testing.T) {
	root, git := baselineRepo(t)
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("notes.md", "one\n2\nthree\n")
	write("staged.md", "staged\n")
	git("add", "staged.md")
	write("blob.bin", "\x00\x01binary\n")
	jobs := []baselineJob{
		{key: diffKey{worktree: root, path: "notes.md", kind: "tracked"}, change: edited("notes.md")},
		{key: diffKey{worktree: root, path: "staged.md", kind: "tracked", staged: true}, change: monitor.Change{Path: "staged.md", Index: "A", Worktree: ".", Kind: "tracked"}},
		{key: diffKey{worktree: root, path: "blob.bin", kind: "untracked"}, change: monitor.Change{Path: "blob.bin", Index: "?", Worktree: "?", Kind: "untracked"}},
	}
	msg := readBaselines(context.Background(), time.Now(), jobs).(baselineMsg)
	if len(msg.results) != 2 {
		t.Fatalf("want two text baselines and no binary one, got %+v", msg.results)
	}
	for i, result := range msg.results {
		pane := readDiffPreview(context.Background(), 1, jobs[i].key, jobs[i].change)
		if pane.err != nil || result.key != jobs[i].key || len(result.hunks) != 1 || len(pane.prepared.hunks) != 1 || result.hunks[0] != pane.prepared.hunks[0] {
			t.Fatalf("%s: baseline %+v differs from the pane %+v (%v)", jobs[i].key.path, result, pane.prepared, pane.err)
		}
	}
}

func baselineRepo(t *testing.T) (string, func(...string)) {
	t.Helper()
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
	if err := os.WriteFile(filepath.Join(root, "notes.md"), []byte("one\ntwo\nthree\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", ".")
	git("commit", "-m", "init")
	return root, git
}

// collectMsgs runs a command tree, giving each leaf a short deadline so
// commands that wait on a watcher or a tick are skipped.
func collectMsgs(cmd tea.Cmd) []tea.Msg {
	if cmd == nil {
		return nil
	}
	out := make(chan tea.Msg, 1)
	go func() { out <- cmd() }()
	select {
	case msg := <-out:
		if batch, ok := msg.(tea.BatchMsg); ok {
			var all []tea.Msg
			for _, c := range batch {
				all = append(all, collectMsgs(c)...)
			}
			return all
		}
		return []tea.Msg{msg}
	case <-time.After(1500 * time.Millisecond):
		return nil
	}
}

// editThroughUpdate edits notes.md in root and drives Update through the
// filesystem event and the refresh that reports the file changed.
func editThroughUpdate(t *testing.T, m model, root string, repo int) (model, []tea.Msg) {
	t.Helper()
	path := filepath.Join(root, "notes.md")
	if err := os.WriteFile(path, []byte("one\n2\nthree\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	next, _ := m.Update(filesystemMsg{open: true, notice: monitor.Notice{Refresh: true, Paths: []string{path}, Request: monitor.RefreshRequest{Worktrees: []string{root}, Files: []string{path}}}})
	m = next.(model)
	snapshot := copyActivitySnapshot(m.snapshot)
	snapshot.ObservedAt = m.snapshot.ObservedAt.Add(time.Second)
	snapshot.Repositories[repo].Worktrees[0].Status = &monitor.Status{Unstaged: 1, Changes: []monitor.Change{edited("notes.md")}}
	next, cmd := m.Update(refreshMsg{result: monitor.RefreshResult{Snapshot: snapshot}})
	return next.(model), collectMsgs(cmd)
}

// An edit in a worktree that is not on screen is timed through Update:
// filesystem event, applied snapshot, background baseline.
func TestEditInAnotherWorktreeIsTimedThroughUpdate(t *testing.T) {
	other, _ := baselineRepo(t)
	m := testModel()
	m.snapshot.SchemaVersion = 1
	m.snapshot.Repositories[0].CommonDir = "/repo/.git"
	m.snapshot.Repositories = append(m.snapshot.Repositories, monitor.Repository{Path: other, CommonDir: filepath.Join(other, ".git"), Worktrees: []monitor.Worktree{{Path: other, Branch: "main", Status: &monitor.Status{}}}})
	defer func() { cancelModel(m) }()
	m, msgs := editThroughUpdate(t, m, other, 1)
	for _, msg := range msgs {
		if baseline, ok := msg.(baselineMsg); ok {
			next, _ := m.Update(baseline)
			m = next.(model)
		}
	}
	history, ok := m.hunkHistory[diffKey{worktree: other, path: "notes.md", kind: "tracked"}]
	if !ok || len(history.hunks) != 1 || history.hunks[0].at.IsZero() {
		t.Fatalf("newly changed file in another worktree was not timed: %+v ok=%v", history, ok)
	}
}

// A newly changed file on screen is left to the diff pane, and is timed by
// whichever of the pane and a background batch (for a file further down the
// pane) observes it first.
func TestNewlyChangedFileOnScreenIsTimedWhicheverDiffArrivesFirst(t *testing.T) {
	for _, paneFirst := range []bool{false, true} {
		root, _ := baselineRepo(t)
		m := testModel()
		m.snapshot.SchemaVersion = 1
		m.snapshot.Repositories[0] = monitor.Repository{Path: root, CommonDir: filepath.Join(root, ".git"), Worktrees: []monitor.Worktree{{Path: root, Branch: "main", Status: &monitor.Status{}}}}
		queued := m.clock
		m, msgs := editThroughUpdate(t, m, root, 0)
		var pane tea.Msg
		for _, msg := range msgs {
			switch msg.(type) {
			case baselineMsg:
				t.Fatalf("paneFirst=%t: a file the pane is loading got a background diff", paneFirst)
			case diffMsg:
				pane = msg
			}
		}
		if pane == nil {
			if load := m.loadDiff(true); load != nil {
				pane = load()
			}
		}
		jobs := baselineJobs(monitor.Snapshot{}, m.snapshot, nil, m.filter)
		baseline := readBaselines(context.Background(), queued, jobs)
		if pane == nil || len(jobs) != 1 {
			t.Fatalf("paneFirst=%t: pane %v, jobs %+v", paneFirst, pane != nil, jobs)
		}
		order := []tea.Msg{baseline, pane}
		if paneFirst {
			order = []tea.Msg{pane, baseline}
		}
		for _, msg := range order {
			next, _ := m.Update(msg)
			m = next.(model)
		}
		history := m.hunkHistory[diffKey{worktree: root, path: "notes.md", kind: "tracked"}]
		if len(history.hunks) != 1 || history.hunks[0].at.IsZero() {
			t.Fatalf("paneFirst=%t: newly changed file on screen not timed: %+v", paneFirst, history)
		}
		cancelModel(m)
	}
}

// Background baselines fill the comparison budget without evicting the
// selected worktree's comparisons.
func TestBaselinesDoNotEvictTheSelectedWorktree(t *testing.T) {
	m := testModel()
	m.clock = time.Now()
	shown := diffKey{worktree: "/repo", path: "file.txt", kind: "tracked"}
	m.stream = []diffSection{{key: shown}}
	hunks := hunkFingerprints("@@ -1 +1 @@\n-old\n+new\n")
	m.observeHunkList(shown, hunks, time.Time{})
	for i := range diffHistoryLimit + 8 {
		m.clock = m.clock.Add(time.Second)
		m.observeHunkList(diffKey{worktree: "/elsewhere", path: fmt.Sprintf("f%02d.go", i), kind: "tracked"}, hunks, time.Time{})
	}
	if _, ok := m.hunkHistory[shown]; !ok || len(m.hunkHistory) > diffHistoryLimit {
		t.Fatalf("selected comparison evicted or budget exceeded: kept=%t len=%d", ok, len(m.hunkHistory))
	}
}

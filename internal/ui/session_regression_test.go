package ui

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/abstractivemachines/perch/internal/monitor"
)

// finishUIStateSaves runs the saves an action queued, as the program would,
// and fails when the action queued none.
func finishUIStateSaves(t *testing.T, m model) model {
	t.Helper()
	if !m.stateSaving {
		t.Fatal("changed setting did not queue a save")
	}
	for m.stateSaving {
		m.uiStateSaved(mergeAndSaveUIState(m.statePath, m.stateSavingBase, m.stateBase))
	}
	return m
}

func TestStatusFloodIsBoundedAndKeepsOlderHistory(t *testing.T) {
	m := historyFixture(t)
	root := m.current().Path
	repo := m.snapshot.Repositories[0]
	older := activityRecord{RepoKey: repoKey(repo), RepoPath: root, RepoName: "project", Group: "owned", Worktree: root, File: "older.txt", Action: "edited", At: wallNow().Add(-time.Hour)}
	m.historyRecords = map[string]activityRecord{older.key(): older}
	touched := map[string]bool{root: true}
	var changes []monitor.Change
	for i := range 3000 {
		name := fmt.Sprintf("generated/out-%04d.txt", i)
		changes = append(changes, monitor.Change{Path: name, Index: "?", Worktree: "?", Kind: "untracked"})
		touched[filepath.Join(root, name)] = true
	}
	m.snapshot.Repositories[0].Worktrees[0].Status = &monitor.Status{Untracked: len(changes), Changes: changes}
	m.captureHistory(touched, m.snapshot, monitor.Snapshot{})
	files := 0
	for _, r := range m.historyRecords {
		if r.File != "" {
			files++
		}
	}
	if files != historyCaptureLimit+1 {
		t.Fatalf("flood recorded %d files", files)
	}
	if _, kept := m.historyRecords[older.key()]; !kept {
		t.Fatal("flood evicted older history")
	}
	summary := m.historyRecords[activityRecord{RepoKey: older.RepoKey, Worktree: root}.key()]
	if summary.Action != fmt.Sprintf("updated · %d more changed paths not recorded", 3000-historyCaptureLimit) {
		t.Fatalf("worktree summary %q", summary.Action)
	}
}

// The previous snapshot's pass sees the same paths again; it must not replace
// a fully recorded worktree's row with a "not recorded" summary.
func TestFloodSummaryComesOnlyFromTheNewerSnapshot(t *testing.T) {
	m := historyFixture(t)
	root := m.current().Path
	quiet := filepath.Join(root, ".worktrees", "quiet")
	if err := os.MkdirAll(quiet, 0700); err != nil {
		t.Fatal(err)
	}
	touched := map[string]bool{root: true, quiet: true}
	var changes []monitor.Change
	for i := range historyCaptureLimit + 10 {
		name := fmt.Sprintf("flood-%04d.txt", i)
		changes = append(changes, monitor.Change{Path: name, Index: "?", Worktree: "?", Kind: "untracked"})
		touched[filepath.Join(root, name)] = true
	}
	touched[filepath.Join(quiet, "only-before.txt")] = true
	previous := copyActivitySnapshot(m.snapshot)
	previous.Repositories[0].Worktrees = append(previous.Repositories[0].Worktrees, monitor.Worktree{Path: quiet, Branch: "quiet", Kind: "linked", Status: &monitor.Status{}})
	next := copyActivitySnapshot(previous)
	next.Repositories[0].Worktrees[0].Status = &monitor.Status{Untracked: len(changes), Changes: changes}
	m.captureHistory(touched, next, previous)
	if row := m.historyRecords[activityRecord{RepoKey: repoKey(next.Repositories[0]), Worktree: quiet}.key()]; strings.Contains(row.Action, "not recorded") {
		t.Fatalf("quiet worktree row replaced: %q", row.Action)
	}
}

func TestNestedWorktreeEditsBelongToTheLinkedCheckoutOnly(t *testing.T) {
	m := historyFixture(t)
	root := m.current().Path
	nested := filepath.Join(root, ".worktrees", "task")
	if err := os.MkdirAll(nested, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nested, "a.go"), []byte("package a\n"), 0600); err != nil {
		t.Fatal(err)
	}
	m.snapshot.Repositories[0].Worktrees = append(m.snapshot.Repositories[0].Worktrees, monitor.Worktree{Path: nested, Branch: "task", Kind: "linked", Status: &monitor.Status{Unstaged: 1, Changes: []monitor.Change{{Path: "a.go", Index: ".", Worktree: "M", Kind: "tracked"}}}})
	m.rebuildRows()
	m.recordActivity([]string{filepath.Join(nested, "a.go")})
	recorded := 0
	for _, r := range m.historyRecords {
		if r.File == "" {
			continue
		}
		if r.Worktree != nested {
			t.Fatalf("nested edit recorded under %s as %s", r.Worktree, r.File)
		}
		recorded++
	}
	if recorded != 1 || !m.activity[root].IsZero() || m.activity[nested].IsZero() {
		t.Fatalf("records %d, main activity %v, linked activity %v", recorded, m.activity[root], m.activity[nested])
	}
}

func TestAgesUseTheWallClockAndNeverRunBackwards(t *testing.T) {
	if strings.Contains(wallNow().String(), "m=") {
		t.Fatal("presentation clock kept a monotonic reading, which stops during sleep")
	}
	m := testModel()
	now := wallNow()
	m.advanceClock(now)
	next, _ := m.Update(ageMsg(now.Add(-time.Minute)))
	if !next.(model).clock.Equal(now) {
		t.Fatal("a delayed tick moved the clock backwards")
	}
}

func TestHistoryListCycleIncludesOther(t *testing.T) {
	m := historyFixture(t)
	m.history, m.scope = true, "owned"
	next, _ := m.Update(tea.KeyPressMsg{Code: 'o'})
	if got := next.(model).scope; got != "other" {
		t.Fatalf("history o moved from Yours to %q", got)
	}
}

func TestSecondDashboardKeepsTheFirstOnesChoices(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	path, err := uiStatePath()
	if err != nil {
		t.Fatal(err)
	}
	id, added := strings.Repeat("ab", 32), strings.Repeat("cd", 32)
	if err := saveUIState(path, uiState{Version: 1, OwnedRepositories: []string{id}}); err != nil {
		t.Fatal(err)
	}
	a, b := testModel(), testModel()
	a.restoreUIState()
	b.restoreUIState()
	// The first dashboard removes a saved choice and adds another; the second
	// then changes only its focus. Neither change may undo the other.
	a.ownedRepositories = map[string]bool{added: true}
	if err := a.flushUIState(); err != nil {
		t.Fatal(err)
	}
	b.focus = 2
	if err := b.flushUIState(); err != nil {
		t.Fatal(err)
	}
	if state, err := loadUIState(path); err != nil || state.Focus != 2 || !slices.Equal(state.OwnedRepositories, []string{added}) {
		t.Fatalf("second dashboard undid the first one's choices: %+v %v", state, err)
	}
}

func TestHistorySessionAndTemporaryFilesAreCleanedUp(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Cleanup(func() { hunkFingerprintKey.Store(nil) })
	path, err := uiStatePath()
	if err != nil {
		t.Fatal(err)
	}
	directory := filepath.Join(filepath.Dir(path), "activity")
	if err := os.MkdirAll(directory, 0700); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	write := func(name string, age time.Duration) string {
		file := filepath.Join(directory, name)
		if err := os.WriteFile(file, []byte(`{"version":2,"records":[],"activity":{},"hunks":[]}`), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(file, now.Add(-age), now.Add(-age)); err != nil {
			t.Fatal(err)
		}
		return file
	}
	for i := range 40 {
		write(fmt.Sprintf("session-%02d.json", i), time.Duration(i)*time.Minute)
	}
	orphan, inProgress := write(".activity-orphan", 2*time.Hour), write(".activity-recent", 0)
	m := testModel()
	m.restoreActivityHistory()
	sessions, _ := filepath.Glob(filepath.Join(directory, "session-*.json"))
	if len(sessions) != maxHistorySessions || strings.Contains(m.historyError, "newest") {
		t.Fatalf("sessions kept %d, error %q", len(sessions), m.historyError)
	}
	if _, err := os.Stat(orphan); !os.IsNotExist(err) {
		t.Fatal("orphaned temporary file kept")
	}
	if _, err := os.Stat(inProgress); err != nil {
		t.Fatal("a save in progress lost its temporary file")
	}
}

func TestFailedHistorySaveIsRetried(t *testing.T) {
	m := testModel()
	m.historyPath, m.historyWriter, m.historyRevision, m.historySaving = "unused", &historyWriter{}, 3, true
	next, cmd := m.Update(historySavedMsg{revision: 3, err: errors.New("disk full")})
	got := next.(model)
	if got.historySaved == 3 || !got.historySavePending || cmd == nil || !strings.Contains(got.historyError, "disk full") {
		t.Fatalf("failed save marked saved or not retried: saved=%d pending=%v", got.historySaved, got.historySavePending)
	}
}

func TestOversizedHistoryIsTrimmedNotDropped(t *testing.T) {
	checkpoint := activityCheckpoint{Version: historyVersion}
	base := wallNow().Add(-time.Hour)
	name := strings.Repeat("x", 4096)
	for i := range 4000 {
		checkpoint.Records = append(checkpoint.Records, activityRecord{RepoKey: "/r", RepoPath: "/r", RepoName: name, Group: "owned", At: base.Add(time.Duration(i) * time.Second)})
	}
	data, err := marshalCheckpoint(checkpoint)
	if err != nil || len(data) > maxHistoryBytes {
		t.Fatalf("oversized history: %v, %d bytes", err, len(data))
	}
	var saved activityCheckpoint
	if err := json.Unmarshal(data, &saved); err != nil || len(saved.Records) == 0 || !slices.ContainsFunc(saved.Records, func(r activityRecord) bool { return r.At.Equal(base.Add(3999 * time.Second)) }) {
		t.Fatal("trimming dropped the newest observations")
	}
}

func TestFingerprintKeyIsPrivateSharedAndChecked(t *testing.T) {
	directory := t.TempDir()
	t.Cleanup(func() { hunkFingerprintKey.Store(nil) })
	if err := loadFingerprintKey(directory); err != nil {
		t.Fatal(err)
	}
	first := slices.Clone(fingerprintKey())
	if info, err := os.Stat(filepath.Join(directory, "fingerprint.key")); err != nil || info.Mode().Perm() != 0600 || len(first) != 32 {
		t.Fatalf("fingerprint key: %v %v", info, err)
	}
	if err := loadFingerprintKey(directory); err != nil || !bytes.Equal(fingerprintKey(), first) {
		t.Fatal("a later session did not reuse the key")
	}
	text := "@@ -1 +1 @@\n-password = hunter2\n+password = hunter3\n"
	keyed := prepareDiff(text, "config").hunks[0].fingerprint
	hunkFingerprintKey.Store(nil)
	if prepareDiff(text, "config").hunks[0].fingerprint == keyed {
		t.Fatal("fingerprint does not depend on the key")
	}
	hunkFingerprintKey.Store(&first)
	file := filepath.Join(directory, "session-test.json")
	checkpoint := activityCheckpoint{Version: historyVersion, FingerprintKey: "0000000000000000", Hunks: []hunkCheckpoint{{Worktree: "/w", Path: "a.go", Seen: wallNow()}}}
	for _, tc := range []struct {
		key   string
		hunks int
	}{{"0000000000000000", 0}, {fingerprintKeyID(), 1}} {
		checkpoint.FingerprintKey = tc.key
		data, _ := json.Marshal(checkpoint)
		if err := os.WriteFile(file, data, 0600); err != nil {
			t.Fatal(err)
		}
		loaded, err := readActivityCheckpoint(file)
		if err != nil || len(loaded.Hunks) != tc.hunks {
			t.Fatalf("key %s kept %d hunks: %v", tc.key, len(loaded.Hunks), err)
		}
	}
}

func layoutDiffModel() (model, int) {
	m := streamModel()
	lines := []string{"@@ -1,32 +1,32 @@"}
	for i := range 12 {
		lines = append(lines, fmt.Sprintf(" leading context %d", i))
	}
	lines = append(lines, "-old first", "+new first")
	for i := range 12 {
		lines = append(lines, fmt.Sprintf(" middle context %d", i))
	}
	lines = append(lines, "-old second", "+new second")
	for i := range 6 {
		lines = append(lines, fmt.Sprintf(" trailing context %d", i))
	}
	m.diff.Text = strings.Join(lines, "\n") + "\n"
	seedStream(&m)
	target := -1
	for i, l := range m.stream[0].prepared.lines {
		if strings.Contains(l.text, "old second") {
			target = i
		}
	}
	return m, target
}

func TestLayoutChangesKeepTheSourceLineInView(t *testing.T) {
	for _, key := range []rune{'e', 'v'} {
		m, target := layoutDiffModel()
		row, ok := planLineRow(m.stream[0].prepared.plans[m.streamShape()].rows, target)
		if !ok {
			t.Fatal("target line not in plan")
		}
		m.scroll = m.sectionStart(0) + 1 + row
		before := m.diffAnchor()
		next, _ := m.Update(tea.KeyPressMsg{Code: key})
		after := next.(model).diffAnchor()
		if before.line != target || after.line != target || after.shape == before.shape {
			t.Fatalf("%c moved the reader from line %d to %d", key, before.line, after.line)
		}
	}
}

// Clicking a fold expands it in place: its first hidden line appears where the
// fold was on screen, even with another fold above it, through Update.
func TestClickedFoldExpandsInPlace(t *testing.T) {
	m, _ := layoutDiffModel()
	m.split, m.unfold = false, false
	m.scroll = m.sectionStart(0) + 1
	p := m.geometry()[2]
	rows, scroll := m.diffViewportRows(p.h)
	start, pinned := diffViewport(rows, scroll, p.h)
	var folds []int
	for i := start; i < len(rows) && i-start+len(pinned) < p.h; i++ {
		if rows[i].fold {
			folds = append(folds, i)
		}
	}
	if len(folds) < 2 {
		t.Fatalf("need two visible folds, got %d", len(folds))
	}
	at := folds[1]
	clicked := m.sectionStart(rows[at].fileIndex) + rows[at].sourceRow
	plan := m.stream[0].prepared.plans[m.streamShape()].rows
	hidden := int(plan[rows[at].sourceRow-2].left) + 1 // The context row above the fold, plus one.
	next, _ := m.Update(tea.MouseClickMsg{X: p.x + 3, Y: p.y + len(pinned) + at - start, Button: tea.MouseLeft})
	got := next.(model)
	row, ok := planLineRow(got.stream[0].prepared.plans[got.streamShape()].rows, hidden)
	if !got.unfold || !ok || got.sectionStart(0)+1+row-got.scroll != clicked-m.scroll {
		t.Fatalf("first hidden line moved from screen offset %d to %d", clicked-m.scroll, got.sectionStart(0)+1+row-got.scroll)
	}
}

func TestTruncationNoticeKeepsItsPlaceAcrossLayouts(t *testing.T) {
	m, _ := layoutDiffModel()
	m.stream = slices.Clone(m.stream)
	m.stream[0].diff.Truncated = true
	for shape := range m.stream[0].heights {
		m.stream[0].heights[shape]++
	}
	plan := len(m.stream[0].prepared.plans[m.streamShape()].rows)
	m.scroll = m.sectionStart(0) + 1 + plan // The "Preview truncated" row.
	next, _ := m.Update(tea.KeyPressMsg{Code: 'v'})
	got := next.(model)
	if want := got.sectionStart(0) + 1 + len(got.stream[0].prepared.plans[got.streamShape()].rows); got.scroll != want {
		t.Fatalf("truncation notice row %d, want %d", got.scroll, want)
	}
}

func TestGutterWidthCoversHunkLabelsWithoutHistory(t *testing.T) {
	m := streamModel()
	m.diff.Text = "@@ -1 +1 @@\n+added only\n"
	seedStream(&m)
	m.stream = slices.Clone(m.stream)
	changed := prepareDiff("@@ -1 +1 @@\n-old\n+new\n", "c.txt")
	m.stream[2].diff, m.stream[2].prepared = monitor.Diff{Text: "@@ -1 +1 @@\n-old\n+new\n"}, changed
	window, _ := m.streamWindow(0, 4) // ADDED hunks only in view; CHANGED below.
	full := m.renderRows()
	if window[0].gutterWidth != full[0].gutterWidth {
		t.Fatalf("viewport gutter %d, stream gutter %d", window[0].gutterWidth, full[0].gutterWidth)
	}
}

func TestSplitGutterWidthDoesNotDependOnTheViewport(t *testing.T) {
	m := streamModel()
	now := wallNow()
	m.clock = now
	last := m.stream[len(m.stream)-1]
	m.hunkHistory = map[diffKey]hunkHistory{last.key: {seen: now, hunks: []observedHunk{{last.prepared.hunks[0].fingerprint, now.Add(-90 * time.Minute)}}}}
	window, _ := m.streamWindow(0, 4)
	full := m.renderRows()
	if window[0].gutterWidth != full[0].gutterWidth || window[0].gutterWidth <= 2 {
		t.Fatalf("viewport gutter %d, stream gutter %d", window[0].gutterWidth, full[0].gutterWidth)
	}
}

func TestNarrowLayoutColumnZeroIsNotADivider(t *testing.T) {
	m := testModel()
	m.width, m.stacked, m.focus = 100, false, 1
	p := m.geometry()
	if next, _ := m.Update(tea.MouseClickMsg{X: 0, Y: p[1].y + 1, Button: tea.MouseLeft}); next.(model).drag != 0 {
		t.Fatal("column 0 of the file pane started a pane resize")
	}
	if next, _ := m.Update(tea.MouseClickMsg{X: p[2].x - 1, Y: p[2].y + 1, Button: tea.MouseLeft}); next.(model).drag == 0 {
		t.Fatal("the real divider no longer resizes")
	}
}

func TestCrossingStagedAndWorkingFilesReusesLoadedCounts(t *testing.T) {
	m := streamModel()
	m.stats, m.statsPath, m.statsStaged = map[string]monitor.FileStat{"a.txt": {Added: 1}}, "/repo", true
	m.statsOther = statsSide{path: "/repo", staged: false, stats: map[string]monitor.FileStat{"b.txt": {Added: 2}}}
	m.staged = false
	if cmd := m.selectStats(); cmd != nil {
		t.Fatal("crossing to an already loaded side started a stats subprocess")
	}
	if m.statsStaged || m.stats["b.txt"].Added != 2 || !m.statsOther.staged || m.statsOther.stats["a.txt"].Added != 1 {
		t.Fatalf("sides not swapped: %+v / %+v", m.stats, m.statsOther)
	}
	if cmd := m.loadStats(); cmd == nil {
		t.Fatal("a data change did not reload stats")
	}
	cancelModel(m)
}

// A refresh that stages the file being viewed swaps the stats sides; the side
// swapped out holds pre-refresh working counts and must not be reused.
func TestRefreshDiscardsStaleOtherSideCounts(t *testing.T) {
	m := streamModel()
	m.stats, m.statsPath, m.statsStaged, m.staged = map[string]monitor.FileStat{"a.txt": {Added: 1}, "b.txt": {Added: 1}}, "/repo", false, false
	next := copyActivitySnapshot(m.snapshot)
	next.Repositories[0].Worktrees[0].Status = &monitor.Status{Changes: []monitor.Change{
		{Path: "a.txt", Index: "M", Worktree: ".", Kind: "tracked"},
		{Path: "b.txt", Index: ".", Worktree: "M", Kind: "tracked"},
		{Path: "sub/c.txt", Index: ".", Worktree: "M", Kind: "tracked"},
	}}
	updated, _ := m.Update(refreshMsg{result: monitor.RefreshResult{Snapshot: next, Worktrees: []string{"/repo"}}})
	got := updated.(model)
	cancelModel(got)
	if !got.statsStaged || got.statsOther.stats != nil {
		t.Fatalf("refresh kept the other side's old counts: staged=%v other=%+v", got.statsStaged, got.statsOther)
	}
}

func TestStagingWriteDoesNotMarkTheWorktreeActive(t *testing.T) {
	m := historyFixture(t)
	root := m.current().Path
	index := filepath.Join(root, ".git", "index")
	next, _ := m.Update(filesystemMsg{open: true, notice: monitor.Notice{Refresh: true, Paths: []string{index}, Request: monitor.RefreshRequest{Worktrees: []string{root}, Files: []string{root}}}})
	got := next.(model)
	cancelModel(got)
	if !got.activity[root].IsZero() {
		t.Fatal("a whole-worktree reload was recorded as an edit of the worktree")
	}
}

func TestManualRefreshWhilePausedRecordsWhatItSaw(t *testing.T) {
	m := historyFixture(t)
	m.opts.Interval = 0
	m.snapshot.Repositories[0].Worktrees[0].Status = &monitor.Status{}
	root := m.current().Path
	edited := copyActivitySnapshot(m.snapshot)
	edited.Repositories[0].Worktrees[0].Status = &monitor.Status{Unstaged: 1, Changes: []monitor.Change{{Path: "file.txt", Index: ".", Worktree: "M", Kind: "tracked"}}}
	m.paused = true
	next, _ := m.Update(refreshMsg{result: monitor.RefreshResult{Snapshot: edited, Full: true}, manual: true})
	got := next.(model)
	cancelModel(got)
	if got.activity[filepath.Join(root, "file.txt")].IsZero() || !got.pausedDiff {
		t.Fatal("manual refresh while paused lost the edit it observed or kept previews paused")
	}
}

func TestUnpauseClearsAQueuedManualRefresh(t *testing.T) {
	m := testModel()
	m.paused, m.busy = true, true
	m = press(m, 'r')
	if !m.manualPending {
		t.Fatal("r while paused and busy was not queued")
	}
	m = press(m, ' ')
	if m.manualPending {
		t.Fatal("resuming left a manual refresh queued for a later pause")
	}
}

func TestLargeWallClockStepBackIsFollowed(t *testing.T) {
	m := testModel()
	now := wallNow()
	m.advanceClock(now)
	m.advanceClock(now.Add(-2 * time.Second))
	if !m.clock.Equal(now) {
		t.Fatal("a stale tick moved the clock back")
	}
	if m.advanceClock(now.Add(-time.Hour)); !m.clock.Equal(now.Add(-time.Hour)) {
		t.Fatal("a corrected wall clock froze ages")
	}
}

func TestVersionOneHistoryKeepsRecordsAndDropsFingerprints(t *testing.T) {
	file := filepath.Join(t.TempDir(), "session-old.json")
	record := activityRecord{RepoKey: "/r", RepoPath: "/r", RepoName: "r", Group: "owned", Action: "edited", At: wallNow().Add(-time.Hour)}
	data, _ := json.Marshal(activityCheckpoint{Version: 1, Records: []activityRecord{record}, Hunks: []hunkCheckpoint{{Worktree: "/w", Path: "a.go", Seen: wallNow()}}})
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	loaded, err := readActivityCheckpoint(file)
	if err != nil || len(loaded.Records) != 1 || len(loaded.Hunks) != 0 {
		t.Fatalf("version 1 history: %d records, %d hunks, %v", len(loaded.Records), len(loaded.Hunks), err)
	}
}

func TestManualRefreshAppliesWhilePaused(t *testing.T) {
	changed := func(m model) monitor.Snapshot {
		next := copyActivitySnapshot(m.snapshot)
		next.Repositories[0].Worktrees[0].Branch = "changed"
		return next
	}
	m := testModel()
	m.paused, m.busy = true, true
	next, _ := m.Update(refreshMsg{result: monitor.RefreshResult{Snapshot: changed(m), Full: true}, manual: true})
	if got := next.(model); got.snapshot.Repositories[0].Worktrees[0].Branch != "changed" || got.busy {
		t.Fatal("manual refresh while paused was discarded")
	}
	next, _ = m.Update(refreshMsg{result: monitor.RefreshResult{Snapshot: changed(m), Full: true}})
	if got := next.(model); got.snapshot.Repositories[0].Worktrees[0].Branch == "changed" || !got.pending {
		t.Fatal("automatic refresh applied while paused")
	}
	m.busy = false
	next, cmd := m.Update(tea.KeyPressMsg{Code: 'r'})
	if !next.(model).busy || cmd == nil {
		t.Fatal("r while paused did not start a refresh")
	}
}

func TestChangeListIsMemoizedPerStatusAndFilter(t *testing.T) {
	m := testModel()
	m.changeMemo = &changesMemo{}
	first, second := m.changes(), m.changes()
	if len(first) != 1 || &first[0] != &second[0] {
		t.Fatal("unchanged status was copied and sorted again")
	}
	m.filter = "untracked"
	if len(m.changes()) != 0 {
		t.Fatal("filter change reused the cached list")
	}
	m.filter = ""
	m.snapshot.Repositories[0].Worktrees[0].Status = &monitor.Status{Changes: []monitor.Change{{Path: "b.txt"}, {Path: "a.txt"}}}
	if cs := m.changes(); len(cs) != 2 || cs[0].Path != "a.txt" {
		t.Fatalf("new status reused the cached list: %+v", cs)
	}
}

func TestFileListFormatsOnlyVisibleRows(t *testing.T) {
	m := streamModel()
	if lines := m.fileLines(2, 80); len(lines) != 2 {
		t.Fatalf("file pane returned %d rows for a 2-row viewport", len(lines))
	}
	if len(m.fileEntryLayout()) != len(m.fileEntries(80)) {
		t.Fatal("row structure differs from the formatted list")
	}
}

// Saved hunk baselines are checked against this ID; changing the label
// silently discards every saved baseline.
func TestFingerprintKeyIDIsStable(t *testing.T) {
	key := make([]byte, 32)
	hunkFingerprintKey.Store(&key)
	t.Cleanup(func() { hunkFingerprintKey.Store(nil) })
	if got := fingerprintKeyID(); got != "4f507853195aa4bd" {
		t.Fatalf("fingerprint key ID changed to %s", got)
	}
}

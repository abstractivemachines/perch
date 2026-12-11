package ui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/abstractivemachines/perch/internal/monitor"
	"github.com/charmbracelet/x/ansi"
)

func historyFixture(t *testing.T) model {
	t.Helper()
	m := testModel()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "file.txt"), []byte("content\n"), 0600); err != nil {
		t.Fatal(err)
	}
	m.snapshot.SchemaVersion = 1
	m.snapshot.Repositories[0].Path = root
	m.snapshot.Repositories[0].CommonDir = filepath.Join(root, ".git")
	m.snapshot.Repositories[0].Ownership.Group = "owned"
	m.snapshot.Repositories[0].Worktrees[0].Path = root
	m.scope = "all"
	return m
}
func TestActivityStagesAndTwelveHourAges(t *testing.T) {
	m := testModel()
	start := time.Now().Truncate(time.Second)
	m.activity = map[string]time.Time{"/repo": start}
	for _, tc := range []struct {
		age                 time.Duration
		glyph, color, label string
	}{
		{0, "●", cyan, "0s ago"}, {10*time.Minute - time.Second, "●", cyan, "9m ago"}, {10 * time.Minute, "◐", iconYellow, "10m ago"},
		{25*time.Minute - time.Second, "◐", iconYellow, "24m ago"}, {25 * time.Minute, "○", activitySienna, "25m ago"},
		{time.Hour - time.Second, "○", activitySienna, "59m ago"}, {time.Hour, "○", activityMaroon, "1h ago"},
		{2*time.Hour - time.Second, "○", activityMaroon, "1h 59m ago"}, {2 * time.Hour, "○", activityBrown, "2h ago"},
		{5*time.Hour - time.Second, "○", activityBrown, "4h 59m ago"}, {5 * time.Hour, "○", activityDarkBlue, "5h ago"},
		{12*time.Hour - time.Second, "○", activityDarkBlue, "11h 59m ago"}, {12 * time.Hour, " ", "", ""},
	} {
		m.clock = start.Add(tc.age)
		if m.activityGlyph(start) != tc.glyph || m.activityTimeLabel(start) != tc.label {
			t.Fatalf("wrong stage at %v", tc.age)
		}
		if tc.color != "" && !strings.Contains(m.activityMarker(start, false, reset), tc.color+tc.glyph) {
			t.Fatalf("wrong color at %v", tc.age)
		}
		if tc.age == 12*time.Hour && m.hasActivityAges() {
			t.Fatal("dashboard clock survived its window")
		}
	}
	m.clock = start.Add(3 * time.Hour)
	if m.ageDelay() != time.Minute {
		t.Fatal("older ages should update once a minute")
	}
	m.clock = start.Add(4 * time.Second)
	if m.ageDelay() != time.Second {
		t.Fatal("recent ages should update each second")
	}
	m.clock = start.Add(-time.Second)
	if m.activityGlyph(start) != " " {
		t.Fatal("future timestamp created activity")
	}
}
func TestHistoryWindowsKeyboardMouseAndSavedPreference(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	m := historyFixture(t)
	m.restoreUIState()
	now := time.Now()
	m.clock = now
	m.historyRecords = map[string]activityRecord{}
	for i, age := range []time.Duration{time.Hour, 20 * time.Hour, 36 * time.Hour, 49 * time.Hour} {
		r := activityRecord{RepoKey: repoKey(m.snapshot.Repositories[0]), RepoPath: m.current().Path, RepoName: "project", Group: "owned", Worktree: m.current().Path, File: string(rune('a'+i)) + ".go", Action: "edited", At: now.Add(-age)}
		m.historyRecords[r.key()] = r
	}
	next, _ := m.Update(tea.KeyPressMsg{Code: 'H'})
	m = next.(model)
	if !m.history || m.historyWindow() != 12 || len(m.historyRows()) != 2 || !strings.Contains(m.historyDetail(), "1 files") {
		t.Fatal("history did not open with the 12-hour default")
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyRight})
	m = next.(model)
	if m.historyWindow() != 24 || len(m.historyRows()) != 2 || !strings.Contains(m.historyDetail(), "2 files") {
		t.Fatal("24-hour range did not include older file")
	}
	m = clickAt(m, ansi.StringWidth(strings.Split(ansi.Strip(" "+controlText(m.historyControls(), " · ")), "48h")[0])+1, 4)
	if m.historyWindow() != 48 || len(m.historyRows()) != 2 || !strings.Contains(m.historyDetail(), "3 files") {
		t.Fatal("mouse did not select 48-hour range")
	}
	if m.activityTimeLabel(now.Add(-20*time.Hour)) != "" {
		t.Fatal("history setting extended dashboard ages")
	}
	m = finishUIStateSaves(t, m)
	restarted := testModel()
	restarted.restoreUIState()
	if restarted.historyWindow() != 48 || restarted.history {
		t.Fatal("window preference or transient view restored incorrectly")
	}
	for _, width := range []int{60, 80, 160} {
		m.width = width
		for _, line := range strings.Split(m.View().Content, "\n") {
			if ansi.StringWidth(line) > width {
				t.Fatal("history overflowed its viewport")
			}
		}
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = next.(model)
	if m.history {
		t.Fatal("escape did not return to live dashboard")
	}
}
func TestHistoryRetainsCleanFilesAndRemovedWorktrees(t *testing.T) {
	m := historyFixture(t)
	root := m.current().Path
	m.recordActivity([]string{filepath.Join(root, "file.txt")})
	clean := copyActivitySnapshot(m.snapshot)
	clean.Repositories[0].Worktrees[0].Status = &monitor.Status{}
	m.recordSnapshotActivity(clean)
	m.snapshot = clean
	m.history = true
	expandHistoryDirectories(&m)
	rows := m.historyRows()
	if len(rows) != 4 || !strings.Contains(m.historyRowText(rows[3].record), "now clean") {
		t.Fatalf("clean file vanished from history: %+v", rows)
	}
	m.historyIndex = 3
	next, cmd := m.historyKey("enter")
	m = next.(model)
	if !m.history || cmd != nil || !strings.Contains(m.historyPreview.message, "No current diff") {
		t.Fatal("historical clean file opened an unrelated diff")
	}
	removed := copyActivitySnapshot(clean)
	removed.Repositories[0].Worktrees = nil
	m.recordSnapshotActivity(removed)
	m.snapshot = removed
	rows = m.historyRows()
	if len(rows) != 4 || !strings.Contains(m.historyRowText(rows[1].record), "worktree removed") {
		t.Fatal("removed worktree lost its activity history")
	}
	missing := copyActivitySnapshot(removed)
	missing.Repositories = nil
	m.recordSnapshotActivity(missing)
	m.snapshot = missing
	if len(m.historyRows()) != 4 {
		t.Fatal("removed repository lost its history")
	}
	m.opts.Roots = []string{filepath.Join(t.TempDir(), "unrelated")}
	if len(m.historyRows()) != 0 {
		t.Fatal("saved activity escaped an explicit root")
	}
}
func TestActivityHistoryPersistsAndMergesConcurrentSessions(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Cleanup(func() { hunkFingerprintKey.Store(nil) }) // Loading history sets the process-wide key.
	m := historyFixture(t)
	m.restoreActivityHistory()
	m.recordActivity([]string{filepath.Join(m.current().Path, "file.txt")})
	at := m.activity[m.current().Path]
	key := diffKey{worktree: m.current().Path, path: "file.txt"}
	m.observeHunks(key, prepareDiff("@@ -1 +1 @@\n-old\n+new\n", ""))
	m.observeHunks(key, prepareDiff("@@ -1 +1 @@\n-old\n+newer\n", ""))
	if err := m.flushHistory(); err != nil {
		t.Fatal(err)
	}
	other := historyFixture(t)
	other.restoreActivityHistory()
	if other.historyPath == m.historyPath || !other.activity[m.current().Path].Equal(at) || len(other.hunkHistory[key].hunks) != 1 || other.hunkHistory[key].hunks[0].at.IsZero() {
		t.Fatal("activity or hunk age did not survive restart")
	}
	other.recordActivity([]string{filepath.Join(other.current().Path, "file.txt")})
	if err := other.flushHistory(); err != nil {
		t.Fatal(err)
	}
	// An older instance writes again after the newer one; separate session files
	// must retain both repositories when a third dashboard starts.
	m.recordActivity([]string{filepath.Join(m.current().Path, "file.txt")})
	if err := m.flushHistory(); err != nil {
		t.Fatal(err)
	}
	restarted := testModel()
	restarted.restoreActivityHistory()
	if restarted.historyError != "" || len(restarted.historyRecords) != 4 {
		t.Fatalf("session merge lost data: %s / %d records", restarted.historyError, len(restarted.historyRecords))
	}
	info, err := os.Stat(m.historyPath)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("history snapshot is not private")
	}
	// An asynchronous older write cannot replace the snapshot flushed at quit.
	if err := m.historyWriter.save(m.historyPath, m.historyRevision-1, activityCheckpoint{Version: 1}); err != nil {
		t.Fatal(err)
	}
	saved, err := readActivityCheckpoint(m.historyPath)
	if err != nil || len(saved.Records) != 2 {
		t.Fatal("stale save overwrote newer history")
	}
}
func TestHistoryStorageRejectsInvalidDataAndKeepsErrorsVisible(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "history.json")
	for _, data := range []string{"broken", `{"version":3}`, `{"version":1,"records":[{"repo_key":"/repo","repo_path":"/repo","worktree":"/repo","file":"../escape","group":"owned"}]}`, strings.Repeat("x", maxHistoryBytes+1)} {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := readActivityCheckpoint(path); err == nil {
			t.Fatal("invalid history was accepted")
		}
	}
	m := historyFixture(t)
	m.historyPath = filepath.Join(path, "cannot-write.json")
	m.historyWriter = &historyWriter{}
	m.recordActivity([]string{filepath.Join(m.current().Path, "file.txt")})
	next, cmd := m.beginHistorySave()
	m = next.(model)
	if cmd == nil || !m.historySaving {
		t.Fatal("save not scheduled")
	}
	next, _ = m.Update(cmd())
	m = next.(model)
	if !strings.Contains(m.View().Content, "Activity history:") {
		t.Fatal("save failure hidden")
	}
	good := activityCheckpoint{Version: 1, Records: []activityRecord{{RepoKey: "/repo", RepoPath: "/repo", RepoName: "project", Group: "owned", At: time.Now().Add(time.Hour)}}}
	data, _ := json.Marshal(good)
	os.WriteFile(path, data, 0600)
	loaded, err := readActivityCheckpoint(path)
	if err != nil {
		t.Fatal(err)
	}
	empty := testModel()
	empty.clock = time.Now()
	empty.mergeCheckpoint(loaded)
	if len(empty.historyRecords) != 0 {
		t.Fatal("future activity imported")
	}
}

func TestNewActivityPreemptsMinuteClockAndIgnoresStaleTicks(t *testing.T) {
	m := testModel()
	now := time.Now().Truncate(time.Second)
	m.clock = now
	m.activity = map[string]time.Time{"/repo": now.Add(-3 * time.Hour)}
	if cmd := m.scheduleAgeTick(); cmd == nil || !m.ageDue.Equal(now.Add(time.Minute)) {
		t.Fatal("minute clock did not start")
	}
	oldGeneration := m.ageGeneration
	// A new observation arrives before the older timer fires.
	m.clock = now.Add(2 * time.Second)
	m.activity = map[string]time.Time{"/repo": m.clock}
	if cmd := m.scheduleAgeTick(); cmd == nil || !m.ageDue.Equal(now.Add(3*time.Second)) {
		t.Fatal("fresh activity waited for an old minute timer")
	}
	generation := m.ageGeneration
	next, cmd := m.Update(timedAgeMsg{now.Add(time.Minute), oldGeneration})
	m = next.(model)
	if cmd != nil || m.ageGeneration != generation || !m.clock.Equal(now.Add(2*time.Second)) {
		t.Fatal("stale timer altered the clock or started a second loop")
	}
	next, cmd = m.Update(timedAgeMsg{now.Add(3 * time.Second), generation})
	m = next.(model)
	if cmd == nil || m.activityTimeLabel(now.Add(2*time.Second)) != "1s ago" || m.busy {
		t.Fatal("new clock failed to age independently")
	}
}

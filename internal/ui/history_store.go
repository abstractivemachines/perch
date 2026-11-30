package ui

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"
)

const maxHistoryBytes = 8 << 20
const maxHistorySessions = 32

type hunkCheckpoint struct {
	Worktree, Path, Original, Kind string
	Staged                         bool
	Seen                           time.Time
	Hunks                          []hunkStamp
}
type hunkStamp struct {
	Fingerprint [32]byte
	At          time.Time
}
type activityCheckpoint struct {
	Version  int                  `json:"version"`
	Records  []activityRecord     `json:"records"`
	Activity map[string]time.Time `json:"activity"`
	Hunks    []hunkCheckpoint     `json:"hunks"`
}

// One private snapshot per application session prevents concurrent dashboards
// overwriting each other. New sessions merge bounded, recent snapshots.
type historyWriter struct {
	mu       sync.Mutex
	revision uint64
}
type historySaveMsg struct{}
type historySavedMsg struct {
	revision uint64
	err      error
}

func (m *model) restoreActivityHistory() {
	path, err := uiStatePath()
	if err != nil {
		m.historyError = "Activity history: " + err.Error()
		return
	}
	directory := filepath.Join(filepath.Dir(path), "activity")
	m.historyPath = filepath.Join(directory, "session-"+rand.Text()+".json")
	m.historyWriter = &historyWriter{}
	m.clock = time.Now()
	entries, err := os.ReadDir(directory)
	if os.IsNotExist(err) {
		return
	}
	if err != nil {
		m.historyError = "Activity history: " + err.Error()
		return
	}
	type candidate struct {
		path     string
		modified time.Time
	}
	var files []candidate
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), "session-") || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		file := filepath.Join(directory, entry.Name())
		if m.clock.Sub(info.ModTime()) >= historyRetention {
			_ = os.Remove(file)
			continue
		}
		files = append(files, candidate{file, info.ModTime()})
	}
	slices.SortFunc(files, func(a, b candidate) int { return b.modified.Compare(a.modified) })
	if len(files) > maxHistorySessions {
		files = files[:maxHistorySessions]
		m.historyError = "Activity history: loading only the 32 newest session snapshots"
	}
	for _, file := range files {
		checkpoint, err := readActivityCheckpoint(file.path)
		if err != nil {
			m.historyError = "Activity history: " + err.Error()
			continue
		}
		m.mergeCheckpoint(checkpoint)
	}
	m.pruneActivity()
	m.pruneHistory()
	m.ageRunning = m.hasActivityAges()
}
func readActivityCheckpoint(path string) (activityCheckpoint, error) {
	f, err := openHistoryFile(path)
	if err != nil {
		return activityCheckpoint{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return activityCheckpoint{}, err
	}
	if !info.Mode().IsRegular() {
		return activityCheckpoint{}, fmt.Errorf("saved activity must be a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxHistoryBytes+1))
	if err != nil {
		return activityCheckpoint{}, err
	}
	var checkpoint activityCheckpoint
	if len(data) > maxHistoryBytes || json.Unmarshal(data, &checkpoint) != nil || checkpoint.Version != 1 || len(checkpoint.Records) > historyRecordLimit || len(checkpoint.Activity) > activityLimit || len(checkpoint.Hunks) > diffHistoryLimit {
		return activityCheckpoint{}, fmt.Errorf("invalid or oversized saved activity")
	}
	total := 0
	for _, h := range checkpoint.Hunks {
		total += len(h.Hunks)
	}
	if total > diffHunkLimit {
		return activityCheckpoint{}, fmt.Errorf("too many saved diff hunks")
	}
	for _, r := range checkpoint.Records {
		if !filepath.IsAbs(r.RepoKey) || !filepath.IsAbs(r.RepoPath) || (r.Worktree != "" && !filepath.IsAbs(r.Worktree)) || (r.File != "" && (!filepath.IsLocal(r.File) || r.Worktree == "")) {
			return activityCheckpoint{}, fmt.Errorf("invalid saved activity path")
		}
		switch r.Group {
		case "owned", "other", "uncertain":
		default:
			return activityCheckpoint{}, fmt.Errorf("invalid saved activity ownership")
		}
	}
	for _, h := range checkpoint.Hunks {
		if !filepath.IsAbs(h.Worktree) || !filepath.IsLocal(h.Path) {
			return activityCheckpoint{}, fmt.Errorf("invalid saved hunk path")
		}
	}
	return checkpoint, nil
}
func (m *model) mergeCheckpoint(checkpoint activityCheckpoint) {
	if m.activity == nil {
		m.activity = map[string]time.Time{}
	}
	if m.historyRecords == nil {
		m.historyRecords = map[string]activityRecord{}
	}
	if m.hunkHistory == nil {
		m.hunkHistory = map[diffKey]hunkHistory{}
	}
	valid := func(at time.Time) bool {
		return !at.IsZero() && !at.After(m.clock) && m.clock.Sub(at) < historyRetention
	}
	for _, r := range checkpoint.Records {
		if valid(r.At) && r.At.After(m.historyRecords[r.key()].At) {
			m.historyRecords[r.key()] = r
		}
	}
	for path, at := range checkpoint.Activity {
		if filepath.IsAbs(path) && valid(at) && at.After(m.activity[path]) {
			m.activity[path] = at
		}
	}
	for _, h := range checkpoint.Hunks {
		key := diffKey{worktree: h.Worktree, path: h.Path, original: h.Original, kind: h.Kind, staged: h.Staged}
		if !valid(h.Seen) || !h.Seen.After(m.hunkHistory[key].seen) {
			continue
		}
		history := hunkHistory{seen: h.Seen}
		for _, stamp := range h.Hunks {
			at := stamp.At
			if !valid(at) {
				at = time.Time{}
			}
			history.hunks = append(history.hunks, observedHunk{stamp.Fingerprint, at})
		}
		m.hunkHistory[key] = history
	}
	// Bound each merge rather than accumulating all session files in memory.
	m.pruneActivity()
	m.pruneHistory()
	keys := slices.Collect(maps.Keys(m.hunkHistory))
	slices.SortFunc(keys, func(a, b diffKey) int { return m.hunkHistory[b].seen.Compare(m.hunkHistory[a].seen) })
	count := 0
	for i, key := range keys {
		count += len(m.hunkHistory[key].hunks)
		if i >= diffHistoryLimit || count > diffHunkLimit {
			delete(m.hunkHistory, key)
		}
	}
}
func (m model) activityCheckpoint() activityCheckpoint {
	checkpoint := activityCheckpoint{Version: 1, Activity: map[string]time.Time{}}
	now := m.activityNow()
	valid := func(at time.Time) bool { return !at.IsZero() && !at.After(now) && now.Sub(at) < historyRetention }
	for _, r := range m.historyRecords {
		if valid(r.At) {
			checkpoint.Records = append(checkpoint.Records, r)
		}
	}
	for path, at := range m.activity {
		if valid(at) {
			checkpoint.Activity[path] = at
		}
	}
	for key, h := range m.hunkHistory {
		if !valid(h.seen) {
			continue
		}
		saved := hunkCheckpoint{Worktree: key.worktree, Path: key.path, Original: key.original, Kind: key.kind, Staged: key.staged, Seen: h.seen}
		for _, hunk := range h.hunks {
			at := hunk.at
			if !valid(at) {
				at = time.Time{}
			}
			saved.Hunks = append(saved.Hunks, hunkStamp{hunk.fingerprint, at})
		}
		checkpoint.Hunks = append(checkpoint.Hunks, saved)
	}
	return checkpoint
}
func (w *historyWriter) save(path string, revision uint64, checkpoint activityCheckpoint) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if revision < w.revision {
		return nil
	}
	data, err := json.Marshal(checkpoint)
	if err != nil {
		return err
	}
	if len(data) > maxHistoryBytes {
		return fmt.Errorf("saved activity exceeds size limit")
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".activity-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	w.revision = revision
	return nil
}
func (m *model) scheduleHistorySave(cmd tea.Cmd) tea.Cmd {
	if m.historyPath == "" || m.historyRevision == m.historySaved || m.historySavePending || m.historySaving {
		return cmd
	}
	m.historySavePending = true
	return tea.Batch(cmd, tea.Tick(time.Second, func(time.Time) tea.Msg { return historySaveMsg{} }))
}
func (m model) beginHistorySave() (tea.Model, tea.Cmd) {
	m.historySavePending = false
	if m.historyPath == "" || m.historyWriter == nil || m.historySaving || m.historyRevision == m.historySaved {
		return m, nil
	}
	m.historySaving = true
	path, writer, revision, checkpoint := m.historyPath, m.historyWriter, m.historyRevision, m.activityCheckpoint()
	return m, func() tea.Msg { return historySavedMsg{revision, writer.save(path, revision, checkpoint)} }
}
func (m model) flushHistory() error {
	if m.historyPath == "" || m.historyWriter == nil || m.historyRevision == 0 {
		return nil
	}
	return m.historyWriter.save(m.historyPath, m.historyRevision, m.activityCheckpoint())
}

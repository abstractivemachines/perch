package ui

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	tea "charm.land/bubbletea/v2"
)

const maxHistoryBytes = 8 << 20
const maxHistorySessions = 32

// Version 2 checkpoints carry keyed hunk fingerprints. Version 1 records and
// activity still load; their unkeyed fingerprints are dropped.
const historyVersion = 2

// historyRetryDelay spaces retries after a failed save; the next attempt also
// includes everything observed meanwhile.
const historyRetryDelay = 30 * time.Second

// Orphaned temporary files from interrupted saves are removed once they are
// older than any save in progress could be.
const historyTempAge = time.Hour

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
	Version        int                  `json:"version"`
	FingerprintKey string               `json:"fingerprint_key,omitempty"` // identifies the key, not the key itself
	Records        []activityRecord     `json:"records"`
	Activity       map[string]time.Time `json:"activity"`
	Hunks          []hunkCheckpoint     `json:"hunks"`
}

// hunkFingerprintKey keys hunk fingerprints. Unkeyed SHA-256 hashes of changed
// lines let anyone holding the history file confirm a guessed low-entropy
// secret on a one-line change. The key lives beside the history, privately.
var hunkFingerprintKey atomic.Pointer[[]byte]

func fingerprintKey() []byte {
	if key := hunkFingerprintKey.Load(); key != nil {
		return *key
	}
	return nil
}

// fingerprintKeyID names the current key in checkpoints, so fingerprints made
// with another key are discarded rather than reported as changed hunks.
func fingerprintKeyID() string {
	mac := hmac.New(sha256.New, fingerprintKey())
	// A fixed label, not the display name: it predates the rename to Treeline,
	// and changing it would discard every saved hunk baseline.
	mac.Write([]byte("branchwatch fingerprint key id"))
	return hex.EncodeToString(mac.Sum(nil)[:8])
}

func loadFingerprintKey(directory string) error {
	path := filepath.Join(directory, "fingerprint.key")
	key, err := readFingerprintKey(path)
	if os.IsNotExist(err) {
		key, err = createFingerprintKey(directory, path)
	}
	if err != nil {
		// This session's fingerprints will not match later sessions' ones.
		key = make([]byte, 32)
		rand.Read(key)
	}
	hunkFingerprintKey.Store(&key)
	return err
}

func readFingerprintKey(path string) ([]byte, error) {
	f, err := openHistoryFile(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("fingerprint key must be a regular file")
	}
	key, err := io.ReadAll(io.LimitReader(f, 33))
	if err != nil {
		return nil, err
	}
	if len(key) != 32 {
		return nil, fmt.Errorf("invalid fingerprint key")
	}
	return key, nil
}

func createFingerprintKey(directory, path string) ([]byte, error) {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(directory, 0700); err != nil {
		return nil, err
	}
	f, err := os.CreateTemp(directory, ".key-*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(f.Name())
	if err := writeSynced(f, key); err != nil {
		return nil, err
	}
	// A link fails when another dashboard created the key first; use theirs.
	if err := os.Link(f.Name(), path); err != nil {
		if os.IsExist(err) {
			return readFingerprintKey(path)
		}
		return nil, err
	}
	return key, nil
}

// writeSynced writes and flushes a temporary file before it is renamed into
// place, so a crash cannot leave a renamed but partially written file.
func writeSynced(f *os.File, data []byte) error {
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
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
	m.advanceClock(wallNow())
	if err := loadFingerprintKey(directory); err != nil {
		m.historyError = "Activity history: " + err.Error()
	}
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
		name := entry.Name()
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		file := filepath.Join(directory, name)
		if strings.HasPrefix(name, ".activity-") || strings.HasPrefix(name, ".key-") {
			if m.clock.Sub(info.ModTime()) >= historyTempAge {
				_ = os.Remove(file)
			}
			continue
		}
		if !strings.HasPrefix(name, "session-") || !strings.HasSuffix(name, ".json") {
			continue
		}
		if m.clock.Sub(info.ModTime()) >= historyRetention {
			_ = os.Remove(file)
			continue
		}
		files = append(files, candidate{file, info.ModTime()})
	}
	slices.SortFunc(files, func(a, b candidate) int { return b.modified.Compare(a.modified) })
	// Load the newest snapshots that read successfully; older ones are never
	// loaded, and their observations mostly reached newer sessions' snapshots,
	// so they are removed rather than accumulating. Unreadable files (or ones
	// from a newer version) neither count nor get deleted.
	loaded := 0
	for _, file := range files {
		if loaded == maxHistorySessions {
			_ = os.Remove(file.path)
			continue
		}
		checkpoint, err := readActivityCheckpoint(file.path)
		if err != nil {
			m.historyError = "Activity history: " + err.Error()
			continue
		}
		m.mergeCheckpoint(checkpoint)
		loaded++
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
	if len(data) > maxHistoryBytes || json.Unmarshal(data, &checkpoint) != nil || checkpoint.Version < 1 || checkpoint.Version > historyVersion || len(checkpoint.Records) > historyRecordLimit || len(checkpoint.Activity) > activityLimit || len(checkpoint.Hunks) > diffHistoryLimit {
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
	if checkpoint.Version < historyVersion || checkpoint.FingerprintKey != fingerprintKeyID() {
		// Fingerprints from another key cannot match; treating them as known
		// would mark every hunk as newly changed.
		checkpoint.Hunks = nil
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
	checkpoint := activityCheckpoint{Version: historyVersion, FingerprintKey: fingerprintKeyID(), Activity: map[string]time.Time{}}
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
	data, err := marshalCheckpoint(checkpoint)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".activity-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = writeSynced(f, data); err != nil {
		return err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	w.revision = revision
	return nil
}

// marshalCheckpoint drops the oldest quarter of each collection until the
// checkpoint fits; failing outright lost every later observation as well.
func marshalCheckpoint(checkpoint activityCheckpoint) ([]byte, error) {
	for {
		data, err := json.Marshal(checkpoint)
		if err != nil || len(data) <= maxHistoryBytes {
			return data, err
		}
		if len(checkpoint.Records)+len(checkpoint.Activity)+len(checkpoint.Hunks) == 0 {
			return nil, fmt.Errorf("saved activity exceeds size limit")
		}
		slices.SortFunc(checkpoint.Records, func(a, b activityRecord) int { return b.At.Compare(a.At) })
		checkpoint.Records = checkpoint.Records[:len(checkpoint.Records)*3/4]
		slices.SortFunc(checkpoint.Hunks, func(a, b hunkCheckpoint) int { return b.Seen.Compare(a.Seen) })
		checkpoint.Hunks = checkpoint.Hunks[:len(checkpoint.Hunks)*3/4]
		paths := slices.SortedFunc(maps.Keys(checkpoint.Activity), func(a, b string) int {
			return checkpoint.Activity[b].Compare(checkpoint.Activity[a])
		})
		activity := map[string]time.Time{}
		for _, path := range paths[:len(paths)*3/4] {
			activity[path] = checkpoint.Activity[path]
		}
		checkpoint.Activity = activity
	}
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

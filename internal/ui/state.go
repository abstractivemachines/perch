package ui

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"
)

// UI preferences are persistent application state, separate from repository
// inventory caches. Local selection overrides use hashed IDs, never raw paths,
// file contents, or account data.
const maxUIStateBytes = 1 << 20

type uiState struct {
	HistoryHours      int      `json:"history_hours,omitempty"`
	Version           int      `json:"version"`
	Stacked           bool     `json:"stacked"`
	Split             bool     `json:"split"`
	Scope             string   `json:"scope"`
	Focus             int      `json:"focus"`
	WorktreePercent   int      `json:"worktree_percent,omitempty"`
	FilePercent       int      `json:"file_percent,omitempty"`
	NavigationPercent int      `json:"navigation_percent,omitempty"`
	Filter            string   `json:"filter,omitempty"`
	LinkedOnly        bool     `json:"linked_only,omitempty"`
	Unfold            bool     `json:"unfold,omitempty"`
	Sort              string   `json:"sort,omitempty"`
	ExcludedWorktrees []string `json:"excluded_worktrees,omitempty"`
	OwnedRepositories []string `json:"owned_repositories,omitempty"`
}

// stateRoot is ${XDG_STATE_HOME:-$HOME/.local/state}.
func stateRoot() (string, error) {
	base := os.Getenv("XDG_STATE_HOME")
	if !filepath.IsAbs(base) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(home, ".local", "state")
	}
	return base, nil
}

func uiStatePath() (string, error) {
	base, err := stateRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "treeline", "ui.json"), nil
}

// formerStateName is the state directory used before the project was renamed
// from Branchwatch to Treeline.
const formerStateName = "branchwatch"

// migrateFormerState moves settings and activity history saved under the
// former name, so the rename does not reset preferences or history. A former
// directory that is a symlink to a directory moves as a link, keeping its
// target. An existing Treeline directory always wins: then leftover history
// sessions (randomly named, merged when history loads) are adopted, and the
// remaining former directory is reported on every launch rather than ignored,
// whether the move failed earlier or an old dashboard recreated it.
func migrateFormerState() error {
	base, err := stateRoot()
	if err != nil {
		return err
	}
	current, former := filepath.Join(base, "treeline"), filepath.Join(base, formerStateName)
	if info, err := os.Stat(former); err != nil || !info.IsDir() {
		return nil
	}
	if _, err := os.Lstat(current); os.IsNotExist(err) {
		err := os.Rename(former, current)
		if err == nil || os.IsNotExist(err) {
			return nil // Moved, or another dashboard moved it first.
		}
		if _, statErr := os.Lstat(current); statErr != nil {
			return err
		}
		// Another dashboard created the Treeline directory first; fall through.
	}
	adoptFormerSessions(filepath.Join(former, "activity"), filepath.Join(current, "activity"))
	return fmt.Errorf("saved state remains in %s; Treeline uses %s, so remove the old directory once nothing there is needed", former, current)
}

// adoptFormerSessions moves history session snapshots, and the fingerprint key
// when the new directory has none, from the former activity directory.
func adoptFormerSessions(from, to string) {
	entries, err := os.ReadDir(from)
	if err != nil {
		return
	}
	if os.MkdirAll(to, 0700) != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		session := strings.HasPrefix(name, "session-") && strings.HasSuffix(name, ".json")
		if !session && name != "fingerprint.key" || !entry.Type().IsRegular() {
			continue
		}
		if _, err := os.Lstat(filepath.Join(to, name)); err == nil {
			continue // Never replace a current file.
		}
		_ = os.Rename(filepath.Join(from, name), filepath.Join(to, name))
	}
}

func loadUIState(path string) (uiState, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return uiState{}, err
	}
	if !info.Mode().IsRegular() {
		return uiState{}, fmt.Errorf("saved UI settings must be a regular file")
	}
	f, err := os.Open(path)
	if err != nil {
		return uiState{}, err
	}
	defer f.Close()
	info, err = f.Stat()
	if err != nil {
		return uiState{}, err
	}
	if !info.Mode().IsRegular() {
		return uiState{}, fmt.Errorf("saved UI settings must be a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxUIStateBytes+1))
	if err != nil {
		return uiState{}, err
	}
	var state uiState
	if len(data) > maxUIStateBytes || json.Unmarshal(data, &state) != nil || state.Version != 1 || state.Focus < 0 || state.Focus > 2 {
		return uiState{}, fmt.Errorf("invalid or incompatible saved UI settings")
	}
	switch state.Scope {
	case "", "all", "owned", "other", "uncertain", "excluded":
	default:
		return uiState{}, fmt.Errorf("invalid saved repository list")
	}
	for _, value := range []int{state.WorktreePercent, state.FilePercent, state.NavigationPercent} {
		if value != 0 && (value < 15 || value > 75) {
			return uiState{}, fmt.Errorf("invalid pane proportion")
		}
	}
	switch state.Filter {
	case "", "dirty", "conflicts", "staged", "untracked":
	default:
		return uiState{}, fmt.Errorf("invalid change filter")
	}
	if err := validateNavigationState(state); err != nil {
		return uiState{}, err
	}
	return state, nil
}

func validateNavigationState(state uiState) error {
	switch state.HistoryHours {
	case 0, 12, 24, 48:
	default:
		return fmt.Errorf("invalid activity history window")
	}
	switch state.Sort {
	case "", "updated", "name", "path":
	default:
		return fmt.Errorf("invalid saved sort order")
	}
	for _, ids := range [][]string{state.ExcludedWorktrees, state.OwnedRepositories} {
		if len(ids) > 4096 {
			return fmt.Errorf("too many saved repository/worktree preferences")
		}
		for _, id := range ids {
			if decoded, err := hex.DecodeString(id); err != nil || len(decoded) != 32 {
				return fmt.Errorf("invalid repository/worktree preference ID")
			}
		}
	}
	return nil
}

func saveUIState(path string, state uiState) error {
	if err := validateNavigationState(state); err != nil {
		return err
	}
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	if len(data) > maxUIStateBytes {
		return fmt.Errorf("saved UI settings exceed size limit")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".ui-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := writeSynced(f, data); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// uiStateMu serializes merges with the file across this process's saves.
var uiStateMu sync.Mutex

type uiStateSavedMsg struct{ err error }

// uiStateWriter orders one dashboard's saves. Bubble Tea does not wait for
// command goroutines at quit, so a save still running could land after the
// quit-time flush and put an older value back on disk.
type uiStateWriter struct {
	mu      sync.Mutex
	next    uint64  // sequence of the next queued save
	floor   uint64  // queued saves numbered below this are stale
	written uiState // what this dashboard last wrote
	wrote   bool
}

func (m *model) uiStateWriter() *uiStateWriter {
	if m.stateWriter == nil {
		m.stateWriter = &uiStateWriter{}
	}
	return m.stateWriter
}

func (w *uiStateWriter) save(path string, sequence uint64, base, mine uiState) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if sequence < w.floor {
		return nil
	}
	if err := mergeAndSaveUIState(path, base, mine); err != nil {
		return err
	}
	w.written, w.wrote = mine, true
	return nil
}

// queueUIStateSave writes changed preferences off the Update goroutine, one
// save at a time; a change made during a save is written when it finishes.
func (m *model) queueUIStateSave() tea.Cmd {
	if m.statePath == "" || m.stateSaving || reflect.DeepEqual(m.uiState(), m.stateBase) {
		return nil
	}
	w := m.uiStateWriter()
	w.mu.Lock()
	sequence := w.next
	w.next++
	w.mu.Unlock()
	path, base, mine := m.statePath, m.stateBase, m.uiState()
	m.stateSavingBase, m.stateBase, m.stateSaving = base, mine, true
	return func() tea.Msg { return uiStateSavedMsg{w.save(path, sequence, base, mine)} }
}

func (m *model) uiStateSaved(err error) tea.Cmd {
	m.stateSaving = false
	if err != nil {
		// Keep the unsaved changes in the next attempt, made on the next change
		// rather than immediately: a read-only directory must not retry forever.
		m.stateBase = m.stateSavingBase
		m.stateError = "Saving UI settings: " + err.Error()
		return nil
	}
	m.stateError = ""
	return m.queueUIStateSave()
}

// flushUIState saves pending preferences synchronously, at quit. Saves still
// queued become stale, and the flush applies everything changed since this
// dashboard's last completed write.
func (m *model) flushUIState() error {
	if m.statePath == "" {
		return nil
	}
	w := m.uiStateWriter()
	w.mu.Lock()
	defer w.mu.Unlock()
	w.floor = w.next
	base := m.stateBase
	if m.stateSaving {
		base = m.stateSavingBase
	}
	if w.wrote {
		base = w.written
	}
	mine := m.uiState()
	if !reflect.DeepEqual(mine, base) {
		if err := mergeAndSaveUIState(m.statePath, base, mine); err != nil {
			m.stateError = "Saving UI settings: " + err.Error()
			return err
		}
		w.written, w.wrote = mine, true
	}
	m.stateBase, m.stateSavingBase, m.stateError = mine, mine, ""
	m.stateSaving = false
	return nil
}

// mergeAndSaveUIState applies this instance's changes since its last save
// (base to mine) onto the file. Writing the whole state let a second dashboard
// silently drop the first one's exclusions and manual Yours choices.
func mergeAndSaveUIState(path string, base, mine uiState) error {
	uiStateMu.Lock()
	defer uiStateMu.Unlock()
	merged := mine
	if theirs, err := loadUIState(path); err == nil {
		merged = mergeUIState(theirs, base, mine)
	}
	return saveUIState(path, merged)
}

// mergeUIState takes each field this instance changed from mine and every
// other field from theirs. Preference ID sets merge by additions and removals.
func mergeUIState(theirs, base, mine uiState) uiState {
	merged := theirs
	out, before, after := reflect.ValueOf(&merged).Elem(), reflect.ValueOf(base), reflect.ValueOf(mine)
	for i := range out.NumField() {
		if ids, ok := after.Field(i).Interface().([]string); ok {
			out.Field(i).Set(reflect.ValueOf(mergeIDs(out.Field(i).Interface().([]string), before.Field(i).Interface().([]string), ids)))
		} else if !reflect.DeepEqual(before.Field(i).Interface(), after.Field(i).Interface()) {
			out.Field(i).Set(after.Field(i))
		}
	}
	merged.Version = 1
	return merged
}

func mergeIDs(theirs, base, mine []string) []string {
	set := preferenceSet(theirs)
	for _, id := range mine {
		if !slices.Contains(base, id) {
			set[id] = true
		}
	}
	for _, id := range base {
		if !slices.Contains(mine, id) {
			delete(set, id)
		}
	}
	return preferenceIDs(set)
}

func (m model) uiState() uiState {
	return uiState{Version: 1, HistoryHours: m.historyWindow(), Stacked: m.stacked, Split: m.split, Scope: m.savedScope, Focus: m.focus, WorktreePercent: m.worktreePercent, FilePercent: m.filePercent, NavigationPercent: m.navigationPercent, Filter: m.filter, LinkedOnly: m.linkedOnly, Unfold: m.unfold, Sort: m.sortMode(), ExcludedWorktrees: preferenceIDs(m.excludedWorktrees), OwnedRepositories: preferenceIDs(m.ownedRepositories)}
}

func preferenceIDs(set map[string]bool) []string {
	var ids []string
	for id, enabled := range set {
		if enabled {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids
}

func preferenceSet(ids []string) map[string]bool {
	set := map[string]bool{}
	for _, id := range ids {
		set[id] = true
	}
	return set
}

func (m *model) restoreUIState() {
	migrationErr := migrateFormerState()
	var err error
	m.statePath, err = uiStatePath()
	if err == nil {
		var state uiState
		state, err = loadUIState(m.statePath)
		if err == nil {
			m.stacked, m.split, m.focus = state.Stacked, state.Split, state.Focus
			m.worktreePercent, m.filePercent, m.navigationPercent = state.WorktreePercent, state.FilePercent, state.NavigationPercent
			m.filter, m.linkedOnly, m.unfold = state.Filter, state.LinkedOnly, state.Unfold
			m.sortBy = state.Sort
			m.historyHours = state.HistoryHours
			m.excludedWorktrees, m.ownedRepositories = preferenceSet(state.ExcludedWorktrees), preferenceSet(state.OwnedRepositories)
			if state.Scope != "" {
				m.scope, m.savedScope, m.scopeSelected = state.Scope, state.Scope, true
			}
		}
	}
	m.stateBase = m.uiState()
	if m.statePath != "" {
		removeStaleTemporaries(filepath.Dir(m.statePath), ".ui-")
	}
	if err != nil && !os.IsNotExist(err) {
		m.stateError = "UI settings: " + err.Error()
	} else if migrationErr != nil {
		m.stateError = "Settings from " + formerStateName + ": " + migrationErr.Error()
	}
}

// removeStaleTemporaries deletes temporary files an interrupted save left in
// directory, once they are older than any save in progress could be.
func removeStaleTemporaries(directory string, prefixes ...string) {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !slices.ContainsFunc(prefixes, func(prefix string) bool { return strings.HasPrefix(entry.Name(), prefix) }) {
			continue
		}
		if info, err := entry.Info(); err == nil && info.Mode().IsRegular() && time.Since(info.ModTime()) >= historyTempAge {
			_ = os.Remove(filepath.Join(directory, entry.Name()))
		}
	}
}

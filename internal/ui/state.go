package ui

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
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

func uiStatePath() (string, error) {
	base := os.Getenv("XDG_STATE_HOME")
	if !filepath.IsAbs(base) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(base, "branchwatch", "ui.json"), nil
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
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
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
	if err != nil && !os.IsNotExist(err) {
		m.stateError = "UI settings: " + err.Error()
	}
}

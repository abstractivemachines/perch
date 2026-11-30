package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func TestUISettingsPersistAcrossRestarts(t *testing.T) {
	directory := t.TempDir()
	t.Setenv("XDG_STATE_HOME", directory)
	m := testModel()
	m.restoreUIState()
	for _, key := range []tea.KeyPressMsg{{Code: 'L'}, {Code: 'v'}, {Code: '2'}, {Code: 'o'}} {
		next, _ := m.Update(key)
		m = next.(model)
	}
	if m.cancelDiff != nil {
		m.cancelDiff()
	}
	m = finishUIStateSaves(t, m)
	restarted := testModel()
	restarted.restoreUIState()
	if !restarted.stacked || restarted.split || restarted.focus != 1 || restarted.scope != "owned" || !restarted.scopeSelected {
		t.Fatalf("settings not restored: %+v", restarted.uiState())
	}
	if restarted.full || restarted.paused || restarted.help || restarted.stateError != "" {
		t.Fatal("transient state or error restored")
	}
	info, err := os.Stat(filepath.Join(directory, "branchwatch", "ui.json"))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("saved settings permissions: %v %v", info, err)
	}
}

func TestUISettingsInvalidDataFallsBackAndReportsSaveFailures(t *testing.T) {
	directory := t.TempDir()
	t.Setenv("XDG_STATE_HOME", directory)
	path, err := uiStatePath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	for _, data := range []string{"broken", `{"version":2}`, `{"version":1,"focus":9}`, `{"version":1,"scope":"invalid"}`, strings.Repeat(" ", 4097)} {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		m := testModel()
		m.restoreUIState()
		if m.stacked || !m.split || m.focus != 0 || m.stateError == "" {
			t.Fatalf("invalid settings changed defaults: %q", data)
		}
	}
	m := testModel()
	m.statePath = filepath.Join(path, "cannot-write-below-a-file")
	next, cmd := m.Update(tea.KeyPressMsg{Code: 'L'})
	m = next.(model)
	if !m.stateSaving || cmd == nil {
		t.Fatal("changed setting did not start a save")
	}
	m.uiStateSaved(mergeAndSaveUIState(m.statePath, m.stateSavingBase, m.uiState()))
	if !m.stacked || !strings.Contains(m.View().Content, "Saving UI settings:") {
		t.Fatal("save failure must preserve working layout and remain visible")
	}
}

func TestUIStateUsesXDGStateOrHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, base := range []string{"", "relative-state"} {
		t.Setenv("XDG_STATE_HOME", base)
		path, err := uiStatePath()
		if err != nil || path != filepath.Join(home, ".local", "state", "branchwatch", "ui.json") {
			t.Fatalf("invalid fallback: %s %v", path, err)
		}
	}
}

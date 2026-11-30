package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFormerState(t *testing.T, base string) string {
	t.Helper()
	former := filepath.Join(base, formerStateName)
	if err := os.MkdirAll(filepath.Join(former, "activity"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := saveUIState(filepath.Join(former, "ui.json"), uiState{Version: 1, Stacked: true, Scope: "owned"}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(former, "activity", "session-old.json"), []byte(`{"version":1}`), 0600); err != nil {
		t.Fatal(err)
	}
	return former
}

func TestSettingsSavedUnderTheFormerNameMoveOnFirstLaunch(t *testing.T) {
	base := t.TempDir()
	t.Setenv("XDG_STATE_HOME", base)
	former := writeFormerState(t, base)
	m := testModel()
	m.restoreUIState()
	if !m.stacked || m.scope != "owned" || m.stateError != "" {
		t.Fatalf("former settings not restored: stacked=%v scope=%q error=%q", m.stacked, m.scope, m.stateError)
	}
	if _, err := os.Stat(former); !os.IsNotExist(err) {
		t.Fatal("former state directory left behind")
	}
	if _, err := os.Stat(filepath.Join(base, "treeline", "activity", "session-old.json")); err != nil {
		t.Fatal("activity history did not move with the settings")
	}
}

func TestExistingTreelineStateWinsOverTheFormerName(t *testing.T) {
	base := t.TempDir()
	t.Setenv("XDG_STATE_HOME", base)
	former := writeFormerState(t, base)
	if err := saveUIState(filepath.Join(base, "treeline", "ui.json"), uiState{Version: 1, Split: true}); err != nil {
		t.Fatal(err)
	}
	m := testModel()
	m.restoreUIState()
	if m.stacked || !m.split {
		t.Fatal("former settings replaced current ones")
	}
	if _, err := os.Stat(filepath.Join(former, "ui.json")); err != nil {
		t.Fatal("former settings were touched although Treeline state exists")
	}
	// Leftover history is adopted; the remaining directory is reported.
	if _, err := os.Stat(filepath.Join(base, "treeline", "activity", "session-old.json")); err != nil {
		t.Fatal("leftover history session was not adopted")
	}
	if !strings.Contains(m.stateError, "saved state remains in") {
		t.Fatalf("remaining former state not reported: %q", m.stateError)
	}
}

func TestSymlinkedFormerStateMovesAsALink(t *testing.T) {
	base := t.TempDir()
	t.Setenv("XDG_STATE_HOME", base)
	elsewhere := writeFormerState(t, t.TempDir())
	if err := os.Symlink(elsewhere, filepath.Join(base, formerStateName)); err != nil {
		t.Fatal(err)
	}
	if err := migrateFormerState(); err != nil {
		t.Fatal(err)
	}
	if target, err := os.Readlink(filepath.Join(base, "treeline")); err != nil || target != elsewhere {
		t.Fatalf("symlinked state not moved as a link: %q %v", target, err)
	}
	if _, err := os.Stat(filepath.Join(elsewhere, "ui.json")); err != nil {
		t.Fatal("the link's target was disturbed")
	}
}

// Saved hunk baselines are checked against this ID; a changed label (as a
// blind rename once produced) silently discards every migrated baseline.
func TestFingerprintKeyIDIsStableAcrossTheRename(t *testing.T) {
	key := make([]byte, 32)
	hunkFingerprintKey.Store(&key)
	t.Cleanup(func() { hunkFingerprintKey.Store(nil) })
	if got := fingerprintKeyID(); got != "ca404e31c052e579" {
		t.Fatalf("fingerprint key ID changed to %s", got)
	}
}

func TestEmptyTreelineDirectoryStillWins(t *testing.T) {
	base := t.TempDir()
	t.Setenv("XDG_STATE_HOME", base)
	former := writeFormerState(t, base)
	if err := os.Mkdir(filepath.Join(base, "treeline"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := migrateFormerState(); err == nil {
		t.Fatal("remaining former state not reported")
	}
	if _, err := os.Stat(filepath.Join(former, "ui.json")); err != nil {
		t.Fatal("former state moved over an existing Treeline directory")
	}
}

func TestFailedMigrationIsReported(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can rename inside a read-only directory")
	}
	base := t.TempDir()
	t.Setenv("XDG_STATE_HOME", base)
	writeFormerState(t, base)
	if err := os.Chmod(base, 0500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(base, 0700) })
	m := testModel()
	m.restoreUIState()
	if !strings.Contains(m.stateError, "Settings from branchwatch") {
		t.Fatalf("failed migration not reported: %q", m.stateError)
	}
	// Once the base is writable, the next launch must still notice the former
	// directory instead of silently using fresh Treeline state.
	if err := os.Chmod(base, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(base, "treeline", "activity"), 0700); err != nil {
		t.Fatal(err)
	}
	next := testModel()
	next.restoreUIState()
	if !strings.Contains(next.stateError, "saved state remains in") {
		t.Fatalf("later launch ignored the former state: %q", next.stateError)
	}
}

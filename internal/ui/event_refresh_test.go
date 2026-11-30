package ui

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/abstractivemachines/branchwatch/internal/monitor"
)

func TestNoPollingWhenIntervalIsDisabled(t *testing.T) {
	m := testModel()
	m.opts.Interval = 0
	if m.tick() != nil {
		t.Fatal("event-only mode scheduled polling")
	}
	next, cmd := m.Update(tickMsg{})
	if cmd != nil || next.(model).busy || strings.Contains(m.View().Content, "reconcile") {
		t.Fatal("disabled timer refreshed or advertised polling")
	}
	next, cmd = m.Update(filesystemMsg{open: true, notice: monitor.Notice{Refresh: true}})
	if cmd == nil || !next.(model).busy {
		t.Fatal("filesystem notification did not refresh in event-only mode")
	}
}

func TestIgnoredSelectedFileClearsPreviewWhenListBecomesEmpty(t *testing.T) {
	m := testModel()
	m.scopeSelected = true
	snapshot := m.snapshot
	snapshot.Repositories = append([]monitor.Repository{}, snapshot.Repositories...)
	snapshot.Repositories[0].Worktrees = append([]monitor.Worktree{}, snapshot.Repositories[0].Worktrees...)
	snapshot.Repositories[0].Worktrees[0].Status = &monitor.Status{}
	result := monitor.RefreshResult{Snapshot: snapshot, Worktrees: []string{"/repo"}, Files: []string{"/repo/.gitignore"}}
	next, _ := m.Update(refreshMsg{result: result})
	got := next.(model)
	if len(got.changes()) != 0 || got.diff.Text != "" || got.prepared != nil || got.diffBusy {
		t.Fatal("ignored last file retained a stale preview")
	}
	cancelModel(got)
}

func TestResumeDuringRefreshQueuesFullReconciliation(t *testing.T) {
	m := testModel()
	m.busy, m.diffBusy = true, true
	m.diff = monitor.Diff{}
	for range 2 {
		next, _ := m.Update(tea.KeyPressMsg{Code: tea.KeySpace})
		m = next.(model)
	}
	if m.paused || !m.pending || !m.pendingRefresh.Full {
		t.Fatal("quick pause/resume lost canceled preview recovery")
	}
	next, cmd := m.Update(refreshMsg{result: monitor.RefreshResult{Snapshot: m.snapshot, Worktrees: []string{"/other"}}})
	got := next.(model)
	if !got.busy || got.pending || cmd == nil {
		t.Fatal("queued resume reconciliation did not start")
	}
	cancelModel(got)
}

func TestManualAndTimedReconciliationSurviveBusyScopedRefresh(t *testing.T) {
	for _, message := range []tea.Msg{tea.KeyPressMsg{Code: 'r'}, tickMsg{}} {
		m := testModel()
		m.busy = true
		m.pendingRefresh = monitor.RefreshRequest{Worktrees: []string{"/other"}}
		next, _ := m.Update(message)
		got := next.(model)
		if !got.pending || !got.pendingRefresh.Full {
			t.Fatalf("%T lost full reconciliation while busy", message)
		}
		m.paused = true
		next, _ = m.Update(message)
		paused := next.(model)
		if _, manual := message.(tea.KeyPressMsg); manual {
			// Space pauses automatic refresh; r still asks for one.
			if !paused.pendingRefresh.Full || !paused.manualPending {
				t.Fatal("r while paused and busy did not queue a manual refresh")
			}
		} else if paused.pendingRefresh.Full {
			t.Fatal("paused timer started reconciliation")
		}
	}
}

func TestIncrementalCacheRetryClearsOnlyPreviousCacheWarning(t *testing.T) {
	repo, cache := t.TempDir(), t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(repo, "absent-global"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	if out, err := exec.Command("git", "-C", repo, "init", "-b", "main").CombinedOutput(); err != nil {
		t.Fatalf("fixture init: %v %s", err, out)
	}
	m := testModel()
	m.opts = Options{Paths: []string{repo}, Workers: 1, Offline: true}
	m.snapshot = monitor.Refresh(m.ctx, m.opts.Paths, nil, 1, monitor.Identity{}, nil)
	cacheDir := filepath.Join(cache, "branchwatch")
	if err := os.WriteFile(cacheDir, []byte("blocks directory creation"), 0600); err != nil {
		t.Fatal(err)
	}
	request := monitor.RefreshRequest{Repositories: []string{repo}}
	failed := m.refresh(request)().(refreshMsg)
	if failed.result.Full || len(failed.result.Snapshot.Warnings) != 1 || !strings.HasPrefix(failed.result.Snapshot.Warnings[0], "Inventory cache: ") {
		t.Fatal("cache failure was not visible")
	}
	m.snapshot = failed.result.Snapshot
	if err := os.Remove(cacheDir); err != nil {
		t.Fatal(err)
	}
	recovered := m.refresh(request)().(refreshMsg)
	if recovered.result.Full || len(recovered.result.Snapshot.Warnings) != 0 || len(m.snapshot.Warnings) != 1 {
		t.Fatal("successful incremental retry retained warning or mutated previous snapshot")
	}
	if _, err := monitor.LoadInventory("", m.opts.Paths, nil); err != nil {
		t.Fatalf("retry did not write inventory: %v", err)
	}
}

func TestIncrementalResultsPreserveUnrelatedDiffAndSelection(t *testing.T) {
	for _, changed := range []string{"/other/file.txt", "/repo/elsewhere.txt", "/repo/file.txt"} {
		m := testModel()
		seedStream(&m)
		m.scopeSelected, m.focus, m.scroll = true, 2, 1
		m.generation, m.statsGeneration = 10, 20
		result := monitor.RefreshResult{Snapshot: m.snapshot, Worktrees: []string{filepath.Dir(changed)}, Files: []string{changed}}
		next, _ := m.Update(refreshMsg{result: result})
		got := next.(model)
		if got.file != m.file || got.worktree != m.worktree || got.focus != 2 || got.scroll != 1 {
			t.Fatal("incremental refresh moved selection/viewport")
		}
		wantDiff, wantStats := 10, 20
		if changed == "/repo/file.txt" {
			wantDiff++
		}
		if filepath.Dir(changed) == "/repo" {
			wantStats++
		}
		if got.generation != wantDiff || got.statsGeneration != wantStats {
			t.Fatalf("%s reloaded wrong observations: diff=%d stats=%d", changed, got.generation, got.statsGeneration)
		}
		cancelModel(got)
	}
}

func TestBusyRefreshAccumulatesAllInvalidatedWorktrees(t *testing.T) {
	m := testModel()
	m.busy = true
	for _, path := range []string{"/first", "/second", "/first"} {
		next, _ := m.Update(filesystemMsg{open: true, notice: monitor.Notice{Refresh: true, Request: monitor.RefreshRequest{Worktrees: []string{path}}}})
		m = next.(model)
	}
	if !m.pending || m.pendingRefresh.Full || !slices.Equal(m.pendingRefresh.Worktrees, []string{"/first", "/second"}) {
		t.Fatal("busy refresh discarded or widened events")
	}
	next, _ := m.Update(filesystemMsg{open: true, notice: monitor.Notice{Refresh: true}})
	m = next.(model)
	if !m.pendingRefresh.Full {
		t.Fatal("unknown/recovery notification did not supersede targeted events")
	}
}

func TestWatchRecoveryStatusDoesNotStartAnotherScan(t *testing.T) {
	m := testModel()
	m.watchError = "previous registration error"
	next, cmd := m.Update(filesystemMsg{open: true, notice: monitor.Notice{HealthChanged: true}})
	updated := next.(model)
	if cmd != nil || updated.watchError != "" || updated.busy || updated.pending {
		t.Fatal("clearing watcher health started a scan loop")
	}
}

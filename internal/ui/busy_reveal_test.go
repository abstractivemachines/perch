package ui

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/abstractivemachines/perch/internal/monitor"
	"github.com/charmbracelet/x/ansi"
)

func editNotice() filesystemMsg {
	return filesystemMsg{open: true, notice: monitor.Notice{Refresh: true, Request: monitor.RefreshRequest{Worktrees: []string{"/repo"}}}}
}

func refreshed(m model) refreshMsg {
	return refreshMsg{result: monitor.RefreshResult{Snapshot: m.snapshot, Worktrees: []string{"/repo"}}}
}

func showsBusy(m model) bool {
	view := ansi.Strip(m.View().Content)
	return strings.Contains(view, "SCANNING") || strings.Contains(view, "Refreshing") || strings.Contains(view, "Starting scan")
}

// A refresh for an edit finishes in a fraction of a second. Showing each one
// flashed the progress bar every few seconds while an agent wrote files.
func TestQuickRefreshDoesNotFlashProgress(t *testing.T) {
	m := testModel()
	next, cmd := m.Update(editNotice())
	busy := next.(model)
	if !busy.busy || cmd == nil {
		t.Fatal("filesystem notification did not refresh")
	}
	if showsBusy(busy) || !strings.Contains(ansi.Strip(busy.View().Content), "Sort:") {
		t.Fatalf("refresh showed before the reveal delay:\n%s", ansi.Strip(busy.View().Content))
	}
	if busy.chromeAction(2, 2) == "" {
		t.Fatal("filter controls stopped answering clicks while a refresh was hidden")
	}
	next, _ = busy.Update(refreshed(busy))
	idle := next.(model)
	// The reveal for that refresh fires after it finished.
	next, _ = idle.Update(busyRevealMsg{busy.busyGeneration})
	if got := next.(model); showsBusy(got) {
		t.Fatal("a reveal after the refresh finished showed it")
	}
	cancelModel(idle)
}

// One refresh's reveal can fire a moment into the next refresh, which must
// still wait for its own.
func TestRevealFromEarlierRefreshDoesNotShowTheNext(t *testing.T) {
	m := testModel()
	next, _ := m.Update(editNotice())
	first := next.(model)
	next, _ = first.Update(refreshed(first))
	next, _ = next.(model).Update(editNotice())
	second := next.(model)
	if !second.busy {
		t.Fatal("second edit did not refresh")
	}
	next, _ = second.Update(busyRevealMsg{first.busyGeneration})
	if showsBusy(next.(model)) {
		t.Fatal("the first refresh's reveal showed the second")
	}
	next, _ = second.Update(busyRevealMsg{second.busyGeneration})
	if !showsBusy(next.(model)) {
		t.Fatal("the second refresh's own reveal did not show it")
	}
	cancelModel(next.(model))
}

func TestSlowRefreshShowsProgressAfterDelay(t *testing.T) {
	m := testModel()
	// A finished full scan leaves its progress behind.
	m.progress = monitor.Progress{Phase: "Reading worktrees", Completed: 40, Total: 40}
	next, cmd := m.Update(editNotice())
	busy := next.(model)
	if !slices.Contains(collectMsgs(cmd), tea.Msg(busyRevealMsg{busy.busyGeneration})) {
		t.Fatal("refresh scheduled no reveal")
	}
	next, _ = busy.Update(busyRevealMsg{busy.busyGeneration})
	shown := next.(model)
	view := ansi.Strip(shown.View().Content)
	if !strings.Contains(view, "SCANNING") || !strings.Contains(view, "Refreshing") || strings.Contains(view, "40/40") {
		t.Fatalf("refresh outlasting the delay did not show its own progress:\n%s", view)
	}
	if shown.chromeAction(2, 2) != "" {
		t.Fatal("progress row answered clicks as filter controls")
	}
	// A refresh queued behind it continues the same busy period.
	shown.pending = true
	shown.pendingRefresh = monitor.RefreshRequest{Worktrees: []string{"/repo"}}
	next, _ = shown.Update(refreshed(shown))
	chained := next.(model)
	if !chained.busy || !showsBusy(chained) {
		t.Fatal("queued refresh hid a busy period that had already shown")
	}
	next, _ = chained.Update(refreshed(chained))
	done := next.(model)
	if done.busy || showsBusy(done) {
		t.Fatal("finished refresh still showed")
	}
	next, _ = done.Update(editNotice())
	if showsBusy(next.(model)) {
		t.Fatal("the next refresh showed at once because the last one did")
	}
	cancelModel(next.(model))
}

// Refreshes that run back to back are one busy period, so the reveal scheduled
// when it began still applies to the refresh running when it fires.
func TestQueuedRefreshesShowOnceThePeriodOutlastsTheDelay(t *testing.T) {
	m := testModel()
	next, _ := m.Update(editNotice())
	busy := next.(model)
	busy.pending = true
	busy.pendingRefresh = monitor.RefreshRequest{Worktrees: []string{"/repo"}}
	next, _ = busy.Update(refreshed(busy))
	chained := next.(model)
	if !chained.busy || showsBusy(chained) || chained.busyGeneration != busy.busyGeneration {
		t.Fatal("queued refresh started a new busy period")
	}
	next, _ = chained.Update(busyRevealMsg{busy.busyGeneration})
	if !showsBusy(next.(model)) {
		t.Fatal("busy period outlasting the delay through queued refreshes did not show")
	}
	cancelModel(next.(model))
}

func TestManualRefreshShowsAtOnce(t *testing.T) {
	m := testModel()
	next, _ := m.Update(tea.KeyPressMsg{Code: 'r'})
	if got := next.(model); !got.busy || !showsBusy(got) {
		t.Fatal("r gave no sign of refreshing")
	}
	// r during a hidden refresh shows it too.
	next, _ = m.Update(editNotice())
	next, _ = next.(model).Update(tea.KeyPressMsg{Code: 'r'})
	if got := next.(model); !got.pending || !showsBusy(got) {
		t.Fatal("r during a hidden refresh gave no sign of it")
	}
}

func TestStartupScanShowsProgressAtOnce(t *testing.T) {
	m := testModel()
	m.snapshot, m.rows, m.busy = monitor.Snapshot{}, nil, true
	if !showsBusy(m) {
		t.Fatal("startup scan hid its progress")
	}
	// The startup scan's own reveal; Update schedules one only when busy turns on.
	if !slices.Contains(collectMsgs(m.Init()), tea.Msg(busyRevealMsg{m.busyGeneration})) {
		t.Fatal("startup scheduled no reveal")
	}
	// Its first snapshot arrives with a refresh queued behind it.
	live := testModel().snapshot
	m.pending = true
	m.pendingRefresh = monitor.RefreshRequest{Worktrees: []string{"/repo"}}
	next, _ := m.Update(refreshMsg{result: monitor.RefreshResult{Snapshot: live, Full: true}})
	if got := next.(model); !got.busy || !showsBusy(got) {
		t.Fatal("the first snapshot hid the startup scan's queued refresh")
	}
	cancelModel(next.(model))
}

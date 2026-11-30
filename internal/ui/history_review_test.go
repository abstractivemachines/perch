package ui

import (
	"github.com/abstractivemachines/branchwatch/internal/monitor"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReviewDeletedDirectoryIsNotHistoryFile(t *testing.T) {
	m := historyFixture(t)
	root := m.current().Path
	name := filepath.Join("sub", "deep", "nested.txt")
	dir := filepath.Join(root, "sub", "deep")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, name), []byte("content"), 0600); err != nil {
		t.Fatal(err)
	}
	m.snapshot.Repositories[0].Worktrees[0].Status = &monitor.Status{Unstaged: 1, Changes: []monitor.Change{{Path: name, Index: ".", Worktree: "M", Kind: "tracked"}}}
	next := copyActivitySnapshot(m.snapshot)
	next.Repositories[0].Worktrees[0].Status.Changes[0].Worktree = "D"
	if err := os.RemoveAll(filepath.Join(root, "sub")); err != nil {
		t.Fatal(err)
	}
	m.recordSnapshotActivity(next)
	var names []string
	for _, r := range m.historyRecords {
		if r.File != "" {
			names = append(names, r.File)
		}
	}
	for _, name := range names {
		if name == "sub" || name == filepath.Join("sub", "deep") {
			t.Fatalf("deleted directories recorded as files: %v", names)
		}
	}
	// The deleted file itself is still recorded; an empty history would also
	// pass the directory check above.
	recorded := false
	for _, r := range m.historyRecords {
		recorded = recorded || (r.File == name && r.Action == "deleted")
	}
	if !recorded {
		t.Fatalf("deleted file not recorded: %v", names)
	}
}
func TestReviewIncompleteInventoryDoesNotClaimRemoval(t *testing.T) {
	m := historyFixture(t)
	r := activityRecord{RepoKey: repoKey(m.snapshot.Repositories[0]), Worktree: m.current().Path, File: "file.txt"}
	m.snapshot.Complete = false
	m.snapshot.Repositories[0].Worktrees = nil
	m.snapshot.Repositories[0].Errors = []string{"git worktree list timed out"}
	got := m.historyCurrent(r)
	if strings.Contains(got, "removed") || got != "current state unavailable" {
		t.Fatalf("failed inventory reported %q", got)
	}
}
func TestReviewExplicitlyMonitoredOtherRetainsHistory(t *testing.T) {
	m := historyFixture(t)
	root := m.current().Path
	m.opts.Paths = []string{root}
	m.snapshot.Repositories[0].Ownership.Group = "other"
	m.snapshot.Repositories[0].InventoryOnly = false
	m.recordActivity([]string{filepath.Join(root, "file.txt")})
	if len(m.historyRecords) == 0 {
		t.Fatal("fixture did not capture event")
	}
	if len(m.historyRows()) == 0 {
		t.Fatal("explicitly monitored Other history entirely hidden")
	}
}

func TestHistoryCacheTracksWindowAndExpiry(t *testing.T) {
	m := historyFixture(t)
	m.recordActivity([]string{filepath.Join(m.current().Path, "file.txt")})
	m.cacheHistoryRows()
	cache := m.historyCache
	if !m.validHistoryCache() || len(m.historyRows()) == 0 {
		t.Fatal("missing cache")
	}
	m.cacheHistoryRows()
	if m.historyCache != cache {
		t.Fatal("unchanged history rebuilt")
	}
	m.clock = m.clock.Add(13 * time.Hour)
	if m.validHistoryCache() || len(m.historyRows()) != 0 {
		t.Fatal("expired records remained cached")
	}
	m.historyHours = 24
	m.cacheHistoryRows()
	if len(m.historyRows()) == 0 || m.historyCache == cache {
		t.Fatal("window change did not restore matching records")
	}
	m.scope = "other"
	if m.validHistoryCache() || len(m.historyRows()) != 0 {
		t.Fatal("scope change reused incompatible history")
	}
}

func TestHistoryMissingPathNeedsFileEvidence(t *testing.T) {
	m := historyFixture(t)
	root := m.current().Path
	dir := filepath.Join(root, "emptydir")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	m.recordActivity([]string{dir})
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	m.recordActivity([]string{dir})
	for _, r := range m.historyRecords {
		if r.File == "emptydir" {
			t.Fatal("removed empty directory became a historical file")
		}
	}
	file := filepath.Join(root, "previously-observed.txt")
	if err := os.WriteFile(file, []byte("observed\n"), 0600); err != nil {
		t.Fatal(err)
	}
	m.recordActivity([]string{file})
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	m.recordActivity([]string{file})
	found := false
	for _, r := range m.historyRecords {
		if r.File == "previously-observed.txt" {
			found = true
			if r.Action != "deleted" {
				t.Fatal("known deleted file lost history")
			}
		}
	}
	if !found {
		t.Fatal("known deleted file was filtered out")
	}
}

func TestHistoryExplicitOtherSurvivesRepositoryRemoval(t *testing.T) {
	m := historyFixture(t)
	root := m.current().Path
	m.opts.Paths = []string{root}
	m.snapshot.Repositories[0].Ownership.Group = "other"
	m.recordActivity([]string{filepath.Join(root, "file.txt")})
	if len(m.historyRows()) == 0 {
		t.Fatal("explicit live Other is hidden")
	}
	m.snapshot.Repositories = nil
	if len(m.historyRows()) == 0 {
		t.Fatal("explicit saved history vanished with repository")
	}
	m.opts.Paths = nil
	if len(m.historyRows()) != 0 {
		t.Fatal("saved Other history leaked into unrestricted discovery")
	}
}

package monitor

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
)

func lowerOutputLimit(t *testing.T, limit int) {
	t.Helper()
	previous := maxOutput.Swap(int64(limit))
	t.Cleanup(func() { maxOutput.Store(previous) })
}

func nextRefresh(t *testing.T, events <-chan Notice) Notice {
	t.Helper()
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	for {
		select {
		case notice, open := <-events:
			if !open || notice.Error != "" {
				t.Fatalf("watcher stopped or failed: %+v", notice)
			}
			if notice.Refresh {
				return notice
			}
		case <-timer.C:
			t.Fatal("relevant filesystem change did not refresh")
		}
	}
}

// On macOS, Git's memory-mapped read of .git/index updates its access time and
// kqueue reports that as Chmod. Each scan used to schedule the next one.
func TestGitReadsDoNotRetriggerTheWatcher(t *testing.T) {
	repo, home, w := filteredWatcherFixture(t)
	snapshot := ScanRoots(context.Background(), []string{repo}, []string{home}, 1)
	w.Update(snapshot, []string{home})
	waitRefresh(t, w.Events)
	for range 2 {
		ScanRoots(context.Background(), []string{repo}, []string{home}, 1)
		expectIdle(t, w.Events)
	}
	// A real permission change still counts: Git reports executable bits.
	if err := os.Chmod(filepath.Join(repo, "file.txt"), 0755); err != nil {
		t.Fatal(err)
	}
	waitRefresh(t, w.Events)
	// Truncation is only a Chmod on macOS, and keeps the mode.
	if err := os.Truncate(filepath.Join(repo, "file.txt"), 0); err != nil {
		t.Fatal(err)
	}
	waitRefresh(t, w.Events)
}

func TestStatTrackerCountsRealChangesOnly(t *testing.T) {
	file := filepath.Join(t.TempDir(), "script.sh")
	writeTest(t, file, "echo\n")
	info, err := os.Lstat(file)
	if err != nil {
		t.Fatal(err)
	}
	if statusChanged(info).IsZero() {
		t.Skip("no status-change time on this platform")
	}
	time.Sleep(2100 * time.Millisecond) // Let the creation's status change age.
	modes := statTracker{}
	if modes.changed(file, true) {
		t.Fatal("a Chmod with an old status-change time (an access-time update) counted")
	}
	if modes.changed(file, true) {
		t.Fatal("an unchanged file counted")
	}
	if err := os.Chmod(file, 0755); err != nil {
		t.Fatal(err)
	}
	if !modes.changed(file, true) {
		t.Fatal("executable-bit change ignored")
	}
	if err := os.Truncate(file, 0); err != nil {
		t.Fatal(err)
	}
	if !modes.changed(file, true) {
		t.Fatal("truncation (only a Chmod on macOS) ignored")
	}
}

func TestLockFileInBareRepositoryWorktreeIsSource(t *testing.T) {
	origin := fixture(t)
	bare := filepath.Join(filepath.Dir(origin), "project")
	gitTest(t, filepath.Dir(origin), "clone", "--bare", origin, bare)
	main := filepath.Join(bare, "main")
	gitTest(t, bare, "worktree", "add", main, "main")
	snapshot := Scan(context.Background(), []string{bare}, 1)
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	defer watcher.Close()
	rules, _, err := updateWatches(context.Background(), watcher, watchSet{snapshot: snapshot})
	if err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(main, "Cargo.lock")
	writeTest(t, lock, "version = 3\n")
	event := fsnotify.Event{Name: lock, Op: fsnotify.Write}
	if !rules.relevant(event) {
		t.Fatal("a lock file in a bare repository's worktree was treated as Git bookkeeping")
	}
	if request := rules.request(event); !slices.Contains(request.Worktrees, main) || len(request.Repositories) != 0 {
		t.Fatalf("source edit inside bare metadata: %+v", request)
	}
}

func TestManyChangedFilesReloadWorktreesWithoutFullRescan(t *testing.T) {
	var files []string
	for i := range 600 {
		files = append(files, fmt.Sprintf("/w/file-%03d.txt", i))
	}
	request := RefreshRequest{Worktrees: []string{"/w"}}.Merge(RefreshRequest{Worktrees: []string{"/w"}, Files: files})
	if request.Full || request.Identity || !slices.Equal(request.Files, []string{"/w"}) {
		t.Fatalf("file overflow widened the refresh: %+v", request)
	}
	result := RefreshResult{Worktrees: []string{"/w", "/v"}, Files: append(slices.Clone(request.Files), "/v/one.txt")}
	if !result.AffectsDiff("/w", "any.txt") || !result.AffectsDiff("/v", "one.txt") || result.AffectsDiff("/v", "two.txt") {
		t.Fatal("collapsed worktree or narrowed worktree reloaded the wrong diffs")
	}
	// A worktree that Files does not mention reloads all of its diffs, even
	// when another worktree's file event was merged into the same request.
	result = RefreshResult{Worktrees: []string{"/w", "/v"}, Files: []string{"/v/one.txt"}}
	if !result.AffectsDiff("/w", "any.txt") {
		t.Fatal("another worktree's file event narrowed this worktree's reload")
	}
}

func TestBulkSourceWritesStayScoped(t *testing.T) {
	repo, home, w := filteredWatcherFixture(t)
	snapshot := ScanRoots(context.Background(), []string{repo}, []string{home}, 1)
	w.Update(snapshot, []string{home})
	waitRefresh(t, w.Events)
	for i := range 600 {
		writeTest(t, filepath.Join(repo, fmt.Sprintf("bulk-%03d.txt", i)), "x\n")
	}
	notice := nextRefresh(t, w.Events)
	if notice.Request.Full || notice.Request.Identity || !slices.Contains(notice.Request.Worktrees, repo) {
		t.Fatalf("bulk edit escalated to a full rescan: %+v", notice.Request)
	}
}

func TestIndexWritesRefreshOnlyTheirWorktree(t *testing.T) {
	repo := fixture(t)
	linked := filepath.Join(filepath.Dir(repo), "linked")
	gitTest(t, repo, "worktree", "add", linked, "-b", "linked")
	snapshot := Scan(context.Background(), []string{repo}, 1)
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	defer watcher.Close()
	rules, _, err := updateWatches(context.Background(), watcher, watchSet{snapshot: snapshot})
	if err != nil {
		t.Fatal(err)
	}
	common := canonicalPath(filepath.Join(repo, ".git"))
	for index, worktree := range map[string]string{filepath.Join(common, "index"): repo, filepath.Join(common, "worktrees", "linked", "index"): linked} {
		request := rules.request(fsnotify.Event{Name: index, Op: fsnotify.Create})
		if len(request.Repositories) != 0 || !slices.Equal(request.Worktrees, []string{worktree}) || request.Rewatch {
			t.Fatalf("index %s: %+v", index, request)
		}
	}
	if request := rules.request(fsnotify.Event{Name: filepath.Join(common, "HEAD"), Op: fsnotify.Write}); !slices.Contains(request.Repositories, repo) {
		t.Fatalf("HEAD change did not refresh the repository: %+v", request)
	}
	for _, name := range []string{"index.lock", "FETCH_HEAD", filepath.Join("refs", "heads", "main.lock")} {
		if rules.relevant(fsnotify.Event{Name: filepath.Join(common, name), Op: fsnotify.Create}) {
			t.Fatalf("Git bookkeeping %s treated as a change", name)
		}
	}
	if _, watched := rules.directories[filepath.Join(common, "logs")]; watched {
		t.Fatal("reflogs are watched")
	}
}

func TestMetadataRefreshRebuildsWatchesOnlyForInventoryChanges(t *testing.T) {
	repo := fixture(t)
	ctx := context.Background()
	snapshot := Scan(ctx, []string{repo}, 1)
	result := RefreshIncremental(ctx, snapshot, RefreshRequest{Repositories: []string{repo}}, []string{repo}, nil, 1, Identity{}, nil, nil)
	if result.Full || result.UpdateWatches || !result.SaveInventory {
		t.Fatalf("unchanged repository rebuilt watches: %+v", result)
	}
	gitTest(t, repo, "worktree", "add", filepath.Join(filepath.Dir(repo), "added"), "-b", "added")
	result = RefreshIncremental(ctx, result.Snapshot, RefreshRequest{Repositories: []string{repo}}, []string{repo}, nil, 1, Identity{}, nil, nil)
	if !result.UpdateWatches {
		t.Fatal("new worktree did not update watches")
	}
}

func TestReplayedRemovedWorktreeDoesNotForceFullRescan(t *testing.T) {
	repo := fixture(t)
	ctx := context.Background()
	snapshot := Scan(ctx, []string{repo}, 1)
	gone := filepath.Join(filepath.Dir(repo), "removed-checkout")
	result := RefreshIncremental(ctx, snapshot, RefreshRequest{Worktrees: []string{gone}}, []string{repo}, nil, 1, Identity{}, nil, nil)
	if result.Full {
		t.Fatal("a removed worktree's path forced a full rescan")
	}
}

func TestWatchWalkReportsRepositoryMissingFromSnapshot(t *testing.T) {
	repo := fixture(t)
	home := filepath.Dir(repo)
	snapshot := Scan(context.Background(), []string{repo}, 1)
	later := filepath.Join(home, "created-later")
	if err := os.Mkdir(later, 0755); err != nil {
		t.Fatal(err)
	}
	gitTest(t, later, "init", "-b", "main")
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	defer watcher.Close()
	rules, _, _ := updateWatches(context.Background(), watcher, watchSet{snapshot: snapshot, roots: []string{home}})
	if !slices.Contains(rules.unknown, later) || slices.Contains(rules.unknown, repo) {
		t.Fatalf("unknown repositories: %v", rules.unknown)
	}
}

func TestWatchRegistrationStopsAtDescriptorBudget(t *testing.T) {
	repo := fixture(t)
	for i := range 20 {
		directory := filepath.Join(repo, fmt.Sprintf("dir-%02d", i))
		if err := os.Mkdir(directory, 0755); err != nil {
			t.Fatal(err)
		}
		for j := range 5 {
			writeTest(t, filepath.Join(directory, fmt.Sprintf("f%d", j)), "x\n")
		}
	}
	snapshot := Scan(context.Background(), []string{repo}, 1)
	register := func() ([]string, error) {
		watcher, err := fsnotify.NewWatcher()
		if err != nil {
			t.Fatal(err)
		}
		defer watcher.Close()
		_, _, err = updateWatches(context.Background(), watcher, watchSet{snapshot: snapshot})
		return watcher.WatchList(), err
	}
	cost := func(directories []string) int {
		total := 0
		for _, directory := range directories {
			total += watchDescriptorCost(directory)
		}
		return total
	}
	all, err := register()
	if err != nil {
		t.Fatal(err)
	}
	budget := cost(all) / 2
	descriptorBudgetOverride.Store(int64(budget))
	t.Cleanup(func() { descriptorBudgetOverride.Store(0) })
	limited, err := register()
	if err == nil || !strings.Contains(err.Error(), "open files") {
		t.Fatalf("budget not enforced: %v", err)
	}
	// On kqueue each directory costs one descriptor plus one per entry; a
	// per-directory count would register more than the budget allows.
	if len(limited) == 0 || len(limited) >= len(all) || cost(limited) > budget {
		t.Fatalf("registered %d of %d directories costing %d of %d", len(limited), len(all), cost(limited), budget)
	}
}

func TestFullScanFollowUpIsScoped(t *testing.T) {
	w := &Watcher{updates: make(chan watchSet, 1)}
	w.UpdateResult(RefreshResult{Snapshot: Snapshot{SchemaVersion: 1}, Full: true, UpdateWatches: true, SaveInventory: true}, nil)
	if set := <-w.updates; set.reconcile.Full || !set.reconcile.Configuration || !set.reconcile.Rewatch || len(set.reconcile.Discovery) != 0 {
		t.Fatalf("follow-up after a full scan: %+v", set.reconcile)
	}
}

func TestRepositoryCreatedDuringStartupIsDiscovered(t *testing.T) {
	repo, home, w := filteredWatcherFixture(t)
	snapshot := ScanRoots(context.Background(), []string{repo}, []string{home}, 1)
	later := filepath.Join(home, "created-during-scan")
	if err := os.Mkdir(later, 0755); err != nil {
		t.Fatal(err)
	}
	gitTest(t, later, "init", "-b", "main")
	w.UpdateResult(RefreshResult{Snapshot: snapshot, Full: true, UpdateWatches: true, SaveInventory: true}, []string{home})
	notice := nextRefresh(t, w.Events)
	if notice.Request.Full || !notice.Request.Configuration || !slices.Contains(notice.Request.Discovery, later) {
		t.Fatalf("registration follow-up: %+v", notice.Request)
	}
}

func TestLargeIndexDoesNotBreakStatus(t *testing.T) {
	repo := fixture(t)
	for i := range 300 {
		writeTest(t, filepath.Join(repo, fmt.Sprintf("tracked-%03d.txt", i)), "x\n")
	}
	gitTest(t, repo, "add", ".")
	gitTest(t, repo, "commit", "-m", "many files")
	// The index listing now exceeds the output limit; it streams instead.
	lowerOutputLimit(t, 4096)
	worktree := Scan(context.Background(), []string{repo}, 1).Repositories[0].Worktrees[0]
	if worktree.Error != "" || worktree.Status == nil {
		t.Fatalf("large index failed status: %q", worktree.Error)
	}
}

func TestHugeUntrackedTreeCollapsesInsteadOfFailing(t *testing.T) {
	repo := fixture(t)
	generated := filepath.Join(repo, "generated")
	if err := os.Mkdir(generated, 0755); err != nil {
		t.Fatal(err)
	}
	for i := range 200 {
		writeTest(t, filepath.Join(generated, fmt.Sprintf("output-%03d.txt", i)), "x\n")
	}
	lowerOutputLimit(t, 1024) // Status gets four times this.
	worktree := Scan(context.Background(), []string{repo}, 1).Repositories[0].Worktrees[0]
	if worktree.Error != "" || worktree.Status == nil || len(worktree.Status.Changes) != 1 || worktree.Status.Changes[0].Path != "generated/" {
		t.Fatalf("untracked overflow: error %q status %+v", worktree.Error, worktree.Status)
	}
}

func TestOversizedOutputReportsTheLimit(t *testing.T) {
	repo := fixture(t)
	lowerOutputLimit(t, 16)
	_, err := git(context.Background(), repo, "log", "--format=%H %s")
	if err == nil || !strings.Contains(err.Error(), "exceeds the size limit") || strings.Contains(err.Error(), "broken pipe") {
		t.Fatalf("overflow error: %v", err)
	}
}

func TestLargeDiffIsPreviewedNotRejected(t *testing.T) {
	repo := fixture(t)
	writeTest(t, filepath.Join(repo, "file.txt"), strings.Repeat("a changed line of text\n", 40000))
	lowerOutputLimit(t, 64<<10)
	diff, err := FileDiff(context.Background(), repo, Change{Path: "file.txt", Kind: "tracked", Index: ".", Worktree: "M"}, false)
	if err != nil || !diff.Truncated || len(diff.Text) != previewLimit {
		t.Fatalf("large diff: err %v truncated %v length %d", err, diff.Truncated, len(diff.Text))
	}
}

func TestBinaryNoticeIsDetectedOnce(t *testing.T) {
	if !trimDiff([]byte("diff --git a/x b/x\nindex 1..2 100644\nBinary files a/x and b/x differ\n")).Binary {
		t.Fatal("Git binary notice not detected")
	}
	if trimDiff([]byte("@@ -1 +1 @@\n-old\n+Binary files are mentioned in this line\n")).Binary {
		t.Fatal("patch content mistaken for a binary notice")
	}
}

// A renamed file's original path is its own status record; a name that looks
// like a branch header used to report "HEAD changed during scan" forever.
func TestRenamedFileNamedLikeAStatusHeaderIsNotARace(t *testing.T) {
	repo := fixture(t)
	odd := "# branch.oid 0000000000000000000000000000000000000000"
	writeTest(t, filepath.Join(repo, odd), "content\n")
	gitTest(t, repo, "add", ".")
	gitTest(t, repo, "commit", "-m", "odd name")
	gitTest(t, repo, "mv", odd, "renamed.txt")
	worktree := Scan(context.Background(), []string{repo}, 1).Repositories[0].Worktrees[0]
	if worktree.Error != "" || worktree.Status == nil || worktree.Status.Staged != 1 {
		t.Fatalf("rename misread as a race: %q %+v", worktree.Error, worktree.Status)
	}
}

// Undoing a first commit deletes the branch ref. A worktree listed with that
// commit must not be shown as "no commits" beside the stale HEAD.
func TestDeletedBranchRefAfterInventoryIsARace(t *testing.T) {
	repo := fixture(t)
	worktree := Scan(context.Background(), []string{repo}, 1).Repositories[0].Worktrees[0]
	if strings.Trim(worktree.Head, "0") == "" {
		t.Fatalf("fixture HEAD not listed: %q", worktree.Head)
	}
	gitTest(t, repo, "update-ref", "-d", "HEAD")
	inspect(context.Background(), &worktree)
	if !strings.Contains(worktree.Error, "HEAD changed during scan") {
		t.Fatalf("stale HEAD accepted: state %q, error %q", worktree.State(), worktree.Error)
	}
}

func TestGlobalRemoteSettingDoesNotHideLocalOwnership(t *testing.T) {
	repo := fixture(t)
	global := filepath.Join(t.TempDir(), "gitconfig")
	writeTest(t, global, "[remote]\n\tpushDefault = origin\n")
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	repository := Scan(context.Background(), []string{repo}, 1).Repositories[0]
	if ownership := AssessOwnership(context.Background(), repository, Identity{}); ownership.Group != "owned" {
		t.Fatalf("global remote.pushDefault blocked local inference: %+v", ownership)
	}
}

func TestPartialScanStillSavesInventory(t *testing.T) {
	directory := t.TempDir()
	repo := fixture(t)
	snapshot := Scan(context.Background(), []string{repo}, 1)
	snapshot.Complete = false
	if err := SaveInventory(directory, []string{repo}, nil, snapshot); err != nil {
		t.Fatal(err)
	}
	if loaded, err := LoadInventory(directory, []string{repo}, nil); err != nil || len(loaded.Repositories) != 1 {
		t.Fatalf("partial inventory not cached: %v", err)
	}
}

func TestCacheFollowsXDGCacheHomeOnEveryPlatform(t *testing.T) {
	base := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", base)
	if file, _, err := cacheFile("", []string{"/repo"}, nil); err != nil || filepath.Dir(file) != filepath.Join(base, "perch") {
		t.Fatalf("cache file %s: %v", file, err)
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", "relative/ignored")
	if file, _, err := cacheFile("", []string{"/repo"}, nil); err != nil || filepath.Dir(file) != filepath.Join(home, ".cache", "perch") {
		t.Fatalf("fallback cache file %s: %v", file, err)
	}
}

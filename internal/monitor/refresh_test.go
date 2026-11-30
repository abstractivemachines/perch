package monitor

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
)

func logGitCalls(t *testing.T) func() string {
	t.Helper()
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	log := filepath.Join(dir, "calls")
	t.Setenv("BRANCHWATCH_REAL_GIT", real)
	t.Setenv("BRANCHWATCH_GIT_LOG", log)
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte("#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$BRANCHWATCH_GIT_LOG\"\nexec \"$BRANCHWATCH_REAL_GIT\" \"$@\"\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return func() string { b, _ := os.ReadFile(log); return string(b) }
}

func TestSourceRefreshInspectsOnlyAffectedWorktree(t *testing.T) {
	repo, other := fixture(t), fixture(t)
	linked := filepath.Join(t.TempDir(), "linked")
	gitTest(t, repo, "worktree", "add", "-b", "topic", linked)
	ctx := context.Background()
	previous := Refresh(ctx, []string{repo, other}, nil, 4, Identity{}, nil)
	if !previous.Complete {
		t.Fatal("invalid fixture")
	}
	before := previous.Repositories[0].Worktrees[1].Status
	writeTest(t, filepath.Join(linked, "file.txt"), "changed\n")
	readLog := logGitCalls(t)
	request := RefreshRequest{Worktrees: []string{linked}, Files: []string{filepath.Join(linked, "file.txt")}}
	result := RefreshIncremental(ctx, previous, request, []string{repo, other}, nil, 4, Identity{}, nil, nil)
	if !result.Snapshot.Complete || result.Full || result.UpdateWatches || result.SaveInventory || !result.Affects(linked) || result.Affects(repo) {
		t.Fatalf("wrong scope: %+v", result)
	}
	if !result.Snapshot.Repositories[0].Worktrees[1].Status.Dirty() || before.Dirty() {
		t.Fatal("source update missing or previous snapshot mutated")
	}
	if !reflect.DeepEqual(previous.Repositories[1], result.Snapshot.Repositories[1]) || !reflect.DeepEqual(previous.Repositories[0].Worktrees[0], result.Snapshot.Repositories[0].Worktrees[0]) {
		t.Fatal("unrelated observations changed")
	}
	for _, forbidden := range []string{"-C " + repo + " ", "-C " + other + " ", "worktree list", "for-each-ref", " log ", "--show-origin"} {
		if strings.Contains(readLog(), forbidden) {
			t.Fatalf("source edit did unrelated inspection %q:\n%s", forbidden, readLog())
		}
	}
	if !result.AffectsDiff(linked, "file.txt") || result.AffectsDiff(linked, "elsewhere.txt") {
		t.Fatal("diff invalidation ignores the event path")
	}
}

func TestScopedMetadataDiscoversLinkedCheckoutAndRecoversHeadRace(t *testing.T) {
	repo, other := fixture(t), fixture(t)
	ctx := context.Background()
	previous := Refresh(ctx, []string{repo, other}, nil, 2, Identity{}, nil)
	linked := filepath.Join(t.TempDir(), "linked")
	gitTest(t, repo, "worktree", "add", "-b", "topic", linked)
	result := RefreshIncremental(ctx, previous, RefreshRequest{Repositories: []string{repo}}, []string{repo, other}, nil, 2, Identity{}, nil, nil)
	if !result.Snapshot.Complete || len(result.Snapshot.Repositories[0].Worktrees) != 2 || !result.UpdateWatches || !result.SaveInventory || !result.Affects(linked) || result.Affects(other) {
		t.Fatal("scoped metadata lost new worktree or refreshed unrelated repo")
	}
	gitTest(t, linked, "checkout", "-b", "switched")
	result = RefreshIncremental(ctx, result.Snapshot, RefreshRequest{Worktrees: []string{linked}}, []string{repo, other}, nil, 2, Identity{}, nil, nil)
	if !result.Snapshot.Complete || result.Snapshot.Repositories[0].Worktrees[1].Branch != "switched" || !result.AffectsDiff(linked, "file.txt") {
		t.Fatal("source/HEAD race did not reconcile repository metadata")
	}
}

func TestScopedDiscoveryAddsAndRemovesWithoutRescanningKnownRepos(t *testing.T) {
	repo := fixture(t)
	root := filepath.Dir(repo)
	ctx := context.Background()
	previous := Refresh(ctx, nil, []string{root}, 2, Identity{}, nil)
	next := filepath.Join(root, "new-project")
	if err := os.Mkdir(next, 0755); err != nil {
		t.Fatal(err)
	}
	gitTest(t, next, "init", "-b", "main")
	readLog := logGitCalls(t)
	result := RefreshIncremental(ctx, previous, RefreshRequest{Discovery: []string{root}}, nil, []string{root}, 2, Identity{}, nil, nil)
	if !result.Snapshot.Complete || len(result.Snapshot.Repositories) != 2 || !result.SaveInventory || !result.UpdateWatches {
		t.Fatal("new repository not merged")
	}
	if strings.Contains(readLog(), "-C "+repo+" ") {
		t.Fatal("discovery re-inspected an unchanged known repository")
	}
	if err := os.RemoveAll(next); err != nil {
		t.Fatal(err)
	}
	result = RefreshIncremental(ctx, result.Snapshot, RefreshRequest{Discovery: []string{root}}, nil, []string{root}, 2, Identity{}, nil, nil)
	if !result.Snapshot.Complete || len(result.Snapshot.Repositories) != 1 || result.Snapshot.Repositories[0].Path != repo {
		t.Fatal("deleted repository retained or unrelated repo lost")
	}
	outside := fixture(t)
	result = RefreshIncremental(ctx, result.Snapshot, RefreshRequest{Discovery: []string{filepath.Dir(outside)}}, nil, []string{root}, 2, Identity{}, nil, nil)
	if len(result.Snapshot.Repositories) != 1 {
		t.Fatal("discovery escaped configured roots")
	}
}

func TestScopedRefreshKeepsOtherPassiveAndReclassifiesConfig(t *testing.T) {
	repo, identity := otherFixture(t)
	ctx := context.Background()
	root := filepath.Dir(repo)
	previous := Refresh(ctx, nil, []string{root}, 2, identity, nil)
	result := RefreshIncremental(ctx, previous, RefreshRequest{Repositories: []string{repo}}, nil, []string{root}, 2, identity, nil, nil)
	if !result.Snapshot.Repositories[0].InventoryOnly || result.Snapshot.Repositories[0].Worktrees[0].Status != nil {
		t.Fatal("refresh scope became an explicit monitoring opt-in")
	}
	gitTest(t, repo, "remote", "set-url", "origin", "https://github.com/developer/repo.git")
	result = RefreshIncremental(ctx, result.Snapshot, RefreshRequest{Repositories: []string{repo}}, nil, []string{root}, 2, identity, nil, nil)
	if result.Snapshot.Repositories[0].InventoryOnly || result.Snapshot.Repositories[0].Worktrees[0].Status == nil {
		t.Fatal("remote config did not restore monitoring")
	}
}

func TestWatchRequestsSeparateSourcesMetadataConfigAndDiscovery(t *testing.T) {
	repo, root, _ := filteredWatcherFixture(t)
	ctx := context.Background()
	snapshot := Refresh(ctx, nil, []string{root}, 2, Identity{}, nil)
	native, err := fsnotify.NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	defer native.Close()
	rules, _, err := updateWatches(ctx, native, watchSet{snapshot: snapshot, roots: []string{root}})
	if err != nil {
		t.Fatal(err)
	}
	for _, op := range []fsnotify.Op{fsnotify.Write, fsnotify.Create, fsnotify.Remove, fsnotify.Chmod} {
		r := rules.request(fsnotify.Event{Name: filepath.Join(repo, "file.txt"), Op: op})
		if r.Full || r.Configuration || r.Rewatch || len(r.Repositories)+len(r.Discovery) != 0 || !slices.Equal(r.Worktrees, []string{repo}) {
			t.Fatalf("ordinary edit widened scope: %+v", r)
		}
	}
	r := rules.request(fsnotify.Event{Name: filepath.Join(repo, ".git", "HEAD"), Op: fsnotify.Write})
	if r.Full || r.Configuration || !slices.Equal(r.Repositories, []string{repo}) {
		t.Fatalf("HEAD not scoped to repository: %+v", r)
	}
	r = rules.request(fsnotify.Event{Name: filepath.Join(root, ".gitconfig"), Op: fsnotify.Write})
	if !r.Configuration || r.Full {
		t.Fatalf("global config unnecessarily rediscovered filesystem: %+v", r)
	}
	dir := filepath.Join(root, "src", "owner", "new-project")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	r = rules.request(fsnotify.Event{Name: dir, Op: fsnotify.Create})
	if r.Full || !slices.Equal(r.Discovery, []string{dir}) || !r.Rewatch {
		t.Fatalf("directory creation did not target discovery: %+v", r)
	}
}

func TestRefreshRequestMergeIsBoundedAndImmutable(t *testing.T) {
	r := RefreshRequest{Worktrees: []string{"one"}, Files: []string{"one/a"}}
	copy := r
	for i := 0; i < 600; i++ {
		r = r.Merge(RefreshRequest{Worktrees: []string{"two"}, Files: []string{fmt.Sprintf("two/%d", i)}})
	}
	// Many files collapse to their worktrees instead of a full rescan.
	if r.Full || !slices.Equal(r.Worktrees, []string{"one", "two"}) || !slices.Equal(r.Files, r.Worktrees) || !slices.Equal(copy.Worktrees, []string{"one"}) || !slices.Equal(copy.Files, []string{"one/a"}) {
		t.Fatalf("file overflow widened the scope or modified a command's request: %+v", r)
	}
	for i := 0; i < 600; i++ {
		r = r.Merge(RefreshRequest{Worktrees: []string{fmt.Sprintf("tree-%d", i)}})
	}
	if !r.Full {
		t.Fatal("too many invalidated worktrees did not fall back to a full refresh")
	}
}

func TestIncrementalInitializationOfExplicitEmptyRepository(t *testing.T) {
	_ = fixture(t)
	repo := t.TempDir()
	ctx := context.Background()
	previous := Refresh(ctx, []string{repo}, nil, 1, Identity{}, nil)
	native, err := fsnotify.NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	defer native.Close()
	rules, _, err := updateWatches(ctx, native, watchSet{snapshot: previous})
	if err != nil {
		t.Fatal(err)
	}
	gitTest(t, repo, "init", "-b", "new-main")
	event := fsnotify.Event{Name: filepath.Join(repo, ".git"), Op: fsnotify.Create}
	if !rules.relevant(event) {
		t.Fatal("initialization not observed")
	}
	request := rules.request(event)
	if request.Full || !slices.Equal(request.Repositories, []string{repo}) {
		t.Fatalf("explicit initialization routed incorrectly: %+v", request)
	}
	result := RefreshIncremental(ctx, previous, request, []string{repo}, nil, 1, Identity{}, nil, nil)
	if !result.Snapshot.Complete || len(result.Snapshot.Repositories) != 1 || len(result.Snapshot.Repositories[0].Worktrees) != 1 || result.Snapshot.Repositories[0].Worktrees[0].Branch != "new-main" {
		t.Fatal("explicit repository stayed invalid after git init")
	}
}

func TestDeletedMainWithBrokenLinkedCheckoutReplacesOriginalObservation(t *testing.T) {
	repo := fixture(t)
	linked := filepath.Join(t.TempDir(), "linked")
	gitTest(t, repo, "worktree", "add", "-b", "topic", linked)
	ctx := context.Background()
	previous := Refresh(ctx, nil, []string{filepath.Dir(repo)}, 2, Identity{}, nil)
	if err := os.RemoveAll(repo); err != nil {
		t.Fatal(err)
	}
	result := RefreshIncremental(ctx, previous, RefreshRequest{Repositories: []string{repo}}, nil, []string{filepath.Dir(repo)}, 2, Identity{}, nil, nil)
	if result.Snapshot.Complete || len(result.Snapshot.Repositories) != 1 || len(result.Snapshot.Repositories[0].Errors) == 0 || len(result.Snapshot.Repositories[0].Worktrees) != 0 {
		t.Fatalf("retained stale observations or duplicated broken checkout: %+v", result.Snapshot)
	}
}

func TestIncrementalRecoveryReplacesIdentityAndDiscoveryWarnings(t *testing.T) {
	repo := fixture(t)
	ctx := context.Background()
	previous := Refresh(ctx, []string{repo}, nil, 1, Identity{Warning: "account unavailable"}, nil)
	if !previous.Complete || len(previous.Warnings) != 1 {
		t.Fatal("invalid identity fixture")
	}
	result := RefreshIncremental(ctx, previous, RefreshRequest{Configuration: true, Identity: true}, []string{repo}, nil, 1, Identity{}, nil, nil)
	if !result.Snapshot.Complete || len(result.Snapshot.Warnings) != 0 {
		t.Fatalf("recovered account left stale warning: %+v", result.Snapshot.Warnings)
	}
	root := filepath.Join(t.TempDir(), "future")
	previous = Refresh(ctx, nil, []string{root}, 1, Identity{}, nil)
	if previous.Complete || len(previous.Warnings) == 0 {
		t.Fatal("invalid discovery fixture")
	}
	if err := os.Mkdir(root, 0755); err != nil {
		t.Fatal(err)
	}
	gitTest(t, root, "init", "-b", "main")
	result = RefreshIncremental(ctx, previous, RefreshRequest{Discovery: []string{root}}, nil, []string{root}, 1, Identity{}, nil, nil)
	if !result.Snapshot.Complete || len(result.Snapshot.Warnings) != 0 || len(result.Snapshot.Repositories) != 1 {
		t.Fatal("recovered discovery left stale warning")
	}
}

func TestDiscoveryAndConfigurationInvalidationsAreCombined(t *testing.T) {
	repo, root, _ := filteredWatcherFixture(t)
	newRepo := filepath.Join(root, "src", "owner", "new-project")
	gitTest(t, repo, "config", "include.path", filepath.Join(newRepo, "local.gitconfig"))
	ctx := context.Background()
	previous := Refresh(ctx, nil, []string{root}, 2, Identity{}, nil)
	native, err := fsnotify.NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	defer native.Close()
	rules, _, err := updateWatches(ctx, native, watchSet{snapshot: previous, roots: []string{root}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(newRepo, 0755); err != nil {
		t.Fatal(err)
	}
	gitTest(t, newRepo, "init", "-b", "main")
	request := rules.request(fsnotify.Event{Name: newRepo, Op: fsnotify.Create})
	if !slices.Contains(request.Repositories, repo) || !slices.Contains(request.Discovery, newRepo) {
		t.Fatalf("one dependency suppressed another: %+v", request)
	}
	result := RefreshIncremental(ctx, previous, request, nil, []string{root}, 2, Identity{}, nil, nil)
	if !result.Snapshot.Complete || len(result.Snapshot.Repositories) != 2 {
		t.Fatal("new repository missed when directory was also a config dependency")
	}
}

func TestRoutingPreservesFullRecoveryAndQueueHealthOrdering(t *testing.T) {
	dir := t.TempDir()
	rules := newWatchRules()
	rules.directories[filepath.Dir(dir)] = watchDiscovery
	rules.dependencies[dir] = RefreshRequest{Full: true}
	if !rules.request(fsnotify.Event{Name: dir, Op: fsnotify.Create}).Full {
		t.Fatal("discovery narrowed overflow recovery")
	}
	events := make(chan Notice, 3)
	events <- Notice{HealthChanged: true, Error: "old error"}
	events <- Notice{HealthChanged: true}
	events <- Notice{Refresh: true}
	enqueueNotice(context.Background(), events, Notice{Refresh: true}, "")
	<-events
	<-events
	n := <-events
	if !n.Refresh || !n.Request.Full || !n.HealthChanged || n.Error != "" {
		t.Fatalf("overflow lost recovery or replayed stale health: %+v", n)
	}
}

func TestIdentityChangeReclassifiesAllKnownRepositoriesWithoutDiscovery(t *testing.T) {
	repo, identity := otherFixture(t)
	other, _ := otherFixture(t)
	ctx := context.Background()
	roots := []string{filepath.Dir(repo), filepath.Dir(other)}
	previous := Refresh(ctx, nil, roots, 2, identity, nil)
	identity.Login = "third-party"
	result := RefreshIncremental(ctx, previous, RefreshRequest{Repositories: []string{repo}}, nil, roots, 2, identity, nil, nil)
	if result.Full || !result.Affects(other) || !result.Snapshot.Complete {
		t.Fatal("changed account did not invalidate all known repository ownership")
	}
	for _, r := range result.Snapshot.Repositories {
		if r.InventoryOnly || r.Ownership.Group != "owned" {
			t.Fatal("another repository retained old account classification")
		}
	}
	identity.ObservedAt = time.Now()
	result = RefreshIncremental(ctx, result.Snapshot, RefreshRequest{Worktrees: []string{repo}}, nil, roots, 2, identity, nil, nil)
	if result.Full || result.UpdateWatches || result.Affects(other) {
		t.Fatal("identity timestamp alone widened a source refresh")
	}
}

func TestNewWatchCoverageRequestsAnotherCoverageCheck(t *testing.T) {
	repo := fixture(t)
	ctx := context.Background()
	previous := Refresh(ctx, []string{repo}, nil, 1, Identity{}, nil)
	request := RefreshRequest{Worktrees: []string{repo}, Rewatch: true, Files: []string{filepath.Join(repo, "new-directory")}}
	result := RefreshIncremental(ctx, previous, request, []string{repo}, nil, 1, Identity{}, nil, nil)
	w := &Watcher{updates: make(chan watchSet, 1)}
	w.UpdateResult(result, nil)
	update := <-w.updates
	if update.reconcile.Full || !update.reconcile.Rewatch || !slices.Contains(update.reconcile.Worktrees, repo) {
		t.Fatal("registration-gap reconciliation lost affected scope or coverage check")
	}
	result = RefreshIncremental(ctx, result.Snapshot, update.reconcile, []string{repo}, nil, 1, Identity{}, nil, nil)
	if !result.UpdateWatches {
		t.Fatal("directories created during registration could remain unwatched")
	}
}

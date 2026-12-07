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
	t.Setenv("PERCH_REAL_GIT", real)
	t.Setenv("PERCH_GIT_LOG", log)
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte("#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$PERCH_GIT_LOG\"\nexec \"$PERCH_REAL_GIT\" \"$@\"\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return func() string { b, _ := os.ReadFile(log); return string(b) }
}

// vanishBeforeGit removes dir once, just before Perch starts a Git process
// there: the window between a refresh checking that a checkout exists and Git
// reading it. An empty before means the first such process; otherwise the
// first whose arguments include it, such as "worktree" for the worktree list a
// scan reads after resolving the repository. With repo set, dir goes the way
// `git worktree remove` takes it, registration included; otherwise it is
// deleted outright. The returned func reports whether the removal ran.
func vanishBeforeGit(t *testing.T, dir, repo, before string) func() bool {
	t.Helper()
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	once := filepath.Join(bin, "removed")
	t.Setenv("PERCH_REAL_GIT", real)
	t.Setenv("PERCH_VANISH_DIR", dir)
	t.Setenv("PERCH_VANISH_REPO", repo)
	t.Setenv("PERCH_VANISH_BEFORE", before)
	t.Setenv("PERCH_VANISH_ONCE", once)
	// mkdir is the once-guard: refreshes run Git on several workers.
	script := `#!/bin/sh
prev=
here=
match=
[ -z "$PERCH_VANISH_BEFORE" ] && match=1
for arg in "$@"; do
	[ "$prev" = -C ] && [ "$arg" = "$PERCH_VANISH_DIR" ] && here=1
	[ "$arg" = "$PERCH_VANISH_BEFORE" ] && match=1
	prev=$arg
done
if [ -n "$here" ] && [ -n "$match" ] && mkdir "$PERCH_VANISH_ONCE" 2>/dev/null; then
	if [ -n "$PERCH_VANISH_REPO" ]; then
		"$PERCH_REAL_GIT" -C "$PERCH_VANISH_REPO" worktree remove --force "$PERCH_VANISH_DIR" || exit 1
	else
		rm -rf "$PERCH_VANISH_DIR" || exit 1
	fi
fi
exec "$PERCH_REAL_GIT" "$@"
`
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return func() bool { _, err := os.Stat(once); return err == nil }
}

// dotWorktreesFixture lays out a repository with a linked worktree under a dot
// directory beside it, as ~/src/.worktrees/<repo>/<branch> sits beside
// ~/src/<repo>, so the linked checkout sorts first.
func dotWorktreesFixture(t *testing.T) (root, repo, linked string) {
	t.Helper()
	repo = fixture(t)
	root = filepath.Dir(repo)
	linked = filepath.Join(root, ".worktrees", "repo", "topic")
	gitTest(t, repo, "worktree", "add", "-b", "topic", linked)
	return root, repo, linked
}

func TestScanAnchorsRepositoryOnMainCheckout(t *testing.T) {
	root, repo, linked := dotWorktreesFixture(t)
	ctx := context.Background()
	for name, snapshot := range map[string]Snapshot{
		"discovered": Refresh(ctx, nil, []string{root}, 2, Identity{}, nil),
		"selected":   Refresh(ctx, []string{linked}, nil, 2, Identity{}, nil),
	} {
		if len(snapshot.Repositories) != 1 || len(snapshot.Repositories[0].Worktrees) != 2 {
			t.Fatalf("%s: invalid fixture: %+v", name, snapshot.Repositories)
		}
		if got := snapshot.Repositories[0]; canonicalPath(got.Path) != canonicalPath(repo) || len(got.Errors) != 0 {
			t.Fatalf("%s: repository anchored on %q, not its main checkout %q (errors %v)", name, got.Path, repo, got.Errors)
		}
	}
}

// Only a linked worktree's root moves: an explicit selection is matched against
// the repository's path, and an Other repository that loses that match becomes
// inventory-only.
func TestScanKeepsSelectedPathThatIsNotALinkedWorktree(t *testing.T) {
	repo, identity := otherFixture(t)
	linked := filepath.Join(t.TempDir(), "linked")
	gitTest(t, repo, "worktree", "add", "-b", "topic", linked)
	for _, path := range []string{filepath.Join(repo, "sub"), filepath.Join(linked, "sub")} {
		if err := os.Mkdir(path, 0755); err != nil {
			t.Fatal(err)
		}
		snapshot := Refresh(context.Background(), []string{path}, nil, 2, identity, nil)
		if len(snapshot.Repositories) != 1 {
			t.Fatalf("%s: want one repository, got %+v", path, snapshot.Repositories)
		}
		if got := snapshot.Repositories[0]; got.Path != path || got.InventoryOnly {
			t.Fatalf("%s: selected subdirectory moved to %q (inventory-only %t)", path, got.Path, got.InventoryOnly)
		}
	}
	// A --separate-git-dir checkout lists its Git directory as the main
	// worktree; the scan stays on the checkout.
	parent := t.TempDir()
	work, store := filepath.Join(parent, "work"), filepath.Join(parent, "store.git")
	gitTest(t, parent, "init", "-q", "-b", "main", "--separate-git-dir="+store, work)
	gitTest(t, work, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.test", "commit", "-q", "--allow-empty", "-m", "init")
	gitTest(t, work, "worktree", "add", "-q", "-b", "side", filepath.Join(parent, "side"))
	snapshot := Refresh(context.Background(), []string{filepath.Join(parent, "side")}, nil, 2, Identity{}, nil)
	if len(snapshot.Repositories) != 1 || canonicalPath(snapshot.Repositories[0].Path) != canonicalPath(filepath.Join(parent, "side")) {
		t.Fatalf("separate Git directory became the anchor: %+v", snapshot.Repositories)
	}
}

// The reported sequence: `git worktree remove` of a ~/src/.worktrees checkout
// racing the refresh its own metadata write starts. The repository and its
// main checkout must survive, with no error left behind.
func TestRemovingLinkedWorktreeKeepsRepository(t *testing.T) {
	root, repo, linked := dotWorktreesFixture(t)
	ctx := context.Background()
	previous := Refresh(ctx, nil, []string{root}, 2, Identity{}, nil)
	if !previous.Complete || len(previous.Repositories) != 1 {
		t.Fatal("invalid fixture")
	}
	removed := vanishBeforeGit(t, linked, repo, "")
	request := RefreshRequest{Repositories: []string{previous.Repositories[0].Path}}
	result := RefreshIncremental(ctx, previous, request, nil, []string{root}, 2, Identity{}, nil, nil)
	if !removed() {
		t.Fatal("the refresh never read the vanishing checkout")
	}
	if len(result.Snapshot.Repositories) != 1 || len(result.Snapshot.Repositories[0].Errors) != 0 {
		t.Fatalf("repository lost or left with an error: %+v", result.Snapshot.Repositories)
	}
	// Removing .git/worktrees/<id> brings the next metadata event.
	result = RefreshIncremental(ctx, result.Snapshot, request, nil, []string{root}, 2, Identity{}, nil, nil)
	got := result.Snapshot.Repositories
	if !result.Snapshot.Complete || len(got) != 1 || canonicalPath(got[0].Path) != canonicalPath(repo) || len(got[0].Worktrees) != 1 {
		t.Fatalf("main checkout not left alone and clean: %+v", got)
	}
}

func TestRefreshRescansFromAnotherCheckoutWhenOneVanishes(t *testing.T) {
	// "": before the scan resolves the repository. "worktree": after, before
	// it lists the worktrees.
	for _, before := range []string{"", "worktree"} {
		t.Run("before="+before, func(t *testing.T) {
			repo := fixture(t)
			gitTest(t, repo, "worktree", "add", "-b", "topic", filepath.Join(t.TempDir(), "topic"))
			ctx := context.Background()
			previous := Refresh(ctx, []string{repo}, nil, 2, Identity{}, nil)
			if !previous.Complete || len(previous.Repositories) != 1 || len(previous.Repositories[0].Worktrees) != 2 {
				t.Fatal("invalid fixture")
			}
			main, linked := previous.Repositories[0].Worktrees[0].Path, previous.Repositories[0].Worktrees[1].Path
			// A snapshot can still be anchored on a linked checkout: one
			// taken before scans moved to the main checkout, or in a letter
			// case Git does not report. Set that up directly, so the refresh
			// reads the checkout that vanishes.
			previous.Repositories[0].Path = linked
			removed := vanishBeforeGit(t, linked, main, before)
			result := RefreshIncremental(ctx, previous, RefreshRequest{Repositories: []string{linked}}, []string{repo}, nil, 2, Identity{}, nil, nil)
			if !removed() {
				t.Fatal("the refresh never read the vanishing checkout")
			}
			if len(result.Snapshot.Repositories) != 1 {
				t.Fatalf("want one repository, got %+v", result.Snapshot.Repositories)
			}
			got := result.Snapshot.Repositories[0]
			if len(got.Errors) != 0 || got.CommonDir == "" || !result.Snapshot.Complete {
				t.Fatalf("vanished checkout left an error instead of a rescan: %v", got.Errors)
			}
			if canonicalPath(got.Path) != canonicalPath(main) || len(got.Worktrees) != 1 || got.Worktrees[0].Path != main {
				t.Fatalf("remaining checkout lost: path %q, worktrees %+v", got.Path, got.Worktrees)
			}
			if !result.UpdateWatches || !result.Affects(main) {
				t.Fatal("rescanned repository not rewatched")
			}
		})
	}
}

func TestRefreshDropsRepositoryThatVanishesMidScan(t *testing.T) {
	repo := fixture(t)
	root := filepath.Dir(repo)
	ctx := context.Background()
	previous := Refresh(ctx, nil, []string{root}, 2, Identity{}, nil)
	if !previous.Complete || len(previous.Repositories) != 1 {
		t.Fatal("invalid fixture")
	}
	path := previous.Repositories[0].Path
	removed := vanishBeforeGit(t, path, "", "")
	result := RefreshIncremental(ctx, previous, RefreshRequest{Repositories: []string{path}}, nil, []string{root}, 2, Identity{}, nil, nil)
	if !removed() {
		t.Fatal("the refresh never read the vanishing checkout")
	}
	if len(result.Snapshot.Repositories) != 0 || !result.UpdateWatches {
		t.Fatalf("deleted repository kept: %+v", result.Snapshot.Repositories)
	}
}

func TestRefreshKeepsSelectedRepositoryThatVanishesMidScan(t *testing.T) {
	repo := fixture(t)
	ctx := context.Background()
	previous := Refresh(ctx, []string{repo}, nil, 2, Identity{}, nil)
	if !previous.Complete || len(previous.Repositories) != 1 {
		t.Fatal("invalid fixture")
	}
	removed := vanishBeforeGit(t, repo, "", "")
	result := RefreshIncremental(ctx, previous, RefreshRequest{Repositories: []string{repo}}, []string{repo}, nil, 2, Identity{}, nil, nil)
	if !removed() {
		t.Fatal("the refresh never read the vanishing checkout")
	}
	if got := result.Snapshot.Repositories; len(got) != 1 || len(got[0].Errors) == 0 || result.Snapshot.Complete {
		t.Fatalf("explicitly selected repository dropped or its error hidden: %+v", got)
	}
}

// A selected linked worktree that did not exist at the first scan leaves an
// entry with no common directory. Once it exists, the scan anchors on the main
// checkout, and the failed entry must be replaced rather than kept beside it.
func TestRefreshReplacesFailedEntryOfReanchoredRepository(t *testing.T) {
	repo := fixture(t)
	linked := filepath.Join(t.TempDir(), "linked")
	ctx := context.Background()
	previous := Refresh(ctx, []string{linked}, nil, 2, Identity{}, nil)
	if len(previous.Repositories) != 1 || previous.Repositories[0].CommonDir != "" {
		t.Fatalf("invalid fixture: %+v", previous.Repositories)
	}
	gitTest(t, repo, "worktree", "add", "-q", "-b", "topic", linked)
	result := RefreshIncremental(ctx, previous, RefreshRequest{Repositories: []string{linked}}, []string{linked}, nil, 2, Identity{}, nil, nil)
	got := result.Snapshot.Repositories
	if len(got) != 1 || len(got[0].Errors) != 0 || canonicalPath(got[0].Path) != canonicalPath(repo) {
		t.Fatalf("want the one repository, anchored on %q, got %+v", repo, got)
	}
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

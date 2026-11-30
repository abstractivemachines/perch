package monitor

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// ignoredRepoFixture is a watched repository whose .gitignore ignores
// generated/ and *.log and whose info/exclude ignores *.swp. generated/ holds
// one force-added tracked file; feature/ holds only an ignored swap file.
func ignoredRepoFixture(t *testing.T) (repo, home string, w *Watcher) {
	t.Helper()
	repo, home, w = filteredWatcherFixture(t)
	writeTest(t, filepath.Join(repo, ".gitignore"), "generated/\n*.log\ncdk.out/\n")
	writeTest(t, filepath.Join(repo, ".git", "info", "exclude"), "*.swp\n")
	for _, dir := range []string{"generated", "generated/deep", "kept", "feature"} {
		if err := os.Mkdir(filepath.Join(repo, dir), 0755); err != nil {
			t.Fatal(err)
		}
	}
	writeTest(t, filepath.Join(repo, "generated", "tracked.txt"), "tracked\n")
	writeTest(t, filepath.Join(repo, "generated", "output.txt"), "build output\n")
	writeTest(t, filepath.Join(repo, "generated", "deep", "chunk.js"), "chunk\n")
	writeTest(t, filepath.Join(repo, "debug.log"), "log\n")
	writeTest(t, filepath.Join(repo, "kept", "source.txt"), "source\n")
	writeTest(t, filepath.Join(repo, "feature", ".new.go.swp"), "swap\n")
	gitTest(t, repo, "add", ".gitignore", "kept/source.txt")
	gitTest(t, repo, "add", "-f", "generated/tracked.txt")
	gitTest(t, repo, "commit", "-m", "ignore rules")
	return repo, home, w
}

func ignoredOf(t *testing.T, snapshot Snapshot, worktree string) []string {
	t.Helper()
	for _, repo := range snapshot.Repositories {
		for _, w := range repo.Worktrees {
			if resolvedPath(w.Path) == resolvedPath(worktree) {
				if w.Status == nil {
					t.Fatalf("no status for %s: %s", worktree, w.Error)
				}
				return slices.Sorted(slices.Values(w.Status.ignored))
			}
		}
	}
	t.Fatalf("worktree %s not in snapshot", worktree)
	return nil
}

func TestStatusListsOnlyPathsMatchingIgnorePatterns(t *testing.T) {
	repo, _, _ := ignoredRepoFixture(t)
	snapshot := Scan(context.Background(), []string{repo}, 1)
	// generated/ holds a tracked file, so only its ignored contents are
	// listed; feature/ merely holds an ignored file, so it is not listed.
	want := []string{"debug.log", "feature/.new.go.swp", "generated/deep/", "generated/output.txt"}
	if got := ignoredOf(t, snapshot, repo); !slices.Equal(got, want) {
		t.Fatalf("ignored = %q, want %q", got, want)
	}
	status := snapshot.Repositories[0].Worktrees[0].Status
	if status.Untracked != 0 || len(status.Changes) != 0 {
		t.Fatalf("ignored paths leaked into changes: %+v", status)
	}
	data, err := json.Marshal(status)
	if err != nil || strings.Contains(string(data), "ignored") || strings.Contains(string(data), "output.txt") {
		t.Fatalf("ignored paths in JSON output: %s (%v)", data, err)
	}
}

func TestWatcherSkipsGitIgnoredPathsButKeepsTrackedOnes(t *testing.T) {
	repo, home, w := ignoredRepoFixture(t)
	snapshot := ScanRoots(context.Background(), []string{repo}, []string{home}, 1)
	w.Update(snapshot, []string{home})
	waitRefresh(t, w.Events) // Initial registration reconciles once.
	expectIdle(t, w.Events)

	writeTest(t, filepath.Join(repo, "generated", "output.txt"), "rebuilt\n")
	writeTest(t, filepath.Join(repo, "generated", "deep", "chunk.js"), "rebuilt\n")
	writeTest(t, filepath.Join(repo, "generated", "deep", "new-chunk.js"), "new\n")
	writeTest(t, filepath.Join(repo, "debug.log"), "more log\n")
	writeTest(t, filepath.Join(repo, "feature", ".new.go.swp"), "more swap\n")
	expectIdle(t, w.Events)

	writeTest(t, filepath.Join(repo, "generated", "tracked.txt"), "edited\n")
	notice := nextRefresh(t, w.Events)
	if !slices.Contains(notice.Request.Worktrees, repo) {
		t.Fatalf("tracked file in an ignored-looking directory: %+v", notice.Request)
	}
	expectIdle(t, w.Events)
	// A directory holding only ignored files is still watched for new files.
	writeTest(t, filepath.Join(repo, "feature", "new.go"), "package feature\n")
	waitRefresh(t, w.Events)
	expectIdle(t, w.Events)
	writeTest(t, filepath.Join(repo, "kept", "source.txt"), "edited\n")
	waitRefresh(t, w.Events)
}

func TestIgnoreChangesRebuildWatches(t *testing.T) {
	repo, _, _ := ignoredRepoFixture(t)
	ctx := context.Background()
	previous := Refresh(ctx, []string{repo}, nil, 1, Identity{}, nil)
	refresh := func(request RefreshRequest) RefreshResult {
		t.Helper()
		result := RefreshIncremental(ctx, previous, request, []string{repo}, nil, 1, Identity{}, nil, nil)
		previous = result.Snapshot
		return result
	}
	worktree := RefreshRequest{Worktrees: []string{repo}}

	writeTest(t, filepath.Join(repo, "kept", "source.txt"), "edited\n")
	if refresh(worktree).UpdateWatches {
		t.Fatal("an ordinary edit rebuilt watches")
	}
	writeTest(t, filepath.Join(repo, ".gitignore"), "*.log\n")
	if !refresh(worktree).UpdateWatches {
		t.Fatal(".gitignore edit did not rebuild watches")
	}
	writeTest(t, filepath.Join(repo, ".gitignore"), "generated/\n*.log\n")
	refresh(worktree)
	gitTest(t, repo, "add", "-f", "generated/output.txt")
	if !refresh(worktree).UpdateWatches {
		t.Fatal("git add -f of an ignored file did not rebuild watches")
	}
	writeTest(t, filepath.Join(repo, ".git", "info", "exclude"), "")
	if !refresh(RefreshRequest{Repositories: []string{repo}}).UpdateWatches {
		t.Fatal("info/exclude edit did not rebuild watches")
	}
	if got := ignoredOf(t, previous, repo); slices.Contains(got, "feature/.new.go.swp") {
		t.Fatalf("stale ignore list after info/exclude edit: %q", got)
	}
}

func TestLinkedWorktreeInsideAnIgnoredDirectoryStaysWatched(t *testing.T) {
	repo, home, w := filteredWatcherFixture(t)
	writeTest(t, filepath.Join(repo, ".gitignore"), ".worktrees/\nside/\n")
	gitTest(t, repo, "add", ".gitignore")
	gitTest(t, repo, "commit", "-m", "ignore worktrees")
	linked := filepath.Join(repo, ".worktrees", "feature")
	gitTest(t, repo, "worktree", "add", "-b", "feature", linked)
	// side/ is itself a linked worktree, so Git reports its root as ignored.
	side := filepath.Join(repo, "side")
	gitTest(t, repo, "worktree", "add", "-b", "side", side)
	snapshot := ScanRoots(context.Background(), []string{repo}, []string{home}, 1)
	if listed := ignoredOf(t, snapshot, repo); !slices.Contains(listed, ".worktrees/") || !slices.Contains(listed, "side/") {
		t.Fatalf("fixture: .worktrees/ and side/ should be ignored: %q", listed)
	}
	ignored := ignoredInSnapshot(snapshot)
	if !ignored[filepath.Join(resolvedPath(repo), ".worktrees")] {
		t.Fatalf(".worktrees/ not skipped: %v", ignored)
	}
	if ignored[resolvedPath(linked)] || ignored[resolvedPath(side)] {
		t.Fatalf("a monitored worktree root was reported ignored: %v", ignored)
	}
	w.Update(snapshot, []string{home})
	waitRefresh(t, w.Events)
	expectIdle(t, w.Events)
	writeTest(t, filepath.Join(linked, "file.txt"), "edited in the linked worktree\n")
	notice := nextRefresh(t, w.Events)
	found := false
	for _, path := range notice.Request.Worktrees {
		found = found || resolvedPath(path) == resolvedPath(linked)
	}
	if !found {
		t.Fatalf("linked worktree edit: %+v", notice.Request)
	}
}

func TestGitRecordsDropsACutOffFinalRecord(t *testing.T) {
	directory := t.TempDir()
	// A git killed mid-write: the last record has no terminating NUL.
	script := "#!/bin/sh\nprintf 'build/\\000packages/fo'\n"
	if err := os.WriteFile(filepath.Join(directory, "git"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", directory+string(os.PathListSeparator)+os.Getenv("PATH"))
	var records []string
	err := gitRecords(context.Background(), t.TempDir(), func(record string) error {
		records = append(records, record)
		return nil
	}, "ls-files", "-z")
	if err != nil || !slices.Equal(records, []string{"build/"}) {
		t.Fatalf("records = %q, err = %v", records, err)
	}
}

func TestWorktreeInsideABareRepositorySkipsIgnoredDirectories(t *testing.T) {
	origin, home, w := filteredWatcherFixture(t)
	writeTest(t, filepath.Join(origin, ".gitignore"), "out/\n")
	gitTest(t, origin, "add", ".gitignore")
	gitTest(t, origin, "commit", "-m", "ignore out")
	bare := filepath.Join(home, "project.git")
	gitTest(t, home, "clone", "--bare", "-q", origin, bare)
	// A worktree inside the bare repository's directory is walked as metadata.
	inside := filepath.Join(bare, "work")
	gitTest(t, bare, "worktree", "add", "-q", inside)
	if err := os.MkdirAll(filepath.Join(inside, "out", "deep"), 0755); err != nil {
		t.Fatal(err)
	}
	writeTest(t, filepath.Join(inside, "out", "deep", "artifact.bin"), "x\n")
	snapshot := ScanRoots(context.Background(), []string{bare}, []string{home}, 1)
	if !ignoredInSnapshot(snapshot)[filepath.Join(resolvedPath(inside), "out")] {
		t.Fatalf("fixture: out/ not ignored in %s", inside)
	}
	w.Update(snapshot, []string{home})
	waitRefresh(t, w.Events)
	expectIdle(t, w.Events)
	writeTest(t, filepath.Join(inside, "out", "deep", "artifact.bin"), "rebuilt\n")
	expectIdle(t, w.Events)
	writeTest(t, filepath.Join(inside, "file.txt"), "edited\n")
	waitRefresh(t, w.Events)
}

// The fixture repository sits directly under home, so a directory created in
// its root is a discovery candidate as well as source.
func TestNewIgnoredDirectoryNearASearchRootGetsNoWatch(t *testing.T) {
	repo, home, w := ignoredRepoFixture(t)
	snapshot := ScanRoots(context.Background(), []string{repo}, []string{home}, 1)
	w.Update(snapshot, []string{home})
	waitRefresh(t, w.Events)
	expectIdle(t, w.Events)

	output := filepath.Join(repo, "cdk.out")
	if err := os.Mkdir(output, 0755); err != nil {
		t.Fatal(err)
	}
	if !nextRefresh(t, w.Events).Request.Rewatch {
		t.Fatal("a new directory did not ask for a watch rebuild")
	}
	snapshot = ScanRoots(context.Background(), []string{repo}, []string{home}, 1)
	if !slices.Contains(ignoredOf(t, snapshot, repo), "cdk.out/") {
		t.Fatal("fixture: cdk.out/ not ignored")
	}
	w.UpdateResult(RefreshResult{Snapshot: snapshot, UpdateWatches: true}, []string{home})
	expectIdle(t, w.Events)
	if err := os.MkdirAll(filepath.Join(output, "asset.1234"), 0755); err != nil {
		t.Fatal(err)
	}
	writeTest(t, filepath.Join(output, "asset.1234", "index.js"), "bundle\n")
	writeTest(t, filepath.Join(output, "manifest.json"), "{}\n")
	expectIdle(t, w.Events)
}

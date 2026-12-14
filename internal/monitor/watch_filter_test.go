package monitor

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
)

func waitRefresh(t *testing.T, events <-chan Notice) {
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
				return
			}
		case <-timer.C:
			t.Fatal("relevant filesystem change did not refresh")
		}
	}
}

// expectIdle waits past the longest debounce (150 ms, reset for up to 600 ms
// after the first event), so a late notice cannot slip past the check.
func expectIdle(t *testing.T, events <-chan Notice) {
	t.Helper()
	timer := time.NewTimer(900 * time.Millisecond)
	defer timer.Stop()
	for {
		select {
		case notice, open := <-events:
			if !open || notice.Refresh || notice.Error != "" {
				t.Fatalf("unexpected refresh while idle: %+v", notice)
			}
		case <-timer.C:
			return
		}
	}
}

func filteredWatcherFixture(t *testing.T) (string, string, *Watcher) {
	t.Helper()
	repo := fixture(t)
	home := filepath.Dir(repo)
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".local", "state"))
	for _, path := range []string{".codex", ".config/git", ".cache/perch", ".local/state/perch", "settings", "src/owner"} {
		if err := os.MkdirAll(filepath.Join(home, filepath.FromSlash(path)), 0755); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	w, err := NewWatcher(ctx)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancel()
		timer := time.NewTimer(3 * time.Second)
		defer timer.Stop()
		for {
			select {
			case _, open := <-w.Events:
				if !open {
					return
				}
			case <-timer.C:
				t.Error("watcher did not stop")
				return
			}
		}
	})
	return repo, home, w
}

func TestWatcherIgnoresUnrelatedHomeAndConfigDirectoryWrites(t *testing.T) {
	repo, home, w := filteredWatcherFixture(t)
	config := filepath.Join(home, "settings", "included.gitconfig")
	writeTest(t, config, "[diff]\nalgorithm = histogram\n")
	gitTest(t, repo, "config", "include.path", config)
	snapshot := ScanRoots(context.Background(), []string{repo}, []string{home}, 1)
	w.Update(snapshot, []string{home})
	waitRefresh(t, w.Events) // Initial registration reconciles once.
	w.Update(snapshot, []string{home})
	expectIdle(t, w.Events) // Reusing the same watches must not reconcile again.
	for _, name := range []string{".codex/state_5.sqlite-wal", ".codex/logs_2.sqlite-wal", ".codex/models_cache.json", ".zsh_history", ".config/other-app.conf", "settings/unrelated.json", ".local/state/perch/ui.json"} {
		path := filepath.Join(home, filepath.FromSlash(name))
		writeTest(t, path, "first")
		writeTest(t, path, "second")
		if err := os.Rename(path, path+".replaced"); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(path + ".replaced"); err != nil {
			t.Fatal(err)
		}
	}
	if err := SaveInventory("", []string{repo}, []string{home}, snapshot); err != nil {
		t.Fatal(err)
	}
	expectIdle(t, w.Events)
	writeTest(t, filepath.Join(repo, "file.txt"), "edited\n")
	waitRefresh(t, w.Events)
	expectIdle(t, w.Events)
	writeTest(t, config, "[diff]\nalgorithm = patience\n")
	waitRefresh(t, w.Events)
	expectIdle(t, w.Events)
	gitTest(t, repo, "branch", "new-live-branch")
	waitRefresh(t, w.Events)
}

func TestWatcherFollowsNewDirectoriesBeforeGitInitialization(t *testing.T) {
	repo, home, w := filteredWatcherFixture(t)
	snapshot := ScanRoots(context.Background(), []string{repo}, []string{home}, 1)
	w.Update(snapshot, []string{home})
	waitRefresh(t, w.Events)
	newRepo := filepath.Join(home, "src", "owner", "new-project")
	if err := os.Mkdir(newRepo, 0755); err != nil {
		t.Fatal(err)
	}
	waitRefresh(t, w.Events)
	// The first refresh happens before git init. The new directory is deeper
	// than initial discovery watches and must receive ongoing coverage anyway.
	snapshot = ScanRoots(context.Background(), []string{repo}, []string{home}, 1)
	w.Update(snapshot, []string{home})
	waitRefresh(t, w.Events)
	w.Update(snapshot, []string{home})
	expectIdle(t, w.Events)
	gitTest(t, newRepo, "init", "-b", "new-main")
	waitRefresh(t, w.Events)
	snapshot = ScanRoots(context.Background(), []string{repo}, []string{home}, 1)
	if !snapshot.Complete || len(snapshot.Repositories) != 2 {
		t.Fatalf("new repository not discovered: %+v", snapshot)
	}
}

func TestWatcherNoticesMissingIncludedConfigAndSymlinkTarget(t *testing.T) {
	repo, home, w := filteredWatcherFixture(t)
	missing := filepath.Join(home, "settings", "missing.gitconfig")
	gitTest(t, repo, "config", "include.path", missing)
	real := filepath.Join(home, "settings", "real.gitconfig")
	link := filepath.Join(home, "settings", "link.gitconfig")
	writeTest(t, real, "[diff]\nalgorithm = histogram\n")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	gitTest(t, repo, "config", "--add", "include.path", link)
	w.Update(Scan(context.Background(), []string{repo}, 1), nil)
	waitRefresh(t, w.Events)
	writeTest(t, filepath.Join(home, "settings", "unrelated"), "noise")
	expectIdle(t, w.Events)
	writeTest(t, missing, "[pull]\nff = only\n")
	waitRefresh(t, w.Events)
	expectIdle(t, w.Events)
	writeTest(t, real+".tmp", "[diff]\nalgorithm = patience\n")
	if err := os.Rename(real+".tmp", real); err != nil {
		t.Fatal(err)
	}
	waitRefresh(t, w.Events)
}

func TestWatcherObservesInitializationOfExplicitEmptySelection(t *testing.T) {
	_, home, w := filteredWatcherFixture(t)
	selected := filepath.Join(home, "not-a-repo-yet")
	if err := os.Mkdir(selected, 0755); err != nil {
		t.Fatal(err)
	}
	w.Update(Scan(context.Background(), []string{selected}, 1), nil)
	waitRefresh(t, w.Events)
	writeTest(t, filepath.Join(selected, "unrelated-file"), "not Git metadata")
	expectIdle(t, w.Events)
	gitTest(t, selected, "init", "-b", "main")
	waitRefresh(t, w.Events)
	snapshot := Scan(context.Background(), []string{selected}, 1)
	if !snapshot.Complete || len(snapshot.Repositories[0].Worktrees) != 1 {
		t.Fatalf("explicit selection was not recovered: %+v", snapshot)
	}
}

func TestSymlinkedConfigDirectoryDoesNotRepeatWatchRecovery(t *testing.T) {
	repo := fixture(t)
	home := filepath.Dir(repo)
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	real := filepath.Join(home, "config-source")
	if err := os.MkdirAll(real, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".config"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(home, ".config", "git")); err != nil {
		t.Fatal(err)
	}
	writeTest(t, filepath.Join(real, "config"), "[diff]\nalgorithm = histogram\n")
	native, err := fsnotify.NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	defer native.Close()
	set := watchSet{snapshot: Scan(context.Background(), []string{repo}, 1)}
	if _, _, err := updateWatches(context.Background(), native, set); err != nil {
		t.Fatal(err)
	}
	rules, added, err := updateWatches(context.Background(), native, set)
	if err != nil || added {
		t.Fatalf("same physical config directory repeatedly adds coverage: added=%v err=%v", added, err)
	}
	if !rules.relevant(fsnotify.Event{Name: filepath.Join(real, "config"), Op: fsnotify.Write}) || !rules.relevant(fsnotify.Event{Name: filepath.Join(home, ".config", "git"), Op: fsnotify.Rename}) {
		t.Fatal("canonicalization lost config edits or directory symlink replacement")
	}
	if rules.relevant(fsnotify.Event{Name: filepath.Join(real, "unrelated.db"), Op: fsnotify.Write}) {
		t.Fatal("config directory canonicalization included unrelated files")
	}
}

func TestWatcherIgnoresLockAndShortLivedDirectoriesInDiscoveryRoots(t *testing.T) {
	_, home, w := filteredWatcherFixture(t)
	mkdir := func(path string) {
		t.Helper()
		if err := os.Mkdir(path, 0755); err != nil {
			t.Fatal(err)
		}
	}
	remove := func(path string) {
		t.Helper()
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	// Claude Code locks ~/.claude.json with this directory. One that exists
	// while watches are registered must not be watched, or its removal asks
	// to search all of home.
	lock := filepath.Join(home, ".claude.json.lock")
	mkdir(lock)
	snapshot := ScanRoots(context.Background(), nil, []string{home}, 1)
	w.Update(snapshot, []string{home})
	waitRefresh(t, w.Events) // Initial registration reconciles once.
	expectIdle(t, w.Events)
	remove(lock)
	expectIdle(t, w.Events)

	// A lock held past the debounce is still a lock.
	mkdir(lock)
	time.Sleep(400 * time.Millisecond)
	remove(lock)
	expectIdle(t, w.Events)

	// Any other directory that is gone before the debounce ends is ignored.
	// It outlives its event (so the event is routed) but not the 150 ms
	// debounce; removing it sooner would only test the routing filter.
	scratch := filepath.Join(home, ".tool-tmp-1234")
	mkdir(scratch)
	time.Sleep(50 * time.Millisecond)
	remove(scratch)
	expectIdle(t, w.Events)

	// A directory that stays may become a repository: search just it.
	project := filepath.Join(home, "new-project")
	mkdir(project)
	if n := nextRefresh(t, w.Events); n.Request.Full || !n.Request.Rewatch || !slices.Equal(n.Request.Discovery, []string{canonicalPath(project)}) {
		t.Fatalf("surviving directory was not a scoped discovery: %+v", n.Request)
	}
}

// The watcher registers home two levels deep, so a media library macOS will
// not open was a second source of the same error.
func TestWatcherSkipsMacOSMediaFolders(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("media folders are skipped on macOS only")
	}
	_, home, w := filteredWatcherFixture(t)
	locked := filepath.Join(home, "Music", "Music")
	if err := os.MkdirAll(locked, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0755) })
	w.Update(ScanRoots(context.Background(), nil, []string{home}, 1), []string{home})
	waitRefresh(t, w.Events) // Initial registration reconciles once.
	expectIdle(t, w.Events)
}

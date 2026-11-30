package monitor

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
)

func TestWatcherRefreshesTrackedExecutableChanges(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix executable bits are not available")
	}
	repo := fixture(t)
	gitTest(t, repo, "config", "core.filemode", "true")
	native, err := fsnotify.NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	if err := native.Add(repo); err != nil {
		native.Close()
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	events := make(chan Notice, 16)
	w := &Watcher{updates: make(chan watchSet, 1)}
	go w.run(ctx, native, events)
	t.Cleanup(func() {
		cancel()
		deadline := time.After(3 * time.Second)
		for {
			select {
			case _, open := <-events:
				if !open {
					return
				}
			case <-deadline:
				t.Error("watcher did not stop after cancellation")
				return
			}
		}
	})
	w.Update(Scan(context.Background(), []string{repo}, 1), nil)
	select {
	case notice := <-events:
		if notice.Error != "" || !notice.Refresh {
			t.Fatalf("initial watch registration: %+v", notice)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("watch registration did not complete")
	}
	if err := os.Chmod(filepath.Join(repo, "file.txt"), 0755); err != nil {
		t.Fatal(err)
	}
	select {
	case notice := <-events:
		if notice.Error != "" {
			t.Fatal(notice.Error)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("chmod of a tracked file did not trigger a refresh")
	}
	snapshot := Scan(context.Background(), []string{repo}, 1)
	if !snapshot.Complete || snapshot.Repositories[0].Worktrees[0].Status.Unstaged != 1 {
		t.Fatalf("executable change is not reflected in Git status: %+v", snapshot)
	}
}

func TestMetadataWatchesPreserveBranchNamespaces(t *testing.T) {
	repo := fixture(t)
	namespaces := []string{"build", "vendor", "objects", "lfs", "nested/objects", "nested/lfs"}
	for _, name := range namespaces {
		gitTest(t, repo, "branch", name+"/existing")
	}
	// These valid refs make refs/heads/nested look like a gitdir to Git's
	// structural validator. It must still retain ordinary ref watch coverage.
	gitTest(t, repo, "branch", "nested/HEAD")
	gitTest(t, repo, "branch", "nested/refs/heads/feature")
	gitDir := filepath.Join(repo, ".git")
	if err := os.MkdirAll(filepath.Join(gitDir, "lfs", "objects"), 0755); err != nil {
		t.Fatal(err)
	}
	moduleSource := fixture(t)
	gitTest(t, repo, "-c", "protocol.file.allow=always", "submodule", "add", "--name", "refs/logs/outer/inner", moduleSource, "module")
	modulePath := filepath.Join(repo, "module")
	moduleGitDir := filepath.Join(gitDir, "modules", "refs", "logs", "outer", "inner")
	gitTest(t, repo, "commit", "-am", "module")
	linkedPath := filepath.Join(t.TempDir(), "linked")
	gitTest(t, repo, "worktree", "add", "-b", "linked", linkedPath)
	gitTest(t, linkedPath, "-c", "protocol.file.allow=always", "submodule", "update", "--init")
	linkedModulePath := filepath.Join(linkedPath, "module")
	linkedModuleGitDir := gitTest(t, linkedModulePath, "rev-parse", "--absolute-git-dir")
	trees := []struct{ path, gitDir string }{{repo, gitDir}, {modulePath, moduleGitDir}, {linkedModulePath, linkedModuleGitDir}}
	for _, tree := range trees[1:] {
		for _, name := range namespaces {
			gitTest(t, tree.path, "branch", name+"/existing")
		}
		gitTest(t, tree.path, "branch", "nested/HEAD")
		gitTest(t, tree.path, "branch", "nested/refs/heads/feature")
	}
	for _, tree := range trees {
		candidate := filepath.Join(tree.gitDir, "refs", "heads", "nested")
		if got := gitTest(t, repo, "rev-parse", "--resolve-git-dir", candidate); got != candidate {
			t.Fatalf("fixture does not reproduce ambiguous Git metadata: %s", got)
		}
		if err := os.MkdirAll(filepath.Join(tree.gitDir, "lfs", "objects"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	native, err := fsnotify.NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	defer native.Close()
	snapshot := Scan(context.Background(), []string{repo}, 1)
	if !snapshot.Complete {
		t.Fatalf("scan failed: %+v", snapshot)
	}
	if err := syncWatches(context.Background(), native, watchSet{snapshot: snapshot}); err != nil {
		t.Fatal(err)
	}
	for _, path := range native.WatchList() {
		for _, tree := range trees {
			for _, store := range []string{filepath.Join(tree.gitDir, "objects"), filepath.Join(tree.gitDir, "lfs")} {
				if path == store || strings.HasPrefix(path, store+string(filepath.Separator)) {
					t.Fatalf("unnecessary store watch: %s", path)
				}
			}
		}
	}
	for _, tree := range trees {
		for _, name := range namespaces {
			gitTest(t, tree.path, "branch", name+"/new")
			target := filepath.Join(tree.gitDir, "refs", "heads", filepath.FromSlash(name), "new")
			deadline := time.NewTimer(3 * time.Second)
			found := false
			for !found {
				select {
				case event := <-native.Events:
					found = event.Name == target
				case err := <-native.Errors:
					t.Fatal(err)
				case <-deadline.C:
					t.Fatalf("branch namespace %q has no live watch coverage", name)
				}
			}
			deadline.Stop()
		}
	}
}

func TestOwnershipUsesFirstFetchURLAndCountsRemoteNames(t *testing.T) {
	for _, tc := range []struct {
		name, remote, first, second, want string
	}{
		{"secondary personal URL", "origin", "third-party", "developer", "uncertain"},
		{"primary personal URL", "origin", "developer", "third-party", "owned"},
		{"sole remote with multiple URLs", "upstream", "third-party", "another-party", "other"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := fixture(t)
			gitTest(t, repo, "config", "user.email", "developer@example.test")
			first := "https://github.com/" + tc.first + "/repo.git"
			gitTest(t, repo, "config", "--add", "remote."+tc.remote+".url", first)
			gitTest(t, repo, "config", "--add", "remote."+tc.remote+".url", "https://github.com/"+tc.second+"/repo.git")
			if got := gitTest(t, repo, "remote", "get-url", tc.remote); got != first {
				t.Fatalf("fixture does not match Git fetch semantics: %s", got)
			}
			config, err := readConfig(context.Background(), repo)
			if err != nil {
				t.Fatal(err)
			}
			identity := Identity{Host: "github.com", Login: "developer", Emails: []string{"developer@example.test"}, OrganizationsKnown: true}
			result := AssessOwnership(context.Background(), Repository{Path: repo, Config: config}, identity)
			if result.Group != tc.want || !strings.Contains(strings.Join(result.Evidence, "\n"), "Primary remote namespace: github.com/"+tc.first) {
				t.Fatalf("incorrect primary remote ownership: %+v", result)
			}
		})
	}
}

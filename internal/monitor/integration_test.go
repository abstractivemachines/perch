package monitor

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
)

func fixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(root, "absent-global"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	repo := filepath.Join(root, "repo with spaces")
	if err := os.Mkdir(repo, 0755); err != nil {
		t.Fatal(err)
	}
	gitTest(t, repo, "init", "-b", "main")
	gitTest(t, repo, "config", "user.name", "Fixture")
	gitTest(t, repo, "config", "user.email", "fixture@example.test")
	gitTest(t, repo, "config", "commit.gpgsign", "false")
	writeTest(t, filepath.Join(repo, "file.txt"), "one\ntwo\nthree\n")
	gitTest(t, repo, "add", ".")
	gitTest(t, repo, "commit", "-m", "initial")
	return repo
}

func gitTest(t *testing.T, repo string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSuffix(string(out), "\n")
}

func writeTest(t *testing.T, path, value string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(value), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestScanAndDiffStagedUnstagedUntrackedRenameAndLiteralPaths(t *testing.T) {
	repo := fixture(t)
	name := "renamed\twith\nlines.txt"
	gitTest(t, repo, "mv", "file.txt", name)
	writeTest(t, filepath.Join(repo, name), "one\nmodified\nthree\n")
	writeTest(t, filepath.Join(repo, ":(glob)*.txt"), "new content\n")
	before, err := os.ReadFile(filepath.Join(repo, ".git", "index"))
	if err != nil {
		t.Fatal(err)
	}
	snapshot := Scan(context.Background(), []string{repo}, 4)
	if !snapshot.Complete || len(snapshot.Repositories) != 1 {
		t.Fatalf("unexpected scan: %+v", snapshot)
	}
	wt := snapshot.Repositories[0].Worktrees[0]
	if wt.Status == nil || wt.Status.Staged != 1 || wt.Status.Unstaged != 1 || wt.Status.Untracked != 1 {
		t.Fatalf("status: %+v error %s", wt.Status, wt.Error)
	}
	var renamed, untracked Change
	for _, c := range wt.Status.Changes {
		if c.Kind == "rename" {
			renamed = c
		}
		if c.Kind == "untracked" {
			untracked = c
		}
	}
	if renamed.Path != name || renamed.Original != "file.txt" {
		t.Fatalf("rename: %+v", renamed)
	}
	for _, stage := range []bool{false, true} {
		diff, err := FileDiff(context.Background(), repo, renamed, stage)
		if err != nil || diff.Text == "" {
			t.Fatalf("diff staged=%v: %v %q", stage, err, diff.Text)
		}
		if !stage && !strings.Contains(diff.Text, "+modified") {
			t.Fatal(diff.Text)
		}
	}
	diff, err := FileDiff(context.Background(), repo, untracked, false)
	if err != nil || !strings.Contains(diff.Text, "+new content") {
		t.Fatalf("new-file diff: %v %s", err, diff.Text)
	}
	after, _ := os.ReadFile(filepath.Join(repo, ".git", "index"))
	if string(before) != string(after) {
		t.Fatal("observation modified Git index")
	}
}

func TestWorktreesDiscoveryDedupDetachedLockedAndMissing(t *testing.T) {
	repo := fixture(t)
	parent := filepath.Dir(repo)
	linked := filepath.Join(parent, "linked tree\nnew line")
	gitTest(t, repo, "worktree", "add", "-b", "feature", linked)
	gitTest(t, repo, "worktree", "lock", "--reason", "keep\nthis", linked)
	detached := filepath.Join(parent, "detached")
	gitTest(t, repo, "worktree", "add", "--detach", detached)
	snapshot := ScanRoots(context.Background(), []string{linked}, []string{parent}, 2)
	if !snapshot.Complete || len(snapshot.Repositories) != 1 || len(snapshot.Repositories[0].Worktrees) != 3 {
		t.Fatalf("snapshot: %+v", snapshot)
	}
	foundLocked, foundDetached := false, false
	for _, w := range snapshot.Repositories[0].Worktrees {
		if w.Path == linked {
			foundLocked = w.Locked && w.LockReason == "keep\nthis"
		}
		if w.Path == detached {
			foundDetached = w.Detached
		}
	}
	if !foundLocked || !foundDetached {
		t.Fatalf("worktrees: %+v", snapshot.Repositories[0].Worktrees)
	}
	if err := os.RemoveAll(detached); err != nil {
		t.Fatal(err)
	}
	snapshot = Scan(context.Background(), []string{repo}, 2)
	if snapshot.Complete {
		t.Fatal("missing worktree reported complete")
	}
	for _, w := range snapshot.Repositories[0].Worktrees {
		if w.Path == detached && (!w.Missing || w.Status != nil) {
			t.Fatalf("missing tree: %+v", w)
		}
	}
}

func TestUnbornRepositoryAndConflict(t *testing.T) {
	repo := fixture(t)
	gitTest(t, repo, "checkout", "-b", "feature")
	writeTest(t, filepath.Join(repo, "file.txt"), "feature\n")
	gitTest(t, repo, "commit", "-am", "feature")
	gitTest(t, repo, "checkout", "main")
	writeTest(t, filepath.Join(repo, "file.txt"), "main\n")
	gitTest(t, repo, "commit", "-am", "main")
	if exec.Command("git", "-C", repo, "merge", "feature").Run() == nil {
		t.Fatal("expected merge conflict")
	}
	snapshot := Scan(context.Background(), []string{repo}, 2)
	wt := snapshot.Repositories[0].Worktrees[0]
	if !snapshot.Complete || wt.State() != "conflict" || wt.Status.Conflicts != 1 || wt.Operation != "merge" {
		t.Fatalf("conflict: %+v", wt)
	}
	diff, err := FileDiff(context.Background(), repo, wt.Status.Changes[0], false)
	if err != nil || !strings.Contains(diff.Text, "<<<<<<<") {
		t.Fatalf("conflict diff %v %s", err, diff.Text)
	}
	unborn := filepath.Join(t.TempDir(), "unborn")
	if err := os.Mkdir(unborn, 0755); err != nil {
		t.Fatal(err)
	}
	gitTest(t, unborn, "init", "-b", "main")
	writeTest(t, filepath.Join(unborn, "new"), "hi")
	snapshot = Scan(context.Background(), []string{unborn}, 1)
	if !snapshot.Complete || snapshot.Repositories[0].Worktrees[0].Status.Untracked != 1 {
		t.Fatalf("unborn: %+v", snapshot)
	}
}

func TestConfigSourcesAndExternalCommandsDisabled(t *testing.T) {
	repo := fixture(t)
	marker := filepath.Join(t.TempDir(), "must-not-exist")
	hook := "touch '" + marker + "'"
	gitTest(t, repo, "config", "core.fsmonitor", hook)
	gitTest(t, repo, "config", "diff.external", hook)
	gitTest(t, repo, "config", "http.extraHeader", "Authorization: Bearer private-test-token")
	included := filepath.Join(t.TempDir(), "included")
	writeTest(t, included, "[diff]\n\talgorithm = histogram\n")
	gitTest(t, repo, "config", "include.path", included)
	gitTest(t, repo, "config", "extensions.worktreeConfig", "true")
	gitTest(t, repo, "config", "--worktree", "core.autocrlf", "false")
	writeTest(t, filepath.Join(repo, "file.txt"), "edited\n")
	snapshot := Scan(context.Background(), []string{repo}, 2)
	if !snapshot.Complete {
		t.Fatalf("snapshot: %+v", snapshot)
	}
	entries := snapshot.Repositories[0].Worktrees[0].Config
	foundInclude, foundWorktree, foundRedacted := false, false, false
	for _, e := range entries {
		if strings.Contains(e.Value, "private-test-token") {
			t.Fatal("sensitive config leaked")
		}
		if e.Key == "http.extraheader" {
			foundRedacted = e.Redacted
		}
		if e.Key == "diff.algorithm" {
			foundInclude = e.Value == "histogram" && e.Origin == "file:"+included
		}
		if e.Key == "core.autocrlf" {
			foundWorktree = e.Scope == "worktree"
		}
	}
	if !foundInclude || !foundWorktree || !foundRedacted {
		t.Fatalf("missing source/redaction: %+v", entries)
	}
	_, err := FileDiff(context.Background(), repo, snapshot.Repositories[0].Worktrees[0].Status.Changes[0], false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("external command executed")
	}
}

func TestNewFileSymlinkBinaryAndEscape(t *testing.T) {
	repo := fixture(t)
	outside := filepath.Join(t.TempDir(), "private")
	writeTest(t, outside, "outside-secret")
	if err := os.Symlink(outside, filepath.Join(repo, "link")); err != nil {
		t.Fatal(err)
	}
	d, err := untrackedDiff(repo, "link")
	if err != nil || strings.Contains(d.Text, "outside-secret") || !strings.Contains(d.Text, outside) {
		t.Fatalf("symlink diff: %v %s", err, d.Text)
	}
	if _, err := untrackedDiff(repo, "../private"); err == nil {
		t.Fatal("accepted path traversal")
	}
	writeTest(t, filepath.Join(repo, "binary"), "a\x00b")
	d, err = untrackedDiff(repo, "binary")
	if err != nil || !strings.Contains(d.Text, "Binary") {
		t.Fatalf("binary %v %+v", err, d)
	}
}

func TestFilesystemWatchesSourceGitRefsAndConfig(t *testing.T) {
	repo := fixture(t)
	parent := filepath.Dir(repo)
	included := filepath.Join(t.TempDir(), "config")
	writeTest(t, included, "[diff]\nalgorithm = histogram\n")
	gitTest(t, repo, "config", "include.path", included)
	snapshot := Scan(context.Background(), []string{repo}, 2)
	w, err := fsnotify.NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if err := syncWatches(context.Background(), w, watchSet{snapshot: snapshot, roots: []string{parent}}); err != nil {
		t.Fatal(err)
	}
	targets := []string{filepath.Join(repo, "file.txt"), filepath.Join(repo, ".git", "refs", "heads", "new-branch"), included, filepath.Join(parent, "new-repo")}
	for _, path := range targets {
		if path == targets[3] {
			if err := os.Mkdir(path, 0755); err != nil {
				t.Fatal(err)
			}
		} else {
			writeTest(t, path, "changed\n")
		}
		deadline := time.NewTimer(3 * time.Second)
		found := false
		for !found {
			select {
			case event := <-w.Events:
				found = event.Name == path
			case err := <-w.Errors:
				t.Fatal(err)
			case <-deadline.C:
				t.Fatalf("missing filesystem notification for %s", path)
			}
		}
		deadline.Stop()
	}
}

package monitor

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fsnotify/fsnotify"
)

func otherFixture(t *testing.T) (string, Identity) {
	t.Helper()
	t.Setenv("GH_CONFIG_DIR", t.TempDir())
	repo := fixture(t)
	gitTest(t, repo, "config", "user.email", "developer@example.test")
	gitTest(t, repo, "remote", "add", "origin", "https://github.com/third-party/repo.git")
	return repo, Identity{Host: "github.com", Login: "developer", Emails: []string{"developer@example.test"}, OrganizationsKnown: true}
}

func TestOtherInventorySkipsStatusUnlessExplicitlySelected(t *testing.T) {
	repo, identity := otherFixture(t)
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	scratch := t.TempDir()
	log := filepath.Join(scratch, "calls")
	t.Setenv("BRANCHWATCH_REAL_GIT", realGit)
	t.Setenv("BRANCHWATCH_GIT_LOG", log)
	if err := os.WriteFile(filepath.Join(scratch, "git"), []byte("#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$BRANCHWATCH_GIT_LOG\"\nexec \"$BRANCHWATCH_REAL_GIT\" \"$@\"\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", scratch+string(os.PathListSeparator)+os.Getenv("PATH"))
	snapshot := Refresh(context.Background(), nil, []string{repo}, 2, identity, nil)
	if !snapshot.Complete || len(snapshot.Repositories) != 1 {
		t.Fatalf("scan: %+v", snapshot)
	}
	r := snapshot.Repositories[0]
	if !r.InventoryOnly || r.Ownership.Group != "other" || r.Worktrees[0].Status != nil {
		t.Fatalf("Other performed live inspection: %+v", r)
	}
	calls, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(calls), " status ") || strings.Contains(string(calls), " diff ") || strings.Contains(string(calls), " ls-files ") {
		t.Fatalf("inventory invoked file scan:\n%s", calls)
	}
	explicit := Refresh(context.Background(), []string{repo}, []string{repo}, 2, identity, nil)
	if len(explicit.Repositories) != 1 || explicit.Repositories[0].InventoryOnly || explicit.Repositories[0].Worktrees[0].Status == nil {
		t.Fatalf("--repo did not opt in: %+v", explicit)
	}
}

func TestOtherSourceAndGitActivityStayIdleButConfigReclassifies(t *testing.T) {
	repo, identity := otherFixture(t)
	root := filepath.Dir(repo)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w, err := NewWatcher(ctx)
	if err != nil {
		t.Fatal(err)
	}
	s := Refresh(ctx, nil, []string{root}, 2, identity, nil)
	w.Update(s, []string{root})
	waitRefresh(t, w.Events)
	expectIdle(t, w.Events)
	writeTest(t, filepath.Join(repo, "file.txt"), "ignored source edit\n")
	if err := os.Mkdir(filepath.Join(repo, "new-directory"), 0755); err != nil {
		t.Fatal(err)
	}
	writeTest(t, filepath.Join(repo, "new-directory", "new.txt"), "ignored new file\n")
	gitTest(t, repo, "branch", "ignored-branch")
	expectIdle(t, w.Events)
	gitTest(t, repo, "remote", "set-url", "origin", "https://github.com/developer/repo.git")
	waitRefresh(t, w.Events)
	s = Refresh(ctx, nil, []string{root}, 2, identity, nil)
	if s.Repositories[0].InventoryOnly || s.Repositories[0].Ownership.Group != "owned" || s.Repositories[0].Worktrees[0].Status == nil {
		t.Fatalf("config change did not restore monitoring: %+v", s)
	}
	w.Update(s, []string{root})
	waitRefresh(t, w.Events)
	expectIdle(t, w.Events)
	writeTest(t, filepath.Join(repo, "file.txt"), "live source edit\n")
	waitRefresh(t, w.Events)
	// Moving back to Other must remove previously registered recursive watches.
	gitTest(t, repo, "remote", "set-url", "origin", "https://github.com/third-party/repo.git")
	waitRefresh(t, w.Events)
	s = Refresh(ctx, nil, []string{root}, 2, identity, nil)
	w.Update(s, []string{root})
	expectIdle(t, w.Events)
	writeTest(t, filepath.Join(repo, "new-directory", "new.txt"), "ignored again\n")
	expectIdle(t, w.Events)
}

func TestOtherWatchCoverageKeepsConfigAndExplicitNestedRepositories(t *testing.T) {
	repo, identity := otherFixture(t)
	nested := filepath.Join(repo, "nested")
	if err := os.Mkdir(nested, 0755); err != nil {
		t.Fatal(err)
	}
	gitTest(t, nested, "init", "-b", "main")
	s := Refresh(context.Background(), []string{nested}, []string{repo}, 2, identity, nil)
	native, err := fsnotify.NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	defer native.Close()
	rules, _, err := updateWatches(context.Background(), native, watchSet{snapshot: s, roots: []string{repo}})
	if err != nil {
		t.Fatal(err)
	}
	if rules.directories[repo]&(watchSource|watchMetadata|watchDiscovery) != 0 || rules.directories[filepath.Join(repo, ".git")]&watchMetadata != 0 {
		t.Fatal("Other retained source/metadata watches")
	}
	for _, test := range []struct {
		path string
		want bool
	}{
		{filepath.Join(repo, "file.txt"), false},
		{filepath.Join(repo, ".git", "HEAD"), false},
		{filepath.Join(repo, ".git", "config"), true},
		{filepath.Join(nested, "file.txt"), true},
	} {
		if got := rules.relevant(fsnotify.Event{Name: test.path, Op: fsnotify.Write}); got != test.want {
			t.Fatalf("event %s: %t, want %t", test.path, got, test.want)
		}
	}
}

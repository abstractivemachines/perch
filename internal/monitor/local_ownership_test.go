package monitor

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocalOwnershipWithoutHostingAccountAndWithoutCommits(t *testing.T) {
	repo := fixture(t)
	if !ownedByCurrentUser(repo) || !ownedByCurrentUser(filepath.Join(repo, ".git")) {
		t.Skip("filesystem ownership inference unsupported")
	}
	for _, path := range []string{repo, filepath.Join(t.TempDir(), "unborn")} {
		if path != repo {
			if err := os.Mkdir(path, 0755); err != nil {
				t.Fatal(err)
			}
			gitTest(t, path, "init", "-b", "main")
		}
		r := AssessOwnership(context.Background(), Repository{Path: path}, Identity{})
		if r.Group != "owned" || !strings.Contains(r.Reason, "inferred") || !strings.Contains(strings.Join(r.Evidence, " "), "No Git remotes") {
			t.Fatalf("local inference: %+v", r)
		}
	}
	linked := filepath.Join(t.TempDir(), "linked")
	gitTest(t, repo, "worktree", "add", "-b", "linked", linked)
	if result := AssessOwnership(context.Background(), Repository{Path: linked}, Identity{}); result.Group != "owned" {
		t.Fatalf("linked checkout: %+v", result)
	}
}

func TestLocalOwnershipDoesNotOverrideRemoteOrInspectionFailures(t *testing.T) {
	repo := fixture(t)
	for _, tc := range []struct{ key, value string }{
		{"remote.origin.url", "https://github.com/other/repo.git"},
		{"remote.origin.url", "../local-upstream"},
		{"remote.backup.pushurl", "https://github.com/other/backup.git"},
		{"remote.upstream.fetch", "+refs/heads/*:refs/remotes/upstream/*"},
	} {
		gitTest(t, repo, "config", tc.key, tc.value)
		// Exercise the actual Git check as well as metadata supplied by Scan.
		if result := AssessOwnership(context.Background(), Repository{Path: repo}, Identity{}); result.Group == "owned" {
			t.Fatalf("remote treated as local: %s %+v", tc.key, result)
		}
		gitTest(t, repo, "config", "--unset-all", tc.key)
	}
	for _, r := range []Repository{{Path: repo, Errors: []string{"config unavailable"}}, {Path: filepath.Join(t.TempDir(), "missing")}} {
		if result := AssessOwnership(context.Background(), r, Identity{}); result.Group == "owned" {
			t.Fatalf("failed inspection asserted local ownership: %+v", result)
		}
	}
}

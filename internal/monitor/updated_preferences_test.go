package monitor

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestUpdatedTimesUseCheckedOutCommitsAndBareRepositoryRefs(t *testing.T) {
	repo := Repository{Branches: []Branch{
		{Head: "old", CommittedAt: "2020-01-01T00:00:00Z"},
		{Head: "new", CommittedAt: "2021-01-01T00:00:00Z"},
	}, Worktrees: []Worktree{{Head: "old"}, {Head: "new"}, {Bare: true}, {Head: "unknown"}}}
	seedUpdatedTimes(&repo)
	if !repo.Worktrees[1].UpdatedAt.After(repo.Worktrees[0].UpdatedAt) || !repo.Worktrees[2].UpdatedAt.Equal(repo.Worktrees[1].UpdatedAt) || !repo.Worktrees[3].UpdatedAt.IsZero() {
		t.Fatal("commit recency was not associated with the correct checkout")
	}
}

func TestUpdatedTimeUsesChangesAndDoesNotAdvanceOnInspection(t *testing.T) {
	t.Setenv("GIT_AUTHOR_DATE", "2020-01-01T00:00:00Z")
	t.Setenv("GIT_COMMITTER_DATE", "2020-01-01T00:00:00Z")
	repo := fixture(t)
	old := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	modified := old.Add(365 * 24 * time.Hour)
	writeTest(t, filepath.Join(repo, "file.txt"), "modified\n")
	for _, name := range []string{repo, filepath.Join(repo, ".git", "HEAD"), filepath.Join(repo, ".git", "index")} {
		if err := os.Chtimes(name, old, old); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chtimes(filepath.Join(repo, "file.txt"), modified, modified); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		snapshot := Scan(context.Background(), []string{repo}, 1)
		if !snapshot.Complete || !snapshot.Repositories[0].Worktrees[0].UpdatedAt.Equal(modified) {
			t.Fatalf("inspection %d used scan time instead of file time: %+v", i, snapshot.Repositories[0].Worktrees[0])
		}
	}
	if err := os.Remove(filepath.Join(repo, "file.txt")); err != nil {
		t.Fatal(err)
	}
	deleted := modified.Add(time.Hour)
	if err := os.Chtimes(repo, deleted, deleted); err != nil {
		t.Fatal(err)
	}
	snapshot := Scan(context.Background(), []string{repo}, 1)
	if !snapshot.Repositories[0].Worktrees[0].UpdatedAt.Equal(deleted) {
		t.Fatal("deletion timestamp was lost")
	}
}

func TestUpdatedTimeCannotFollowPathsOutsideWorktree(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	writeTest(t, filepath.Join(outside, "secret"), "outside")
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
		t.Fatal(err)
	}
	w := Worktree{Path: root, Status: &Status{Changes: []Change{{Path: "escape/secret"}, {Path: "../secret"}}}}
	inspectUpdatedTime(context.Background(), &w, filepath.Join(root, "missing-git-dir"))
	if !w.UpdatedAt.IsZero() {
		t.Fatal("timestamp inspection escaped the worktree")
	}
}

func TestManualOwnedRepositoriesKeepMonitoringAndInferredEvidence(t *testing.T) {
	repo, identity := otherFixture(t)
	s := Refresh(context.Background(), nil, []string{repo}, 1, identity, nil)
	id := RepositoryID(s.Repositories[0])
	writeTest(t, filepath.Join(repo, "file.txt"), "working change\n")
	owned := RefreshWithOwnedRepositories(context.Background(), nil, []string{repo}, 1, identity, nil, map[string]bool{id: true})
	r := owned.Repositories[0]
	if r.InventoryOnly || r.Worktrees[0].Status == nil || !r.Worktrees[0].Status.Dirty() || r.Ownership.Group != "other" {
		t.Fatalf("manual choice either lost live inspection or rewrote inference: %+v", r)
	}
	reverted := RefreshWithOwnedRepositories(context.Background(), nil, []string{repo}, 1, identity, nil, nil)
	if !reverted.Repositories[0].InventoryOnly {
		t.Fatal("clearing the manual choice retained monitoring for Other")
	}
	linked := filepath.Join(t.TempDir(), "linked")
	gitTest(t, repo, "worktree", "add", "-b", "topic", linked)
	fromLinked := Scan(context.Background(), []string{linked}, 1).Repositories[0]
	if RepositoryID(fromLinked) != id || WorktreeID(fromLinked, fromLinked.Worktrees[0]) != WorktreeID(r, r.Worktrees[0]) {
		t.Fatal("preference identity changed when discovery began in a linked checkout")
	}
}

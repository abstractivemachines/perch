package monitor

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func newerTime(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

func seedUpdatedTimes(repo *Repository) {
	commits := map[string]time.Time{}
	var newest time.Time
	for _, branch := range repo.Branches {
		if t, err := time.Parse(time.RFC3339, branch.CommittedAt); err == nil {
			commits[branch.Head] = t
			newest = newerTime(newest, t)
		}
	}
	for i := range repo.Worktrees {
		w := &repo.Worktrees[i]
		w.UpdatedAt = commits[w.Head]
		if w.Bare {
			w.UpdatedAt = newest
		}
	}
}

// Inspect only files already reported by Git, without a recursive timestamp
// walk. os.Root bounds symlink traversal; Lstat does not open special files.
func inspectUpdatedTime(ctx context.Context, w *Worktree, gitDir string) {
	for _, name := range []string{"HEAD", "index"} {
		if info, err := os.Lstat(filepath.Join(gitDir, name)); err == nil {
			w.UpdatedAt = newerTime(w.UpdatedAt, info.ModTime())
		}
	}
	if w.Detached {
		if data, err := git(ctx, w.Path, "show", "-s", "--format=%cI", "HEAD"); err == nil {
			if t, err := time.Parse(time.RFC3339, strings.TrimSpace(string(data))); err == nil {
				w.UpdatedAt = newerTime(w.UpdatedAt, t)
			}
		}
	}
	root, err := os.OpenRoot(w.Path)
	if err != nil {
		return
	}
	defer root.Close()
	for _, change := range w.Status.Changes {
		if ctx.Err() != nil {
			return
		}
		name := change.Path
		if !filepath.IsLocal(name) {
			continue
		}
		for {
			info, err := root.Lstat(name)
			if err == nil {
				w.UpdatedAt = newerTime(w.UpdatedAt, info.ModTime())
				break
			}
			if !os.IsNotExist(err) || name == "." {
				break
			}
			// A deletion has no file timestamp; use its closest surviving parent.
			name = filepath.Dir(name)
		}
	}
}

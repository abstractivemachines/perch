package monitor

import (
	"crypto/sha256"
	"fmt"
	"path/filepath"
)

// Preference IDs identify local checkouts without putting filesystem paths in
// UI settings. They are independent of names, ownership inference and sorting.
func RepositoryID(repo Repository) string {
	path := repo.CommonDir
	if path == "" {
		path = repo.Path
		if len(repo.Worktrees) > 0 {
			path = repo.Worktrees[0].Path
		}
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(filepath.Clean(path))))
}

func WorktreeID(repo Repository, w Worktree) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(RepositoryID(repo)+"\x00"+filepath.Clean(w.Path))))
}

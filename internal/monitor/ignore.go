package monitor

import (
	"path/filepath"
	"strings"
)

// Source watching follows each worktree's own Git ignore rules: every
// .gitignore, $GIT_DIR/info/exclude and core.excludesFile, scoped and negated
// exactly as Git applies them. Perch takes them from the status it already
// reads (git status --ignored=matching) instead of parsing the files, so one
// repository's patterns never apply to another: a directory such as lib/ is
// build output in one repository and source in the next.
//
// Matching mode reports only paths that match a pattern. A directory that
// merely holds ignored files (a new folder with only an editor swap file in
// it) is not reported, so it stays watched for the real files that follow,
// and Git never ignores a tracked file. Ignored directories are not watched
// at all (on kqueue that saves a file descriptor for every file inside them),
// and events for ignored files are dropped. The list is refreshed with every
// status read, so an edit to an ignore file, git add -f or a checkout updates
// the watches (see ignoredSignature).
const ignoredLimit = 4096

// ignoredSignature summarizes what a worktree's ignore rules exclude, for
// deciding when watches must be rebuilt.
func ignoredSignature(w Worktree) string {
	if w.Status == nil {
		return ""
	}
	return strings.Join(w.Status.ignored, "\x00")
}

// ignoredInSnapshot gathers every monitored worktree's ignored paths as
// absolute paths under its resolved root, at most ignoredLimit per worktree.
// A monitored worktree root or Git directory is never excluded, whatever its
// parent repository ignores: Git reports a linked worktree checked out at an
// ignored path (side/, say) as ignored, but it is watched in its own right.
func ignoredInSnapshot(snapshot Snapshot) map[string]bool {
	keep := map[string]bool{}
	ignored := map[string]bool{}
	for _, repo := range snapshot.Repositories {
		if repo.InventoryOnly {
			continue
		}
		for _, path := range []string{repo.Path, repo.CommonDir} {
			if path != "" {
				keep[resolvedPath(path)] = true
			}
		}
		for _, wt := range repo.Worktrees {
			root := resolvedPath(wt.Path)
			keep[root] = true
			if wt.Missing || wt.Bare || wt.Status == nil {
				continue
			}
			for _, entry := range wt.Status.ignored {
				name := filepath.FromSlash(strings.TrimSuffix(entry, "/"))
				if filepath.IsLocal(name) {
					ignored[filepath.Join(root, name)] = true
				}
			}
		}
	}
	for path := range keep {
		delete(ignored, path)
	}
	return ignored
}

func resolvedPath(path string) string {
	if absolute, err := filepath.Abs(path); err == nil {
		path = absolute
	}
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	return path
}

package monitor

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// DefaultTargets keeps repository-local launches focused. Outside a repository,
// discovery starts at home rather than requiring knowledge of checkout locations.
func DefaultTargets(ctx context.Context, cwd, home string) (repos, roots []string, err error) {
	if _, err := git(ctx, cwd, "rev-parse", "--git-common-dir"); err == nil {
		return []string{cwd}, nil, nil
	} else if ctx.Err() != nil {
		return nil, nil, ctx.Err()
	} else if !strings.Contains(err.Error(), "not a git repository") {
		// Invalid configuration and inaccessible repositories must not silently
		// widen the search to the whole home directory.
		return nil, nil, err
	}
	if home == "" {
		return nil, nil, fmt.Errorf("cannot determine home directory; specify --root or --repo")
	}
	home, err = filepath.Abs(home)
	if err != nil {
		return nil, nil, err
	}
	return nil, []string{home}, nil
}

// The interactive dashboard is a cross-repository overview, regardless of the
// launch directory. Keep an outside-home current checkout in that overview too.
// Explicit --repo/--root selections bypass this default.
func DashboardTargets(ctx context.Context, cwd, home string) (repos, roots []string, err error) {
	repos, roots, err = DefaultTargets(ctx, cwd, home)
	if err != nil || len(repos) == 0 || home == "" {
		return repos, roots, err
	}
	home, err = filepath.Abs(home)
	if err != nil {
		return nil, nil, err
	}
	if real, e := filepath.EvalSymlinks(home); e == nil {
		home = real
	}
	current, err := filepath.Abs(cwd)
	if err != nil {
		return nil, nil, err
	}
	if real, e := filepath.EvalSymlinks(current); e == nil {
		current = real
	}
	relative, err := filepath.Rel(home, current)
	if err == nil && filepath.IsLocal(relative) {
		repos = nil
	}
	return repos, []string{home}, nil
}

// Manual or opt-in periodic scans still observe tracked changes in skipped trees.
func SkipDirectory(name string) bool {
	switch name {
	case "node_modules", ".cache", ".venv", "venv", "target", "dist", "build", "vendor", "__pycache__":
		return true
	}
	return false
}

// Discovery skips application storage and, on macOS, media folders. Explicitly
// selected repositories still have their source trees watched, and an explicit
// root itself is never skipped.
func skipDiscoveryDirectory(path string) bool {
	switch filepath.Base(path) {
	case ".npm", ".pnpm-store", ".rustup", ".nvm", ".gradle", ".m2", ".nuget", ".tox", ".mypy_cache", ".pytest_cache", ".ruff_cache", ".Trash", ".Trash-1000":
		return true
	}
	home, _ := os.UserHomeDir()
	if home != "" {
		storage := []string{".local/share", ".local/state", ".var", "Library", "AppData", "snap", "go/pkg", ".cargo/registry", ".cargo/git", ".codex/sessions", ".codex/archived_sessions", ".codex/shell_snapshots", ".codex/tmp", ".codex/.tmp", ".codex/plugins/cache"}
		if runtime.GOOS == "darwin" {
			// Media folders. Unless the terminal has been granted access,
			// macOS refuses to list some of the libraries inside them
			// (GarageBand, Music, Photo Booth, Photos), and each refusal made
			// every scan of home partial.
			storage = append(storage, "Music", "Movies", "Pictures")
		}
		for _, relative := range storage {
			if filepath.Clean(path) == filepath.Join(home, relative) {
				return true
			}
		}
	}
	for _, key := range []string{"XDG_CACHE_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME"} {
		if value := os.Getenv(key); value != "" && filepath.IsAbs(value) && filepath.Clean(path) == filepath.Clean(value) {
			return true
		}
	}
	return false
}

func Discover(ctx context.Context, roots []string) ([]string, []string) {
	return DiscoverWithProgress(ctx, roots, nil)
}

func DiscoverWithProgress(ctx context.Context, roots []string, progress Reporter) ([]string, []string) {
	paths, warnings, _ := discoverDetailed(ctx, roots, progress)
	return paths, warnings
}

func discoverDetailed(ctx context.Context, roots []string, progress Reporter) ([]string, []string, map[string][]string) {
	paths, warnings := []string{}, []string{}
	byPath := map[string][]string{}
	warn := func(path, message string) {
		warnings = append(warnings, message)
		key := canonicalPath(path)
		byPath[key] = append(byPath[key], message)
	}
	seen := map[string]bool{}
	visited := 0
	progress.report(Progress{Phase: "Discovering repositories"})
	for _, root := range roots {
		root, err := filepath.Abs(root)
		if err != nil {
			warn(root, err.Error())
			continue
		}
		if resolved, err := filepath.EvalSymlinks(root); err == nil {
			root = resolved
		}
		count := 0
		err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil {
				warn(path, fmt.Sprintf("discovery %s: %v", path, err))
				if entry != nil && entry.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if !entry.IsDir() {
				return nil
			}
			count++
			visited++
			if visited%100 == 0 {
				progress.report(Progress{Phase: "Discovering repositories", Completed: visited, Found: len(paths), Path: path})
			}
			if count > 50000 {
				return fmt.Errorf("discovery directory limit reached under %s", root)
			}
			if path != root && (entry.Name() == ".git" || SkipDirectory(entry.Name()) || skipDiscoveryDirectory(path)) {
				return filepath.SkipDir
			}
			_, gitErr := os.Lstat(filepath.Join(path, ".git"))
			_, headErr := os.Stat(filepath.Join(path, "HEAD"))
			_, objectsErr := os.Stat(filepath.Join(path, "objects"))
			if gitErr == nil || (headErr == nil && objectsErr == nil) {
				if !seen[path] {
					paths = append(paths, path)
					seen[path] = true
				}
				return filepath.SkipDir
			}
			return nil
		})
		if err != nil {
			warn(root, err.Error())
		}
	}
	progress.report(Progress{Phase: "Discovery complete", Completed: visited, Total: visited, Found: len(paths)})
	sort.Strings(paths)
	return paths, warnings, byPath
}

func ScanRoots(ctx context.Context, paths, roots []string, workers int) Snapshot {
	discovered, warnings, warningPaths := discoverDetailed(ctx, roots, nil)
	all := append(append([]string{}, paths...), discovered...)
	snapshot := Scan(ctx, all, workers)
	snapshot.Warnings = warnings
	snapshot.discoveryWarnings = warningPaths
	if len(warnings) > 0 {
		snapshot.Complete = false
	}
	return snapshot
}

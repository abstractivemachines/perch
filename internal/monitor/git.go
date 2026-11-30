package monitor

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const outputLimit = 16 << 20

type boundedBuffer struct {
	bytes.Buffer
	limit int
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	if len(p) > b.limit-b.Len() {
		return 0, errors.New("Git output exceeds limit")
	}
	return b.Buffer.Write(p)
}

func git(ctx context.Context, path string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var overrides []string
	if args[0] == "status" || args[0] == "diff" {
		var err error
		overrides, err = filterOverrides(ctx, path)
		if err != nil {
			return nil, fmt.Errorf("inspect Git filters: %w", err)
		}
	}
	return gitCommand(ctx, path, overrides, args...)
}

func gitCommand(ctx context.Context, path string, overrides []string, args ...string) ([]byte, error) {
	options := []string{"--no-pager", "--no-optional-locks", "--no-lazy-fetch", "--literal-pathspecs", "-c", "core.fsmonitor=false", "-c", "core.untrackedCache=false", "-c", "color.ui=false", "-C", path}
	// Config inspection must retain the user's actual values and origins. These
	// helpers are unnecessary for metadata reads and must not run while observing.
	if args[0] != "config" {
		options = append(options, "-c", "core.hooksPath="+os.DevNull, "-c", "log.showSignature=false")
	}
	options = append(options, overrides...)
	cmd := exec.CommandContext(ctx, "git", append(options, args...)...)
	// Repository selection must come from the requested path, not the caller's environment.
	for _, e := range os.Environ() {
		key, _, _ := strings.Cut(e, "=")
		switch key {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GIT_INDEX_FILE", "GIT_PREFIX", "GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES":
			continue
		}
		cmd.Env = append(cmd.Env, e)
	}
	cmd.Env = append(cmd.Env, "GIT_TERMINAL_PROMPT=0", "GIT_NO_LAZY_FETCH=1", "LC_ALL=C")
	cmd.WaitDelay = time.Second
	stdout, stderr := &boundedBuffer{limit: outputLimit}, &boundedBuffer{limit: 64 << 10}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return stdout.Bytes(), nil
}

// Status and diff may run clean/process filters, including in nested submodules.
// Collect effective drivers from every initialized gitlink before allowing Git
// to recurse. Command-line overrides propagate to the child Git processes.
func filterOverrides(ctx context.Context, path string) ([]string, error) {
	drivers, visited := map[string]bool{}, map[string]bool{}
	var visit func(string, int) error
	visit = func(path string, depth int) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		data, err := gitCommand(ctx, path, nil, "rev-parse", "--show-toplevel")
		if err != nil {
			return err
		}
		root := strings.TrimSuffix(string(data), "\n")
		root, err = filepath.EvalSymlinks(root)
		if err != nil {
			return err
		}
		if visited[root] {
			return nil
		}
		if depth > 32 || len(visited) >= 256 {
			return fmt.Errorf("submodule inspection limit reached")
		}
		visited[root] = true
		data, err = gitCommand(ctx, root, nil, "config", "--null", "--name-only", "--get-regexp", `^filter\..*\.(clean|smudge|process|required)$`)
		if err != nil {
			var exit *exec.ExitError
			// Git config returns one when no matching keys exist.
			if !errors.As(err, &exit) || exit.ExitCode() != 1 {
				return err
			}
		}
		for _, key := range strings.Split(string(data), "\x00") {
			if end := strings.LastIndexByte(key, '.'); end > len("filter.")-1 {
				// Git allows '=' in subsection names, but -c would parse it as
				// the key/value separator and leave that driver enabled.
				if strings.ContainsRune(key[:end], '=') {
					return fmt.Errorf("filter driver name cannot be safely overridden")
				}
				drivers[key[:end]] = true
			}
		}
		data, err = gitCommand(ctx, root, nil, "ls-files", "--stage", "-z")
		if err != nil {
			return err
		}
		for _, entry := range strings.Split(string(data), "\x00") {
			metadata, name, ok := strings.Cut(entry, "\t")
			if !ok || !strings.HasPrefix(metadata, "160000 ") {
				continue
			}
			if !filepath.IsLocal(name) {
				return fmt.Errorf("invalid submodule path")
			}
			child := filepath.Join(root, name)
			if _, err := os.Lstat(filepath.Join(child, ".git")); os.IsNotExist(err) {
				continue
			} else if err != nil {
				return err
			}
			resolved, err := filepath.EvalSymlinks(child)
			if err != nil {
				return err
			}
			relative, err := filepath.Rel(root, resolved)
			if err != nil || !filepath.IsLocal(relative) {
				return fmt.Errorf("submodule path escapes worktree")
			}
			if err := visit(resolved, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	if err := visit(path, 0); err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(drivers))
	for key := range drivers {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var overrides []string
	for _, key := range keys {
		for _, setting := range []string{"clean=", "smudge=", "process=", "required=false"} {
			overrides = append(overrides, "-c", key+"."+setting)
		}
	}
	return overrides, nil
}

// Scan bounds concurrent Git processes and never overlaps refresh cycles.
func Scan(ctx context.Context, paths []string, workers int) Snapshot {
	return ScanWithProgress(ctx, paths, workers, nil)
}

func ScanWithProgress(ctx context.Context, paths []string, workers int, progress Reporter) Snapshot {
	return scanWithPolicy(ctx, paths, workers, progress, nil)
}

// Classify repositories before reading worktree status. Inventory-only entries
// retain lightweight metadata/config observations without walking their files.
func scanWithPolicy(ctx context.Context, paths []string, workers int, progress Reporter, classify func(*Repository)) Snapshot {
	snapshot := Snapshot{SchemaVersion: 1, StartedAt: time.Now().UTC(), Complete: true, Repositories: []Repository{}, Warnings: []string{}}
	seen := map[string]bool{}
	for index, path := range paths {
		progress.report(Progress{Phase: "Reading repositories", Completed: index, Total: len(paths), Path: path})
		abs, err := filepath.Abs(path)
		repo := Repository{Path: abs, Branches: []Branch{}, Worktrees: []Worktree{}, Errors: []string{}}
		if err != nil {
			repo.Errors = append(repo.Errors, err.Error())
		} else {
			common, e := git(ctx, abs, "rev-parse", "--path-format=absolute", "--git-common-dir")
			if e != nil {
				repo.Errors = append(repo.Errors, e.Error())
			} else {
				repo.CommonDir = strings.TrimSuffix(string(common), "\n")
				if real, e := filepath.EvalSymlinks(repo.CommonDir); e == nil {
					repo.CommonDir = real
				}
				if seen[repo.CommonDir] {
					continue
				}
				seen[repo.CommonDir] = true
				repo.Config, e = readConfig(ctx, abs)
				if e != nil {
					repo.Errors = append(repo.Errors, e.Error())
				}
				data, e := git(ctx, abs, "worktree", "list", "--porcelain", "-z")
				if e == nil {
					repo.Worktrees, e = parseWorktrees(data)
				}
				if e != nil {
					repo.Errors = append(repo.Errors, e.Error())
				}
				data, e = git(ctx, abs, "for-each-ref", "--sort=refname", "--format=%(refname)%00%(objectname)%00%(upstream)%00%(upstream:track,nobracket)%00%(committerdate:iso-strict)%00%(subject)", "refs/heads/")
				if e == nil {
					repo.Branches, e = parseBranches(data)
				}
				if e != nil {
					repo.Errors = append(repo.Errors, e.Error())
				}
			}
		}
		seedUpdatedTimes(&repo)
		snapshot.Repositories = append(snapshot.Repositories, repo)
	}
	if classify != nil {
		for i := range snapshot.Repositories {
			progress.report(Progress{Phase: "Checking ownership", Completed: i, Total: len(snapshot.Repositories), Path: snapshot.Repositories[i].Path})
			classify(&snapshot.Repositories[i])
			progress.report(Progress{Phase: "Checking ownership", Completed: i + 1, Total: len(snapshot.Repositories), Path: snapshot.Repositories[i].Path})
		}
	}

	type inspection struct {
		worktree      *Worktree
		inventoryOnly bool
	}
	jobs := make(chan inspection)
	var wg sync.WaitGroup
	var progressMu sync.Mutex
	completed, total := 0, 0
	for _, repo := range snapshot.Repositories {
		if !repo.InventoryOnly {
			total += len(repo.Worktrees)
		}
	}
	progress.report(Progress{Phase: "Reading worktrees", Total: total})
	for range max(1, min(workers, 32)) {
		wg.Go(func() {
			for job := range jobs {
				w := job.worktree
				if job.inventoryOnly {
					inspectInventory(ctx, w)
					continue
				}
				inspect(ctx, w)
				progressMu.Lock()
				completed++
				progress.report(Progress{Phase: "Reading worktrees", Completed: completed, Total: total, Path: w.Path})
				progressMu.Unlock()
			}
		})
	}
	for r := range snapshot.Repositories {
		for w := range snapshot.Repositories[r].Worktrees {
			jobs <- inspection{&snapshot.Repositories[r].Worktrees[w], snapshot.Repositories[r].InventoryOnly}
		}
	}
	close(jobs)
	wg.Wait()
	for _, r := range snapshot.Repositories {
		if len(r.Errors) > 0 {
			snapshot.Complete = false
		}
		for _, w := range r.Worktrees {
			if w.Error != "" {
				snapshot.Complete = false
			}
		}
	}
	snapshot.ObservedAt = time.Now().UTC()
	return snapshot
}

func inspectInventory(ctx context.Context, w *Worktree) {
	// Included/worktree-specific configuration must remain observable when an
	// inventory-only repository changes ownership. No status or diff subprocess.
	info, err := os.Stat(w.Path)
	if err != nil {
		w.Missing = os.IsNotExist(err)
		w.Error = err.Error()
		return
	}
	if !info.IsDir() {
		w.Error = "worktree path is not a directory"
		return
	}
	w.Config, err = readConfig(ctx, w.Path)
	if err != nil {
		w.Error = err.Error()
	}
}

func inspect(ctx context.Context, w *Worktree) {
	inspectWorktree(ctx, w, true)
}

func inspectWorktree(ctx context.Context, w *Worktree, configuration bool) {
	w.Status, w.Error, w.Operation, w.Missing = nil, "", "", false
	info, err := os.Stat(w.Path)
	if err != nil {
		w.Missing = os.IsNotExist(err)
		w.Error = err.Error()
		return
	}
	if !info.IsDir() {
		w.Error = "worktree path is not a directory"
		return
	}
	w.UpdatedAt = newerTime(w.UpdatedAt, info.ModTime())
	if w.Bare {
		return
	}
	if configuration {
		w.Config, err = readConfig(ctx, w.Path)
		if err != nil {
			w.Error = err.Error()
			return
		}
	}
	data, err := git(ctx, w.Path, "status", "--porcelain=v2", "--branch", "-z", "--untracked-files=all", "--ignore-submodules=none")
	if err != nil {
		w.Error = err.Error()
		return
	}
	// Reject a branch switch between inventory and status rather than misattribute changes.
	for _, field := range strings.Split(string(data), "\x00") {
		if strings.HasPrefix(field, "# branch.head ") {
			branch := strings.TrimPrefix(field, "# branch.head ")
			if branch != w.Branch && !(branch == "(detached)" && w.Detached) {
				w.Error = "branch changed during scan; refresh pending"
				return
			}
		}
		if strings.HasPrefix(field, "# branch.oid ") {
			head := strings.TrimPrefix(field, "# branch.oid ")
			if head != "(initial)" && head != w.Head {
				w.Error = "HEAD changed during scan; refresh pending"
				return
			}
		}
	}
	w.Status, err = parseStatus(data)
	if err != nil {
		w.Error = err.Error()
		return
	}
	data, err = git(ctx, w.Path, "rev-parse", "--absolute-git-dir")
	if err != nil {
		w.Error = err.Error()
		return
	}
	gitDir := strings.TrimSuffix(string(data), "\n")
	inspectUpdatedTime(ctx, w, gitDir)
	for _, operation := range []struct{ file, name string }{{"rebase-merge", "rebase"}, {"rebase-apply", "rebase/apply"}, {"MERGE_HEAD", "merge"}, {"CHERRY_PICK_HEAD", "cherry-pick"}, {"REVERT_HEAD", "revert"}} {
		if _, err := os.Stat(filepath.Join(gitDir, operation.file)); err == nil {
			w.Operation = operation.name
			break
		}
	}
}

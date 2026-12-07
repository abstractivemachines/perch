package monitor

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// maxOutput bounds buffered Git output (16 MiB). Tests lower it to exercise
// the overflow paths; it is atomic because watcher goroutines also run Git.
var maxOutput atomic.Int64

func init() { maxOutput.Store(16 << 20) }

func outputLimit() int { return int(maxOutput.Load()) }

const gitTimeout = 10 * time.Second

var errOutputLimit = errors.New("Git output exceeds the size limit")

// boundedBuffer keeps at most limit bytes. A refused write makes exec close the
// pipe, so Git dies of SIGPIPE; callers check overflow instead of reporting that
// signal. A discarding buffer keeps the first limit bytes and accepts the rest,
// letting the command finish (stderr and previews).
//
// The buffer is a field, not embedded: an embedded bytes.Buffer promotes
// ReadFrom, and io.Copy (which exec uses for the pipe) calls ReadFrom instead
// of Write, so the limit was never applied.
type boundedBuffer struct {
	buf      bytes.Buffer
	limit    int
	discard  bool
	overflow bool
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	room := b.limit - b.buf.Len()
	if len(p) <= room {
		return b.buf.Write(p)
	}
	b.overflow = true
	if !b.discard {
		return 0, errOutputLimit
	}
	if room > 0 {
		b.buf.Write(p[:room])
	}
	return len(p), nil
}

func (b *boundedBuffer) Bytes() []byte  { return b.buf.Bytes() }
func (b *boundedBuffer) String() string { return b.buf.String() }

func git(ctx context.Context, path string, args ...string) ([]byte, error) {
	data, _, err := gitLimited(ctx, path, outputLimit(), false, args...)
	return data, err
}

// gitPreview keeps the first limit bytes of a long output instead of failing.
func gitPreview(ctx context.Context, path string, limit int, args ...string) ([]byte, bool, error) {
	return gitLimited(ctx, path, limit, true, args...)
}

// Filter inspection and the command itself have separate time budgets: listing
// a large index must not consume the time status needs.
func gitLimited(ctx context.Context, path string, limit int, truncate bool, args ...string) ([]byte, bool, error) {
	var overrides []string
	if args[0] == "status" || args[0] == "diff" {
		inspectCtx, cancel := context.WithTimeout(ctx, gitTimeout)
		var err error
		overrides, err = filterOverrides(inspectCtx, path)
		cancel()
		if err != nil {
			return nil, false, fmt.Errorf("inspect Git filters: %w", err)
		}
	}
	runCtx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	return gitOutput(runCtx, path, overrides, limit, truncate, args...)
}

func gitCommand(ctx context.Context, path string, overrides []string, args ...string) ([]byte, error) {
	data, _, err := gitOutput(ctx, path, overrides, outputLimit(), false, args...)
	return data, err
}

func gitOutput(ctx context.Context, path string, overrides []string, limit int, truncate bool, args ...string) ([]byte, bool, error) {
	cmd := gitCmd(ctx, path, overrides, args...)
	stdout := &boundedBuffer{limit: limit, discard: truncate}
	stderr := &boundedBuffer{limit: 64 << 10, discard: true}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, false, contextError(ctx, args[0])
		}
		if stdout.overflow {
			return nil, false, fmt.Errorf("git %s: %w (%d MiB)", args[0], errOutputLimit, limit>>20)
		}
		return nil, false, fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return stdout.Bytes(), stdout.overflow, nil
}

// contextError names the command and the time limit; a bare "context deadline
// exceeded" said neither. Cancellation is returned unchanged.
func contextError(ctx context.Context, command string) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("git %s timed out after %s: %w", command, gitTimeout, ctx.Err())
	}
	return ctx.Err()
}

// gitRecords streams NUL-terminated records instead of buffering the output,
// so listing a large index cannot reach the output limit.
func gitRecords(ctx context.Context, path string, each func(string) error, args ...string) error {
	cmd := gitCmd(ctx, path, nil, args...)
	stderr := &boundedBuffer{limit: 64 << 10, discard: true}
	cmd.Stderr = stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("git %s: %w", args[0], err)
	}
	// Records are paths; 64 KiB exceeds every platform's path limit.
	reader := bufio.NewReaderSize(stdout, 64<<10)
	var stop error
	for stop == nil {
		record, readErr := reader.ReadSlice(0)
		if errors.Is(readErr, bufio.ErrBufferFull) {
			stop = fmt.Errorf("git %s: record exceeds 64 KiB", args[0])
			break
		}
		// An unterminated final record was cut off (Git killed by a timeout,
		// say); a path prefix could name a different, real path.
		if text, terminated := strings.CutSuffix(string(record), "\x00"); terminated && text != "" {
			stop = each(text)
		}
		if readErr != nil {
			break
		}
	}
	if stop != nil {
		// Stop early rather than draining the rest of a large listing.
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return stop
	}
	if err := cmd.Wait(); err != nil {
		if ctx.Err() != nil {
			return contextError(ctx, args[0])
		}
		return fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

func gitCmd(ctx context.Context, path string, overrides []string, args ...string) *exec.Cmd {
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
	return cmd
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
		// Collect gitlinks first, then recurse: the listing streams the whole
		// index, which can exceed the buffered output limit in large repositories.
		var gitlinks []string
		err = gitRecords(ctx, root, func(entry string) error {
			mode, name, ok := strings.Cut(entry, "\t")
			if !ok || mode != "160000" {
				return nil
			}
			if !filepath.IsLocal(name) {
				return fmt.Errorf("invalid submodule path")
			}
			gitlinks = append(gitlinks, name)
			return nil
		}, "ls-files", "-z", "--format=%(objectmode)%x09%(path)")
		if err != nil {
			return err
		}
		// Unmerged gitlinks list once per stage; the listing is sorted.
		for _, name := range slices.Compact(gitlinks) {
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

// repositoryPolicy classifies repositories after their metadata is read and
// before any working files are inspected. prepare, when set, sees every
// repository first, so network lookups can be batched instead of made per
// repository inside the parallel classify calls.
type repositoryPolicy struct {
	prepare  func([]Repository)
	classify func(*Repository)
}

// Classify repositories before reading worktree status. Inventory-only entries
// retain lightweight metadata/config observations without walking their files.
func scanWithPolicy(ctx context.Context, paths []string, workers int, progress Reporter, policy *repositoryPolicy) Snapshot {
	snapshot := Snapshot{SchemaVersion: 1, StartedAt: time.Now().UTC(), Complete: true, Repositories: []Repository{}, Warnings: []string{}}
	// Repository metadata and ownership use the worker pool, like worktree
	// status: run serially, hundreds of discovered repositories meant thousands
	// of sequential Git processes. Common directories are resolved first so
	// several checkouts of one repository are still read once, in path order.
	var progressMu sync.Mutex
	completed := 0
	step := func(phase string, total int, path string) {
		progressMu.Lock()
		completed++
		progress.report(Progress{Phase: phase, Completed: completed, Total: total, Path: path})
		progressMu.Unlock()
	}
	type candidate struct {
		abs, common string
		err         error
	}
	candidates := make([]candidate, len(paths))
	progress.report(Progress{Phase: "Reading repositories", Total: len(paths)})
	forEachParallel(len(paths), workers, func(i int) {
		c := &candidates[i]
		if c.abs, c.err = filepath.Abs(paths[i]); c.err != nil {
			return
		}
		common, err := git(ctx, c.abs, "rev-parse", "--path-format=absolute", "--git-common-dir")
		if c.err = err; err != nil {
			return
		}
		c.common = strings.TrimSuffix(string(common), "\n")
		if real, err := filepath.EvalSymlinks(c.common); err == nil {
			c.common = real
		}
	})
	seen := map[string]bool{}
	for _, c := range candidates {
		repo := Repository{Path: c.abs, Branches: []Branch{}, Worktrees: []Worktree{}, Errors: []string{}}
		if c.err != nil {
			repo.Errors = append(repo.Errors, c.err.Error())
		} else if seen[c.common] {
			continue
		} else {
			seen[c.common] = true
			repo.CommonDir = c.common
		}
		snapshot.Repositories = append(snapshot.Repositories, repo)
	}
	repositories := len(snapshot.Repositories)
	forEachParallel(repositories, workers, func(i int) {
		repo := &snapshot.Repositories[i]
		if repo.CommonDir != "" {
			readRepositoryMetadata(ctx, repo)
		}
		seedUpdatedTimes(repo)
		step("Reading repositories", repositories, repo.Path)
	})
	if policy != nil {
		completed = 0
		progress.report(Progress{Phase: "Checking ownership", Total: repositories})
		if policy.prepare != nil {
			policy.prepare(snapshot.Repositories)
		}
		forEachParallel(repositories, workers, func(i int) {
			policy.classify(&snapshot.Repositories[i])
			step("Checking ownership", repositories, snapshot.Repositories[i].Path)
		})
	}

	type inspection struct {
		worktree      *Worktree
		inventoryOnly bool
	}
	jobs := make(chan inspection)
	var wg sync.WaitGroup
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

func readRepositoryMetadata(ctx context.Context, repo *Repository) {
	// List worktrees first: a repository reached through a linked worktree is
	// anchored on its main checkout, and its configuration is read there.
	data, listErr := git(ctx, repo.Path, "worktree", "list", "--porcelain", "-z")
	if listErr == nil {
		repo.Worktrees, listErr = parseWorktrees(data)
	}
	repo.Path = mainCheckout(*repo)
	var err error
	repo.Config, err = readConfig(ctx, repo.Path)
	if err != nil {
		repo.Errors = append(repo.Errors, err.Error())
	}
	if listErr != nil {
		repo.Errors = append(repo.Errors, listErr.Error())
	}
	data, err = git(ctx, repo.Path, "for-each-ref", "--sort=refname", "--format=%(refname)%00%(objectname)%00%(upstream)%00%(upstream:track,nobracket)%00%(committerdate:iso-strict)%00%(subject)", "refs/heads/")
	if err == nil {
		repo.Branches, err = parseBranches(data)
	}
	if err != nil {
		repo.Errors = append(repo.Errors, err.Error())
	}
}

// mainCheckout is the path a repository is anchored on. A scan that reached it
// through a linked worktree moves to the main worktree (or bare repository)
// Git lists first. A scan keeps the first checkout in path order, and
// ~/src/.worktrees/... sorts before ~/src/<repo>: anchored on a linked
// worktree, a repository lost its identity, and with it every other worktree,
// when that checkout was removed. Any other path is kept as given, because an
// explicit selection is matched against it: a subdirectory (perch status run
// from one), a container holding a .git file, a different letter case.
// Submodules and --separate-git-dir checkouts list their Git directory as the
// main worktree, which is no checkout to anchor on.
func mainCheckout(repo Repository) string {
	if len(repo.Worktrees) < 2 {
		return repo.Path
	}
	main := repo.Worktrees[0]
	if !main.Bare && canonicalPath(main.Path) == canonicalPath(repo.CommonDir) {
		return repo.Path
	}
	scanned := canonicalPath(repo.Path)
	for _, w := range repo.Worktrees[1:] {
		if canonicalPath(w.Path) == scanned {
			return main.Path
		}
	}
	return repo.Path
}

// forEachParallel calls fn for each index below n on at most workers (1–32)
// goroutines and returns when every call has finished.
func forEachParallel(n, workers int, fn func(int)) {
	jobs := make(chan int)
	var wg sync.WaitGroup
	for range max(1, min(workers, 32, n)) {
		wg.Go(func() {
			for i := range jobs {
				fn(i)
			}
		})
	}
	for i := range n {
		jobs <- i
	}
	close(jobs)
	wg.Wait()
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

// readStatus omits ahead/behind counts, which nothing reads and which walk
// history for a branch far from its upstream. It also lists paths that match
// an ignore pattern (--ignored=matching), which decide what source watching
// skips; Git does not descend into a matched directory, so this costs nothing
// measurable even beside node_modules. If listing every untracked file
// exceeds the status output limit (an unignored node_modules or build tree),
// untracked directories are collapsed to single "dir/" entries instead.
func readStatus(ctx context.Context, path string) ([]byte, error) {
	// Status gets four times the usual headroom: tracked changes cannot be
	// collapsed, and a mass rename can list hundreds of thousands of paths.
	args := []string{"status", "--porcelain=v2", "--branch", "--no-ahead-behind", "-z", "--untracked-files=all", "--ignored=matching", "--ignore-submodules=none"}
	data, _, err := gitLimited(ctx, path, 4*outputLimit(), false, args...)
	if errors.Is(err, errOutputLimit) {
		args[slices.Index(args, "--untracked-files=all")] = "--untracked-files=normal"
		data, _, err = gitLimited(ctx, path, 4*outputLimit(), false, args...)
	}
	return data, err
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
	data, err := readStatus(ctx, w.Path)
	if err != nil {
		w.Error = err.Error()
		return
	}
	// Reject a branch switch between inventory and status rather than misattribute
	// changes. Only the leading header records count: a renamed file's original
	// path is a record of its own and may itself start with "# branch.".
	for _, field := range strings.Split(string(data), "\x00") {
		if !strings.HasPrefix(field, "# ") {
			break
		}
		if strings.HasPrefix(field, "# branch.head ") {
			branch := strings.TrimPrefix(field, "# branch.head ")
			if branch != w.Branch && !(branch == "(detached)" && w.Detached) {
				w.Error = "branch changed during scan; refresh pending"
				return
			}
		}
		if strings.HasPrefix(field, "# branch.oid ") {
			head := strings.TrimPrefix(field, "# branch.oid ")
			// An unborn branch is listed with an all-zero HEAD; status calls it
			// "(initial)". A real HEAD beside "(initial)" means the ref was deleted.
			if head != w.Head && !(head == "(initial)" && strings.Trim(w.Head, "0") == "") {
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

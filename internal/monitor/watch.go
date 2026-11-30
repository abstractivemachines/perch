package monitor

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/fsnotify/fsnotify"
)

// descriptorBudgetOverride replaces the watch descriptor budget when positive.
// Tests use it; it is atomic because watcher goroutines read it.
var descriptorBudgetOverride atomic.Int64

type Notice struct {
	Paths         []string // bounded relevant event paths, for presentation only
	Request       RefreshRequest
	Error         string
	Refresh       bool
	HealthChanged bool
}
type watchSet struct {
	snapshot       Snapshot
	roots          []string
	discoveryPaths []string
	reconcile      RefreshRequest
}
type Watcher struct {
	Events  <-chan Notice
	updates chan watchSet
}

func NewWatcher(ctx context.Context) (*Watcher, error) {
	native, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	events := make(chan Notice, 16)
	w := &Watcher{Events: events, updates: make(chan watchSet, 1)}
	go w.run(ctx, native, events)
	return w, nil
}

func (w *Watcher) Update(snapshot Snapshot, roots []string) {
	w.update(snapshot, roots, RefreshRequest{Full: true})
}

func (w *Watcher) UpdateResult(result RefreshResult, roots []string) {
	request := result.Reconcile.Merge(RefreshRequest{Worktrees: result.Worktrees})
	// Repeat coverage reconciliation after registration: directories created
	// during the previous walk may predate their parent's native watch.
	request.Rewatch = true
	if result.Full {
		// Reinspect every known repository (Configuration also rereads global
		// config and inventory-only repositories) instead of repeating discovery
		// of the whole home directory. A full follow-up made every startup scan
		// twice, and repeated while a build kept adding directories. The walk
		// reports repositories it finds outside the snapshot separately.
		request = RefreshRequest{Configuration: true, Rewatch: true}
	}
	// Reconcile Git inventory after new watch coverage as well as source status.
	if result.SaveInventory && !result.Full {
		for _, repo := range result.Snapshot.Repositories {
			for _, wt := range repo.Worktrees {
				if result.Affects(wt.Path) {
					request = request.Merge(RefreshRequest{Repositories: []string{repo.Path}})
					break
				}
			}
		}
	}
	if request.Empty() {
		request = RefreshRequest{Full: true}
	}
	w.update(result.Snapshot, roots, request)
}

func (w *Watcher) update(snapshot Snapshot, roots []string, reconcile RefreshRequest) {
	update := watchSet{snapshot: snapshot, roots: append([]string{}, roots...), reconcile: reconcile}
	select {
	case w.updates <- update:
	default:
		select {
		case old := <-w.updates:
			update.reconcile = update.reconcile.Merge(old.reconcile)
		default:
		}
		select {
		case w.updates <- update:
		default:
		}
	}
}

func (w *Watcher) run(ctx context.Context, native *fsnotify.Watcher, events chan Notice) {
	defer native.Close()
	defer close(events)
	var timer *time.Timer
	var tick <-chan time.Time
	var first time.Time
	lastError := ""
	var rules *watchRules
	discoveryPaths := map[string]bool{}
	changedPaths := map[string]bool{}
	// Discovery-only requests (a new directory or Git marker in a watched
	// discovery folder, or a known directory's removal, which names its
	// parent) wait for the debounce and are dropped if their directory is gone
	// by then: tools create and delete scratch and lock directories in a home
	// directory all the time, and one that is already gone holds no repository.
	pendingDiscovery := map[string]bool{}
	modes := statTracker{}
	request := RefreshRequest{}
	emit := func(n Notice) { enqueueNotice(ctx, events, n, lastError) }
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case update := <-w.updates:
			for path := range discoveryPaths {
				if info, err := os.Lstat(path); err == nil && info.IsDir() {
					update.discoveryPaths = append(update.discoveryPaths, path)
				} else {
					delete(discoveryPaths, path)
				}
			}
			next, added, err := updateWatches(ctx, native, update)
			rules = next
			message := ""
			if err != nil {
				message = err.Error()
			}
			changed := message != lastError
			if changed || added {
				// One reconciliation after adding coverage catches writes between
				// the snapshot and registration. Unchanged coverage stays idle.
				reconcile := update.reconcile
				if added && len(next.unknown) > 0 {
					reconcile = reconcile.Merge(RefreshRequest{Discovery: next.unknown})
				}
				// A new watch error may hide changes, so reconcile everything once.
				// A limit that stays reached must not rescan the home directory for
				// every directory added later.
				if err != nil && changed {
					reconcile = RefreshRequest{Full: true}
				}
				emit(Notice{Error: message, HealthChanged: changed, Refresh: added || (changed && err != nil), Request: reconcile})
			}
			lastError = message
		case event, ok := <-native.Events:
			if !ok {
				return
			}
			if !rules.relevant(event) {
				continue
			}
			if event.Op == fsnotify.Chmod {
				if rules.metadataFile(event.Name) || !modes.changed(event.Name, rules.sourceFile(event.Name)) {
					continue
				}
			} else if event.Op&(fsnotify.Write|fsnotify.Create) != 0 && rules.sourceFile(event.Name) {
				modes.observe(event.Name)
			}
			// The changed-path list only labels the notice; its overflow must not
			// widen the refresh. Merge collapses many files into their worktrees.
			if len(changedPaths) < 512 {
				changedPaths[event.Name] = true
			}
			if next := rules.request(event); next.discoveryOnly() {
				pendingDiscovery[next.Discovery[0]] = true
			} else if !request.Full {
				request = request.Merge(next)
			}
			if path := rules.newDiscoveryDirectory(event); path != "" && len(discoveryPaths) < 16384 {
				discoveryPaths[path] = true
			}
			if tick == nil {
				first = time.Now()
				timer = time.NewTimer(150 * time.Millisecond)
				tick = timer.C
			} else if time.Since(first) < 600*time.Millisecond {
				timer.Reset(150 * time.Millisecond)
			}
		case err, ok := <-native.Errors:
			if !ok {
				return
			}
			lastError = err.Error()
			emit(Notice{Error: lastError, HealthChanged: true, Refresh: true, Request: RefreshRequest{Full: true, Identity: true}})
		case <-tick:
			tick = nil
			for root := range pendingDiscovery {
				if _, err := os.Lstat(root); err != nil {
					// Its watch coverage request is gone too, so the dead entry
					// cannot fill the new-directory limit.
					delete(discoveryPaths, root)
				} else if !request.Full {
					request = request.Merge(RefreshRequest{Discovery: []string{root}, Rewatch: true})
				}
			}
			clear(pendingDiscovery)
			if request.Empty() {
				// Every event was a directory that came and went.
				changedPaths = map[string]bool{}
				continue
			}
			paths := make([]string, 0, len(changedPaths))
			for path := range changedPaths {
				paths = append(paths, path)
			}
			changedPaths = map[string]bool{}
			emit(Notice{Refresh: true, Paths: paths, Request: request})
			request = RefreshRequest{}
		}
	}
}

func syncWatches(ctx context.Context, watcher *fsnotify.Watcher, set watchSet) error {
	_, _, err := updateWatches(ctx, watcher, set)
	return err
}

func updateWatches(ctx context.Context, watcher *fsnotify.Watcher, set watchSet) (*watchRules, bool, error) {
	rules := newWatchRules()
	for _, repo := range set.snapshot.Repositories {
		if !repo.InventoryOnly {
			if repo.CommonDir != "" {
				root := canonicalPath(repo.CommonDir)
				rules.metadata[root] = append(rules.metadata[root], repo.Path)
				indexWorktrees(rules, root, repo.Worktrees)
			}
			for _, wt := range repo.Worktrees {
				if !wt.Bare {
					rules.sources = append(rules.sources, sourceScope{canonicalPath(wt.Path), wt.Path, repo.Path})
				}
			}
		}
		paths := []string{repo.CommonDir, repo.Path}
		for _, w := range repo.Worktrees {
			paths = append(paths, w.Path)
		}
		for _, path := range paths {
			if path == "" {
				continue
			}
			if absolute, err := filepath.Abs(path); err == nil {
				path = absolute
			}
			if real, err := filepath.EvalSymlinks(path); err == nil {
				path = real
			}
			if repo.InventoryOnly {
				rules.passive[path] = true
			} else {
				rules.active[path] = true
			}
		}
	}
	wanted := rules.directories
	var firstError error
	// Each worktree's Git ignore rules: ignored directories are skipped by the
	// source walk below, and ignored files' events are dropped.
	ignored := ignoredInSnapshot(set.snapshot)
	for path := range ignored {
		rules.excluded[path] = true
	}
	budget, spent := watchDescriptorBudget(), 0
	if override := descriptorBudgetOverride.Load(); override > 0 {
		budget = int(override)
	}
	exhausted := func() bool { return spent >= budget }
	add := func(path string, role watchRole) {
		absolute, err := filepath.Abs(path)
		if err != nil {
			return
		}
		if resolved, err := filepath.EvalSymlinks(absolute); err == nil {
			absolute = resolved
		}
		if info, err := os.Stat(absolute); err == nil && info.IsDir() {
			if wanted[absolute] == 0 && len(wanted) >= 16384 {
				if firstError == nil {
					firstError = fmt.Errorf("filesystem watch limit reached (16384 directories); some changes need a manual refresh or --interval")
				}
				return
			}
			if wanted[absolute] == 0 {
				cost := watchDescriptorCost(absolute)
				if spent+cost > budget {
					spent = budget
					if firstError == nil {
						firstError = fmt.Errorf("filesystem watch limit reached (%d open files); some changes need a manual refresh or --interval", budget)
					}
					return
				}
				spent += cost
			}
			wanted[absolute] |= role
			rules.knownDirs[absolute] = true
		}
	}
	dependency := RefreshRequest{Configuration: true, Rewatch: true}
	target := func(path string) {
		absolute, err := filepath.Abs(path)
		if err != nil {
			return
		}
		names := []string{absolute}
		if resolved, err := filepath.EvalSymlinks(absolute); err == nil && resolved != absolute {
			names = append(names, resolved)
		}
		for _, name := range names {
			if info, err := os.Lstat(name); err == nil && !info.IsDir() && !info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0 {
				continue
			}
			rules.targets[name] = true
			rules.dependencies[name] = rules.dependencies[name].Merge(dependency)
			// Also observe directory symlinks themselves. Retargeting a Stow
			// directory must be visible even when the resolved directory survives.
			for parent := filepath.Dir(name); ; parent = filepath.Dir(parent) {
				if info, err := os.Lstat(parent); err == nil && info.Mode()&os.ModeSymlink != 0 {
					rules.targets[parent] = true
					rules.dependencies[parent] = rules.dependencies[parent].Merge(dependency)
					if resolved, err := filepath.EvalSymlinks(filepath.Dir(parent)); err == nil {
						rules.targets[filepath.Join(resolved, filepath.Base(parent))] = true
						alias := filepath.Join(resolved, filepath.Base(parent))
						rules.dependencies[alias] = rules.dependencies[alias].Merge(dependency)
					}
					add(filepath.Dir(parent), watchConfiguration)
				}
				if parent == filepath.Dir(parent) {
					break
				}
			}
			// Missing config files/directories still need a watch on the nearest
			// existing ancestor so creating them is observable without polling.
			for parent := filepath.Dir(name); ; parent = filepath.Dir(parent) {
				if info, err := os.Stat(parent); err == nil && info.IsDir() {
					if resolved, err := filepath.EvalSymlinks(parent); err == nil {
						if relative, err := filepath.Rel(parent, name); err == nil {
							rules.targets[filepath.Join(resolved, relative)] = true
							alias := filepath.Join(resolved, relative)
							rules.dependencies[alias] = rules.dependencies[alias].Merge(dependency)
						}
					}
					add(parent, watchConfiguration)
					break
				}
				if parent == filepath.Dir(parent) {
					break
				}
			}
		}
	}
	walk := func(root string, discovery, gitDir bool) {
		if resolved, err := filepath.EvalSymlinks(root); err == nil {
			root = resolved
		}
		metadataRoots := map[string]bool{root: gitDir}
		inMetadataNamespace := func(path string) bool {
			for parent := filepath.Dir(path); ; parent = filepath.Dir(parent) {
				if metadataRoots[parent] {
					relative, err := filepath.Rel(parent, path)
					parts := strings.Split(relative, string(filepath.Separator))
					return err == nil && (parts[0] == "modules" || (parts[0] == "worktrees" && len(parts) == 2))
				}
				if parent == root || parent == filepath.Dir(parent) {
					return false
				}
			}
		}
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil {
				if firstError == nil {
					firstError = err
				}
				if d != nil && d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if !d.IsDir() {
				return nil
			}
			if rules.isPassive(path) {
				return filepath.SkipDir
			}
			if path != root {
				if gitDir {
					// Recognize modules and linked-worktree administrative gitdirs
					// only under a known metadata root. Ref trees can also look valid.
					if inMetadataNamespace(path) {
						if _, err := os.Lstat(filepath.Join(path, "HEAD")); err == nil {
							_, err = git(ctx, root, "rev-parse", "--resolve-git-dir", path)
							metadataRoots[path] = err == nil
						}
					}
					// A worktree inside a bare repository's directory is walked
					// as metadata; its ignored directories are skipped all the same.
					if ignored[path] {
						return filepath.SkipDir
					}
					// Reflogs only accompany ref updates, which are watched directly.
					if (d.Name() == "objects" || d.Name() == "lfs" || d.Name() == "logs") && metadataRoots[filepath.Dir(path)] {
						rules.excluded[path] = true
						return filepath.SkipDir
					}
				} else if SkipDirectory(d.Name()) || d.Name() == ".git" || (discovery && (skipDiscoveryDirectory(path) || lockDirectory(path))) || (!discovery && ignored[path]) {
					// Only source walks honor Git ignore rules: a dotfiles worktree
					// at $HOME that ignores "*" must not hide new repositories.
					if d.Name() != ".git" {
						rules.excluded[path] = true
					}
					return filepath.SkipDir
				}
			}
			if len(wanted) >= 16384 {
				return fmt.Errorf("filesystem watch limit reached (16384 directories); some changes need a manual refresh or --interval")
			}
			if exhausted() {
				return filepath.SkipAll
			}
			role := watchSource
			if gitDir {
				role = watchMetadata
			} else if discovery {
				role = watchDiscovery
			}
			add(path, role)
			if discovery {
				// Remember directory identities to recognize deletion/rename after
				// the path is gone, including children at the shallow watch boundary.
				if children, err := os.ReadDir(path); err == nil {
					for _, child := range children {
						if child.IsDir() {
							rules.knownDirs[filepath.Join(path, child.Name())] = true
						}
					}
				}
				_, gitErr := os.Lstat(filepath.Join(path, ".git"))
				_, headErr := os.Stat(filepath.Join(path, "HEAD"))
				_, objectErr := os.Stat(filepath.Join(path, "objects"))
				if gitErr == nil || headErr == nil && objectErr == nil {
					// A repository created between discovery and registration has no
					// event to announce it; report it for one scoped discovery.
					if path != root && !rules.active[path] && !rules.passive[path] {
						rules.unknown = append(rules.unknown, path)
					}
					return filepath.SkipDir
				}
				relative, err := filepath.Rel(root, path)
				if err != nil {
					return err
				}
				if relative != "." && len(strings.Split(relative, string(filepath.Separator))) >= 2 {
					return filepath.SkipDir
				}
			}
			return nil
		})
		if err != nil && firstError == nil {
			firstError = err
		}
	}
	configDirs := func(root string, entries []ConfigEntry) {
		for _, e := range entries {
			if strings.HasPrefix(e.Origin, "file:") {
				name := strings.TrimPrefix(e.Origin, "file:")
				if !filepath.IsAbs(name) {
					name = filepath.Join(root, name)
				}
				target(name)
			}
			if !e.Redacted && (e.Key == "core.excludesfile" || e.Key == "include.path" || (strings.HasPrefix(e.Key, "includeif.") && strings.HasSuffix(e.Key, ".path"))) {
				name := e.Value
				if home, err := os.UserHomeDir(); err == nil && strings.HasPrefix(name, "~/") {
					name = filepath.Join(home, name[2:])
				}
				if !filepath.IsAbs(name) {
					name = filepath.Join(root, name)
				}
				if e.Key != "core.excludesfile" && !filepath.IsAbs(e.Value) && !strings.HasPrefix(e.Value, "~/") && strings.HasPrefix(e.Origin, "file:") {
					origin := strings.TrimPrefix(e.Origin, "file:")
					if !filepath.IsAbs(origin) {
						origin = filepath.Join(root, origin)
					}
					name = filepath.Join(filepath.Dir(origin), e.Value)
				}
				target(name)
			}
		}
	}
	// Reserve coverage for all repository roots and metadata before spending the
	// watch budget on source subdirectories or discovery-only directories.
	for _, repo := range set.snapshot.Repositories {
		dependency = RefreshRequest{Repositories: []string{repo.Path}, Rewatch: true}
		target(repo.Path)
		if repo.InventoryOnly {
			configDirs(repo.Path, repo.Config)
			if repo.CommonDir != "" {
				target(filepath.Join(repo.CommonDir, "config"))
				target(filepath.Join(repo.CommonDir, "config.worktree"))
			}
			for _, wt := range repo.Worktrees {
				target(wt.Path)
				configDirs(wt.Path, wt.Config)
				// Resolve existing per-worktree config paths without recursively
				// watching shared metadata, refs, indexes, or source directories.
				if data, err := git(ctx, wt.Path, "rev-parse", "--absolute-git-dir"); err == nil {
					gitDir := strings.TrimSuffix(string(data), "\n")
					target(filepath.Join(gitDir, "config.worktree"))
					for _, entry := range wt.Config {
						if strings.HasPrefix(strings.ToLower(entry.Key), "includeif.onbranch:") && strings.HasSuffix(entry.Key, ".path") {
							target(filepath.Join(gitDir, "HEAD"))
							break
						}
					}
				}
			}
			continue
		}
		if repo.CommonDir != "" {
			walk(repo.CommonDir, false, true)
		} else {
			// An explicit selection may be initialized or repaired after launch.
			add(repo.Path, watchDiscovery)
			rules.unresolved[canonicalPath(repo.Path)] = repo.Path
		}
		configDirs(repo.Path, repo.Config)
		for _, wt := range repo.Worktrees {
			target(wt.Path)
			add(wt.Path, watchSource)
			configDirs(wt.Path, wt.Config)
		}
	}
	for _, repo := range set.snapshot.Repositories {
		if repo.InventoryOnly {
			continue
		}
		for _, wt := range repo.Worktrees {
			if !wt.Missing && !wt.Bare {
				walk(wt.Path, false, false)
			}
		}
	}
	for _, root := range set.roots {
		absolute, err := filepath.Abs(root)
		if err != nil {
			continue
		}
		if resolved, err := filepath.EvalSymlinks(absolute); err == nil {
			absolute = resolved
		}
		dependency = RefreshRequest{Discovery: []string{absolute}, Rewatch: true}
		target(absolute)
		walk(absolute, true, false)
		// Watch intermediate parents of known repositories so new sibling
		// checkouts are noticed even below the shallow discovery watch depth.
		for _, repo := range set.snapshot.Repositories {
			for _, wt := range repo.Worktrees {
				for parent := filepath.Dir(wt.Path); ; parent = filepath.Dir(parent) {
					relative, err := filepath.Rel(absolute, parent)
					if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
						break
					}
					if !rules.isPassive(parent) {
						add(parent, watchDiscovery)
					}
					if parent == absolute || parent == filepath.Dir(parent) {
						break
					}
				}
			}
		}
	}
	for _, path := range set.discoveryPaths {
		// A new directory in a repository near a search root (cdk.out in
		// ~/src/app, say) is also a discovery candidate; once its worktree's
		// status reports it ignored, it gets no watch from either side.
		if resolved := resolvedPath(path); ignored[resolved] {
			rules.excluded[resolved] = true
			continue
		}
		walk(path, true, false)
	}
	if set.snapshot.watchAccountConfig {
		dependency = RefreshRequest{Configuration: true, Identity: true, Rewatch: true}
		if directory := githubConfigDirectory(); directory != "" {
			target(filepath.Join(directory, "hosts.yml"))
			target(filepath.Join(directory, "config.yml"))
		}
	}
	home, _ := os.UserHomeDir()
	dependency = RefreshRequest{Configuration: true, Rewatch: true}
	if home != "" {
		target(filepath.Join(home, ".gitconfig"))
	}
	configHome := os.Getenv("XDG_CONFIG_HOME")
	if configHome == "" {
		configHome = filepath.Join(home, ".config")
	}
	target(filepath.Join(configHome, "git", "config"))
	target(filepath.Join(configHome, "git", "ignore"))
	if path := os.Getenv("GIT_CONFIG_GLOBAL"); path != "" {
		target(path)
	}
	if path := os.Getenv("GIT_CONFIG_SYSTEM"); path != "" {
		target(path)
	}
	current := map[string]bool{}
	for _, path := range watcher.WatchList() {
		current[path] = true
		if wanted[path] == 0 {
			_ = watcher.Remove(path)
		}
	}
	added := false
	for path := range wanted {
		if ctx.Err() != nil {
			return rules, added, ctx.Err()
		}
		if !current[path] {
			if err := watcher.Add(path); err != nil {
				if firstError == nil {
					firstError = err
				}
			} else {
				added = true
			}
		}
	}
	return rules, added, firstError
}

// indexWorktrees maps each non-bare worktree's index file to the worktree, so a
// staging write refreshes only that worktree. Linked worktrees record their
// checkout in worktrees/<id>/gitdir; the read refuses special files.
func indexWorktrees(rules *watchRules, root string, worktrees []Worktree) {
	byPath := map[string]string{}
	for _, wt := range worktrees {
		if wt.Bare {
			continue
		}
		if wt.Kind == "main" {
			rules.indexes[filepath.Join(root, "index")] = indexScope{worktree: wt.Path, root: root}
		} else {
			byPath[canonicalPath(wt.Path)] = wt.Path
		}
	}
	if len(byPath) == 0 {
		return
	}
	entries, err := os.ReadDir(filepath.Join(root, "worktrees"))
	if err != nil {
		return
	}
	for _, entry := range entries {
		admin := filepath.Join(root, "worktrees", entry.Name())
		data, err := readCacheFile(filepath.Join(admin, "gitdir"), 4096)
		if err != nil {
			continue
		}
		gitdir := strings.TrimSpace(string(data))
		if !filepath.IsAbs(gitdir) {
			gitdir = filepath.Join(admin, gitdir) // worktree.useRelativePaths
		}
		checkout := canonicalPath(filepath.Dir(gitdir))
		if worktree, ok := byPath[checkout]; ok {
			rules.indexes[filepath.Join(admin, "index")] = indexScope{worktree: worktree, root: root}
		}
	}
}

// A full queue preserves invalidation through reconciliation, and reports the
// latest watcher health rather than replaying an evicted, older transition.
func enqueueNotice(ctx context.Context, events chan Notice, n Notice, health string) {
	select {
	case events <- n:
		return
	default:
	}
	select {
	case <-events:
	default:
	}
	if n.HealthChanged {
		health = n.Error
	}
	n.Refresh, n.Request = true, RefreshRequest{Full: true, Identity: true}
	n.HealthChanged, n.Error = true, health
	select {
	case events <- n:
	case <-ctx.Done():
	}
}

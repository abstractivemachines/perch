package monitor

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// RefreshRequest describes invalidated observations, not a complete event log.
// Empty/unknown notifications and bounded-queue overflow must request Full.
// Files narrows diff reloads only within the worktrees it names; a worktree
// path among Files stands for every file in that worktree.
type RefreshRequest struct {
	Full, Configuration, Identity, Rewatch    bool
	Repositories, Worktrees, Discovery, Files []string
}

func (r RefreshRequest) Empty() bool {
	return !r.Full && !r.Configuration && !r.Identity && !r.Rewatch && len(r.Repositories)+len(r.Worktrees)+len(r.Discovery) == 0
}

// discoveryOnly reports a request to search one directory for repositories
// and rebuild watches, and nothing else: what an event in a watched discovery
// folder asks for.
func (r RefreshRequest) discoveryOnly() bool {
	return len(r.Discovery) == 1 && r.Rewatch && !r.Full && !r.Configuration && !r.Identity && len(r.Repositories)+len(r.Worktrees)+len(r.Files) == 0
}

// Merge does not mutate either input: commands may own earlier snapshots/requests.
func (r RefreshRequest) Merge(other RefreshRequest) RefreshRequest {
	n := RefreshRequest{Full: r.Full || other.Full, Configuration: r.Configuration || other.Configuration, Identity: r.Identity || other.Identity, Rewatch: r.Rewatch || other.Rewatch}
	if n.Full {
		return n
	}
	union := func(a, b []string) []string {
		n := append(slices.Clone(a), b...)
		slices.Sort(n)
		return slices.Compact(n)
	}
	n.Repositories = union(r.Repositories, other.Repositories)
	n.Worktrees = union(r.Worktrees, other.Worktrees)
	n.Discovery = union(r.Discovery, other.Discovery)
	n.Files = union(r.Files, other.Files)
	if len(n.Repositories)+len(n.Worktrees)+len(n.Discovery) > 512 {
		return RefreshRequest{Full: true, Identity: n.Identity}
	}
	// A checkout, pull or formatter run touches many files in few worktrees:
	// reload those worktrees' diffs rather than rescanning everything.
	if len(n.Files) > 512 {
		n.Files = slices.Clone(n.Worktrees)
	}
	// A whole-worktree entry already covers that worktree's files.
	var whole []string
	for _, file := range n.Files {
		if slices.Contains(n.Worktrees, file) {
			whole = append(whole, file)
		}
	}
	if len(whole) > 0 {
		n.Files = slices.DeleteFunc(n.Files, func(file string) bool {
			for _, root := range whole {
				if file != root && within(root, file) {
					return true
				}
			}
			return false
		})
	}
	return n
}

type RefreshResult struct {
	Snapshot                           Snapshot
	Reconcile                          RefreshRequest
	Full, UpdateWatches, SaveInventory bool
	Worktrees, DiffWorktrees, Files    []string
}

func (r RefreshResult) Affects(path string) bool { return r.Full || slices.Contains(r.Worktrees, path) }

func (r RefreshResult) AffectsDiff(worktree, file string) bool {
	if !r.Affects(worktree) {
		return false
	}
	if r.Full || slices.Contains(r.DiffWorktrees, worktree) {
		return true
	}
	// Files narrows only the worktrees it mentions. A request merged from a
	// whole-worktree reconcile and another worktree's file event must still
	// reload the first worktree's diffs.
	selected := filepath.Join(worktree, file)
	narrowed := false
	for _, path := range r.Files {
		if !within(worktree, path) {
			continue
		}
		narrowed = true
		if within(selected, path) || within(path, selected) {
			return true
		}
	}
	return !narrowed
}

func canonicalPath(path string) string {
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	return filepath.Clean(path)
}

func within(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && (rel == "." || filepath.IsLocal(rel))
}

func repositoryKey(repo Repository) string {
	if repo.CommonDir != "" {
		return repo.CommonDir
	}
	return repo.Path
}

// RefreshIncremental preserves observations outside the invalidated scope.
// Configuration/metadata scans keep the original explicit-selection policy;
// selecting a repository for refresh must never opt Other into file monitoring.
func RefreshIncremental(ctx context.Context, previous Snapshot, request RefreshRequest, paths, roots []string, workers int, identity Identity, progress Reporter, owned map[string]bool) RefreshResult {
	if request.Full || previous.Cached || previous.SchemaVersion == 0 {
		s := RefreshWithOwnedRepositories(ctx, paths, roots, workers, identity, progress, owned)
		return RefreshResult{Snapshot: s, Full: true, UpdateWatches: true, SaveInventory: true}
	}
	start := time.Now().UTC()
	if !sameIdentity(previous.identityInfo, identity) {
		request.Configuration = true
	}
	s := previous
	s.identityInfo = identity
	s.Repositories, s.Warnings = slices.Clone(previous.Repositories), slices.Clone(previous.Warnings)
	s.discoveryWarnings = maps.Clone(previous.discoveryWarnings)
	if s.discoveryWarnings == nil {
		s.discoveryWarnings = map[string][]string{}
	}
	removeWarning := func(message string) {
		s.Warnings = slices.DeleteFunc(s.Warnings, func(w string) bool { return w == message })
	}
	if request.Configuration || request.Identity || len(request.Repositories)+len(request.Discovery) > 0 {
		if s.identityWarning != "" {
			removeWarning(s.identityWarning)
		}
		s.identityWarning = identity.Warning
		if identity.Warning != "" {
			s.Warnings = append(s.Warnings, identity.Warning)
		}
		s.watchAccountConfig = identity.Host != ""
	}
	for i := range s.Repositories {
		s.Repositories[i].Worktrees = slices.Clone(s.Repositories[i].Worktrees)
	}
	result := RefreshResult{UpdateWatches: request.Rewatch, Files: slices.Clone(request.Files), Reconcile: request}
	repos := map[string]bool{}
	for _, path := range request.Repositories {
		repos[path] = true
	}
	if request.Configuration || request.Identity {
		for _, repo := range s.Repositories {
			repos[repo.Path] = true
		}
	}
	known := map[string]bool{}
	for _, repo := range s.Repositories {
		known[canonicalPath(repo.Path)] = repo.CommonDir != ""
		for _, w := range repo.Worktrees {
			known[canonicalPath(w.Path)] = repo.CommonDir != ""
		}
	}
	for _, root := range request.Discovery {
		root = canonicalPath(root)
		allowed := false
		for _, configured := range roots {
			allowed = allowed || within(canonicalPath(configured), root)
		}
		if !allowed {
			continue
		}
		result.UpdateWatches = true
		for path, warnings := range s.discoveryWarnings {
			if within(root, path) {
				for _, warning := range warnings {
					removeWarning(warning)
				}
				delete(s.discoveryWarnings, path)
			}
		}
		if _, err := os.Stat(root); !os.IsNotExist(err) {
			found, warnings, warningPaths := discoverDetailed(ctx, []string{root}, progress)
			s.Warnings = append(s.Warnings, warnings...)
			maps.Copy(s.discoveryWarnings, warningPaths)
			for _, path := range found {
				if !known[canonicalPath(path)] {
					repos[path] = true
				}
			}
		}
		for _, repo := range s.Repositories {
			if within(root, canonicalPath(repo.Path)) {
				if _, err := os.Stat(repo.Path); err != nil {
					repos[repo.Path] = true
				}
			}
		}
	}

	type job struct{ repo, tree int }
	jobs := make(chan job)
	var wg sync.WaitGroup
	var mu sync.Mutex
	requested := map[string]bool{}
	for _, path := range request.Worktrees {
		requested[path] = true
	}
	for range max(1, min(workers, 32)) {
		wg.Go(func() {
			for j := range jobs {
				w := &s.Repositories[j.repo].Worktrees[j.tree]
				before := ignoredSignature(*w)
				inspectWorktree(ctx, w, false)
				mu.Lock()
				// A .gitignore edit, git add -f or a checkout changes what
				// source watching skips.
				if ignoredSignature(*w) != before {
					result.UpdateWatches = true
				}
				// A HEAD switch racing a source event requires fresh inventory.
				if w.Error != "" {
					repos[s.Repositories[j.repo].Path] = true
				}
				mu.Unlock()
			}
		})
	}
	for ri := range s.Repositories {
		repo := &s.Repositories[ri]
		for wi := range repo.Worktrees {
			w := &repo.Worktrees[wi]
			if !requested[w.Path] {
				continue
			}
			delete(requested, w.Path)
			mu.Lock()
			if w.Error != "" || w.Missing {
				repos[repo.Path] = true
			}
			refreshRepo := repos[repo.Path]
			mu.Unlock()
			if refreshRepo || repo.InventoryOnly {
				continue
			}
			result.Worktrees = append(result.Worktrees, w.Path)
			jobs <- job{ri, wi}
		}
	}
	close(jobs)
	wg.Wait()
	for path := range requested {
		// A worktree removed since the event has nothing left to inspect; a
		// replayed reconcile after `git worktree remove` must not rescan all.
		if _, err := os.Lstat(path); os.IsNotExist(err) {
			delete(requested, path)
		}
	}
	if len(requested) != 0 {
		// An event from old watch coverage cannot safely be attributed anymore.
		return RefreshIncremental(ctx, previous, RefreshRequest{Full: true}, paths, roots, workers, identity, progress, owned)
	}

	if len(repos) > 0 {
		result.SaveInventory = true
		watchInputsBefore := map[string]string{}
		for _, repo := range s.Repositories {
			if repos[repo.Path] {
				watchInputsBefore[repositoryKey(repo)] = watchInputs(repo)
			}
		}
		var inspectPaths []string
		originalKeys := map[string]string{}
		remove := map[string]bool{}
		for _, repo := range s.Repositories {
			if !repos[repo.Path] {
				continue
			}
			delete(repos, repo.Path)
			candidate := repo.Path
			if _, err := os.Stat(candidate); os.IsNotExist(err) {
				candidate = ""
				for _, w := range repo.Worktrees {
					if info, err := os.Stat(w.Path); err == nil && info.IsDir() {
						candidate = w.Path
						break
					}
				}
				if candidate == "" {
					explicit := false
					for _, path := range paths {
						explicit = explicit || canonicalPath(path) == canonicalPath(repo.Path)
						for _, w := range repo.Worktrees {
							explicit = explicit || canonicalPath(path) == canonicalPath(w.Path)
						}
					}
					if explicit {
						candidate = repo.Path
					} else {
						remove[repositoryKey(repo)] = true
						continue
					}
				}
			}
			inspectPaths = append(inspectPaths, candidate)
			originalKeys[candidate] = repositoryKey(repo)
		}
		for path := range repos {
			inspectPaths = append(inspectPaths, path)
		}
		slices.Sort(inspectPaths)
		fresh := scanWithPolicy(ctx, inspectPaths, workers, progress, ownershipPolicy(ctx, paths, identity, owned))
		for _, repo := range fresh.Repositories {
			for _, w := range repo.Worktrees {
				result.Worktrees = append(result.Worktrees, w.Path)
				result.DiffWorktrees = append(result.DiffWorktrees, w.Path)
			}
			at := -1
			for i, old := range s.Repositories {
				if repositoryKey(old) == repositoryKey(repo) || old.Path == repo.Path || repositoryKey(old) == originalKeys[repo.Path] {
					at = i
					break
				}
			}
			if at < 0 {
				s.Repositories = append(s.Repositories, repo)
				result.UpdateWatches = true
			} else {
				// Preserve the original identity if an alternate checkout cannot
				// resolve its now-missing common directory. Display its error once.
				if repo.CommonDir == "" {
					repo.Path = s.Repositories[at].Path
					repo.CommonDir = s.Repositories[at].CommonDir
				}
				// A metadata write that leaves the repository's paths, worktrees
				// and config unchanged needs no new walk of every watched tree.
				if before, ok := watchInputsBefore[repositoryKey(s.Repositories[at])]; !ok || before != watchInputs(repo) {
					result.UpdateWatches = true
				}
				s.Repositories[at] = repo
			}
		}
		if len(remove) > 0 || len(fresh.Repositories) != len(inspectPaths) {
			result.UpdateWatches = true
		}
		s.Repositories = slices.DeleteFunc(s.Repositories, func(repo Repository) bool { return remove[repositoryKey(repo)] })
	}
	s.StartedAt, s.ObservedAt, s.Cached = start, time.Now().UTC(), false
	s.Complete = len(s.discoveryWarnings) == 0 && ctx.Err() == nil
	for _, repo := range s.Repositories {
		if len(repo.Errors) > 0 {
			s.Complete = false
		}
		for _, w := range repo.Worktrees {
			if w.Error != "" {
				s.Complete = false
			}
		}
	}
	result.Snapshot = s
	return result
}

// watchInputs summarizes what updateWatches derives from a repository.
func watchInputs(repo Repository) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%q %q %t\n", repo.Path, repo.CommonDir, repo.InventoryOnly)
	config := func(entries []ConfigEntry) {
		for _, e := range entries {
			fmt.Fprintf(&b, "%q %q %q %t\n", e.Origin, e.Key, e.Value, e.Redacted)
		}
	}
	config(repo.Config)
	for _, w := range repo.Worktrees {
		fmt.Fprintf(&b, "%q %t %t %q\n", w.Path, w.Bare, w.Missing, ignoredSignature(w))
		config(w.Config)
	}
	return b.String()
}

func sameIdentity(a, b Identity) bool {
	return a.Host == b.Host && a.Login == b.Login && a.OrganizationsKnown == b.OrganizationsKnown && a.Warning == b.Warning && slices.Equal(a.Emails, b.Emails) && maps.Equal(a.Organizations, b.Organizations)
}

// Git markers inside a source directory may change the repository identity.
func gitMarker(path string) bool {
	return filepath.Base(path) == ".git" || strings.Contains(filepath.ToSlash(path), "/.git/")
}

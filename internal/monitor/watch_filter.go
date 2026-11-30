package monitor

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/fsnotify/fsnotify"
)

type watchRole uint8

const (
	watchSource watchRole = 1 << iota
	watchMetadata
	watchDiscovery
	watchConfiguration
)

type watchRules struct {
	directories  map[string]watchRole
	targets      map[string]bool
	knownDirs    map[string]bool
	excluded     map[string]bool
	passive      map[string]bool // Inventory-only roots; exact config targets still win.
	active       map[string]bool // Explicitly monitored nested repositories override passive parents.
	dependencies map[string]RefreshRequest
	sources      []sourceScope
	metadata     map[string][]string
	indexes      map[string]indexScope
	unresolved   map[string]string
	unknown      []string // repositories the discovery walk found outside the snapshot
}

type sourceScope struct{ root, worktree, repo string }

// indexScope names the worktree whose staging an index file records, and the
// metadata root that owns it. A submodule's Git directory also lies inside its
// superproject's metadata, where an index write still refreshes the superproject.
type indexScope struct{ worktree, root string }

func newWatchRules() *watchRules {
	return &watchRules{
		directories: map[string]watchRole{}, targets: map[string]bool{},
		knownDirs: map[string]bool{}, excluded: map[string]bool{}, passive: map[string]bool{}, active: map[string]bool{},
		dependencies: map[string]RefreshRequest{}, metadata: map[string][]string{},
		indexes: map[string]indexScope{}, unresolved: map[string]string{},
	}
}

func (r *watchRules) request(event fsnotify.Event) RefreshRequest {
	name := filepath.Clean(event.Name)
	request := r.dependencies[name]
	structural := event.Op&(fsnotify.Create|fsnotify.Remove|fsnotify.Rename) != 0
	for root, repo := range r.unresolved {
		if within(root, name) {
			request = request.Merge(RefreshRequest{Repositories: []string{repo}, Rewatch: true})
		}
	}
	if structural {
		for target, dependency := range r.dependencies {
			if within(name, target) {
				request = request.Merge(dependency)
			}
		}
	}
	// The deeper root owns an event: a main worktree contains its .git, while
	// a bare repository's worktrees can lie inside its metadata directory.
	deepestSource := ""
	for _, source := range r.sources {
		if within(source.root, name) && len(source.root) > len(deepestSource) {
			deepestSource = source.root
		}
	}
	inMetadata := false
	for root, repos := range r.metadata {
		if !within(root, name) || len(root) < len(deepestSource) {
			continue
		}
		inMetadata = true
		if index, ok := r.indexes[name]; ok && index.root == root {
			// Staging changes one worktree's status, not refs, worktrees or config.
			// Editors and IDEs refresh the index often; a repository rescan for
			// each write was the most expensive response to the most common event.
			request = request.Merge(RefreshRequest{Worktrees: []string{index.worktree}, Files: []string{index.worktree}})
			continue
		}
		// New ref namespaces and administrative directories set Rewatch below;
		// a refreshed repository also updates watches when its inventory changes.
		request = request.Merge(RefreshRequest{Repositories: repos})
	}
	inSource := false
	for _, source := range r.sources {
		if !within(source.root, name) {
			continue
		}
		inSource = true
		if inMetadata {
			// A main worktree contains its own Git directory; the metadata rules
			// above already scoped this event.
			continue
		}
		if name == source.root || gitMarker(name) || filepath.Base(name) == ".gitattributes" {
			request = request.Merge(RefreshRequest{Repositories: []string{source.repo}, Rewatch: true})
		} else {
			rel, _ := filepath.Rel(source.root, name)
			request = request.Merge(RefreshRequest{Worktrees: []string{source.worktree}, Files: []string{filepath.Join(source.worktree, rel)}})
		}
	}
	directory := r.knownDirs[name]
	if info, err := os.Lstat(name); err == nil {
		directory = directory || info.IsDir()
	}
	if structural {
		request.Rewatch = request.Rewatch || directory
	}
	marker := false
	switch filepath.Base(name) {
	case ".git", "HEAD", "objects", "refs":
		marker = true
	}
	if !inSource && (marker || structural && directory) && (r.directories[filepath.Dir(name)]&watchDiscovery != 0 || r.directories[name]&watchDiscovery != 0) {
		root := filepath.Dir(name)
		if info, err := os.Lstat(name); err == nil && info.IsDir() && filepath.Base(name) != ".git" && filepath.Base(name) != "objects" && filepath.Base(name) != "refs" {
			root = name
		}
		request = request.Merge(RefreshRequest{Discovery: []string{root}, Rewatch: true})
	}
	if !request.Empty() {
		return request
	}
	return RefreshRequest{Full: true}
}

func (r *watchRules) relevant(event fsnotify.Event) bool {
	if r == nil {
		return false
	}
	name := filepath.Clean(event.Name)
	// Exact config paths and worktree roots also cover replacement/removal and
	// their symlink targets. Watching a parent never makes its other files relevant.
	if r.targets[name] {
		return true
	}
	if event.Op&(fsnotify.Create|fsnotify.Remove|fsnotify.Rename) != 0 {
		for target := range r.targets {
			if strings.HasPrefix(target, name+string(filepath.Separator)) {
				return true
			}
		}
	}
	if r.excluded[name] || r.isPassive(name) {
		return false
	}
	role := r.directories[filepath.Dir(name)]
	if event.Op&(fsnotify.Remove|fsnotify.Rename) != 0 && r.directories[name] != 0 {
		// fsnotify can report the watched directory itself when it disappears.
		return true
	}
	// A bare repository's worktrees can lie inside its metadata; their files
	// (Cargo.lock, yarn.lock) are source, not Git bookkeeping.
	if role&watchMetadata != 0 && role&watchSource == 0 && metadataNoise(name) {
		return false
	}
	if role&(watchSource|watchMetadata) != 0 {
		if role&watchSource != 0 && SkipDirectory(filepath.Base(name)) {
			if info, err := os.Lstat(name); err == nil && info.IsDir() {
				return false
			}
		}
		return true
	}
	if role&watchDiscovery == 0 {
		return false
	}
	// A Git marker may be a directory or a gitfile. Bare-repository markers
	// also need detection when an existing directory is initialized in place.
	switch filepath.Base(name) {
	case ".git", "HEAD", "objects", "refs":
		return true
	}
	if SkipDirectory(filepath.Base(name)) || skipDiscoveryDirectory(name) {
		return false
	}
	if lockDirectory(name) {
		return false
	}
	if event.Op&(fsnotify.Create|fsnotify.Remove|fsnotify.Rename) == 0 {
		return false
	}
	if r.knownDirs[name] {
		return true
	}
	info, err := os.Lstat(name)
	return err == nil && info.IsDir()
}

// metadataNoise reports Git bookkeeping that never changes what is shown. Lock
// files are renamed onto the real name, which reports its own event, and
// FETCH_HEAD accompanies the remote-tracking ref updates that matter. Ref names
// cannot end in ".lock". Reflog directories are not watched at all.
func metadataNoise(name string) bool {
	return strings.HasSuffix(name, ".lock") || filepath.Base(name) == "FETCH_HEAD"
}

// sourceFile reports whether name is a file in a watched source directory.
func (r *watchRules) sourceFile(name string) bool {
	return r != nil && r.directories[filepath.Dir(filepath.Clean(name))]&watchSource != 0
}

// metadataFile reports whether name is in Git metadata outside any source
// tree. Git changes metadata by renaming files into place, which reports its
// own events, so an attribute-only event there is never a change.
func (r *watchRules) metadataFile(name string) bool {
	if r == nil {
		return false
	}
	role := r.directories[filepath.Dir(filepath.Clean(name))]
	return role&watchMetadata != 0 && role&watchSource == 0
}

// statTracker separates real attribute changes from access-time updates.
// kqueue reports both as Chmod: Git memory-maps .git/index (and large files it
// re-hashes) on every read, so treating each Chmod as a change made every scan
// trigger the next. Truncation, though, is also only a Chmod on macOS.
type statTracker map[string]fileState

type fileState struct {
	mode              fs.FileMode
	size              int64
	modified, changed time.Time // changed is the status-change time (ctime), when available
}

const statTrackerLimit = 16384

func (m statTracker) state(name string) (fileState, bool) {
	info, err := os.Lstat(name)
	if err != nil {
		return fileState{}, false
	}
	return fileState{info.Mode(), info.Size(), info.ModTime(), statusChanged(info)}, true
}

func (m statTracker) store(name string, state fileState) {
	if _, seen := m[name]; !seen && len(m) >= statTrackerLimit {
		for evict := range m {
			delete(m, evict) // One arbitrary entry: never forget everything at once.
			break
		}
	}
	m[name] = state
}

// observe records a file after a write or creation, so the access-time update
// that follows when Git reads it is not mistaken for another change.
func (m statTracker) observe(name string) {
	if state, ok := m.state(name); ok {
		m.store(name, state)
	}
}

// changed reports whether a Chmod-only event changed the file: its mode, size,
// modification or status-change time. For a file not seen before, only a
// recent status change counts; access-time updates never set it. Without a
// status-change time (Windows), the first event for a source file counts.
func (m statTracker) changed(name string, source bool) bool {
	now, ok := m.state(name)
	if !ok {
		return false // Removal and rename report their own events.
	}
	previous, seen := m[name]
	m.store(name, now)
	if seen {
		return now != previous
	}
	if !now.changed.IsZero() {
		return time.Since(now.changed) < 2*time.Second
	}
	return source
}

func (r *watchRules) isPassive(path string) bool {
	for path = filepath.Clean(path); ; path = filepath.Dir(path) {
		if r.active[path] {
			return false
		}
		if r.passive[path] {
			return true
		}
		if path == filepath.Dir(path) {
			return false
		}
	}
}

func (r *watchRules) newDiscoveryDirectory(event fsnotify.Event) string {
	name := filepath.Clean(event.Name)
	if event.Op&fsnotify.Create == 0 || r.directories[filepath.Dir(name)]&watchDiscovery == 0 || filepath.Base(name) == ".git" {
		return ""
	}
	if SkipDirectory(filepath.Base(name)) || skipDiscoveryDirectory(name) {
		return ""
	}
	if info, err := os.Lstat(name); err == nil && info.IsDir() {
		return name
	}
	return ""
}

// lockDirectory reports a lock directory, which never holds a repository.
// Claude Code locks ~/.claude.json by creating ~/.claude.json.lock as a
// directory (the mkdir-as-lock pattern of libraries such as proper-lockfile)
// and removing it moments later, every 25 to 45 seconds. Its creation and
// removal must not search for repositories, and a watch rebuild that happens
// while it exists must not watch it, or its removal searches the whole parent.
func lockDirectory(path string) bool {
	return strings.HasSuffix(path, ".lock")
}

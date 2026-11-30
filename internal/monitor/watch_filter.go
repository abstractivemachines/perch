package monitor

import (
	"os"
	"path/filepath"
	"strings"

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
	unresolved   map[string]string
}

type sourceScope struct{ root, worktree, repo string }

func newWatchRules() *watchRules {
	return &watchRules{
		directories: map[string]watchRole{}, targets: map[string]bool{},
		knownDirs: map[string]bool{}, excluded: map[string]bool{}, passive: map[string]bool{}, active: map[string]bool{},
		dependencies: map[string]RefreshRequest{}, metadata: map[string][]string{},
		unresolved: map[string]string{},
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
	for root, repos := range r.metadata {
		if within(root, name) {
			request = request.Merge(RefreshRequest{Repositories: repos, Rewatch: true})
		}
	}
	inSource := false
	for _, source := range r.sources {
		if !within(source.root, name) {
			continue
		}
		inSource = true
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
	if event.Op&(fsnotify.Create|fsnotify.Remove|fsnotify.Rename) == 0 {
		return false
	}
	if r.knownDirs[name] {
		return true
	}
	info, err := os.Lstat(name)
	return err == nil && info.IsDir()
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

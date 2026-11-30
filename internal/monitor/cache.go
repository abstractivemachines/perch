package monitor

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"
)

type inventoryCache struct {
	Version   int       `json:"version"`
	SavedAt   time.Time `json:"saved_at"`
	Selection string    `json:"selection"`
	Snapshot  Snapshot  `json:"snapshot"`
}

// cacheRoot uses ${XDG_CACHE_HOME:-$HOME/.cache} on every platform, matching
// the UI state and activity directories. os.UserCacheDir ignores XDG_CACHE_HOME
// on macOS, which left caches outside the documented location and let tests
// write into the developer's real ~/Library/Caches.
func cacheRoot() (string, error) {
	if base := os.Getenv("XDG_CACHE_HOME"); filepath.IsAbs(base) {
		return base, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".cache"), nil
}

func cacheFile(directory string, paths, roots []string) (string, string, error) {
	if directory == "" {
		base, err := cacheRoot()
		if err != nil {
			return "", "", err
		}
		directory = filepath.Join(base, "branchwatch")
	}
	normalize := func(values []string) ([]string, error) {
		result := []string{}
		for _, path := range values {
			p, err := filepath.Abs(path)
			if err != nil {
				return nil, err
			}
			if real, err := filepath.EvalSymlinks(p); err == nil {
				p = real
			}
			result = append(result, p)
		}
		sort.Strings(result)
		return result, nil
	}
	p, err := normalize(paths)
	if err != nil {
		return "", "", err
	}
	r, err := normalize(roots)
	if err != nil {
		return "", "", err
	}
	encoded, _ := json.Marshal(struct{ Paths, Roots []string }{p, r})
	sum := sha256.Sum256(encoded)
	key := hex.EncodeToString(sum[:])
	return filepath.Join(directory, "inventory-"+key+".json"), key, nil
}

// Cached inventories contain no working changes, file contents or Git config.
// They are displayed as cached until the complete live scan replaces them.
func LoadInventory(directory string, paths, roots []string) (Snapshot, error) {
	file, key, err := cacheFile(directory, paths, roots)
	if err != nil {
		return Snapshot{}, err
	}
	data, err := readCacheFile(file, 8<<20)
	if err != nil {
		return Snapshot{}, err
	}
	var cached inventoryCache
	if err := json.Unmarshal(data, &cached); err != nil {
		return Snapshot{}, err
	}
	if cached.Version != 1 || cached.Selection != key || time.Since(cached.SavedAt) > 7*24*time.Hour || time.Until(cached.SavedAt) > time.Minute {
		return Snapshot{}, fmt.Errorf("inventory cache is expired or incompatible")
	}
	cached.Snapshot.Cached = true
	cached.Snapshot.Complete = false
	for i := range cached.Snapshot.Repositories {
		cached.Snapshot.Repositories[i].Ownership = Ownership{Group: "uncertain", Reason: "Cached inventory; ownership awaiting verification", Evidence: []string{}}
		cached.Snapshot.Repositories[i].Config = nil
		for j := range cached.Snapshot.Repositories[i].Worktrees {
			w := &cached.Snapshot.Repositories[i].Worktrees[j]
			if w.Bare {
				w.Kind = "bare"
			} else if j == 0 {
				w.Kind = "main"
			} else {
				w.Kind = "linked"
			}
			w.Status, w.Config, w.Operation, w.Error = nil, nil, "", ""
		}
	}
	return cached.Snapshot, nil
}

// SaveInventory also saves partial scans. One unreadable directory under home
// or one prunable worktree would otherwise disable the cache permanently; the
// cache is only a startup hint that a live scan always verifies.
func SaveInventory(directory string, paths, roots []string, snapshot Snapshot) error {
	file, key, err := cacheFile(directory, paths, roots)
	if err != nil {
		return err
	}
	// Copy before stripping observations; the UI may still own the live snapshot.
	copy := snapshot
	copy.Cached, copy.Complete = true, false
	copy.Repositories = append([]Repository{}, snapshot.Repositories...)
	for i := range copy.Repositories {
		repo := &copy.Repositories[i]
		repo.Config, repo.Errors = nil, nil
		repo.Worktrees = append([]Worktree{}, repo.Worktrees...)
		for j := range repo.Worktrees {
			w := &repo.Worktrees[j]
			w.Status, w.Config, w.Error, w.Operation = nil, nil, "", ""
		}
	}
	data, err := json.Marshal(inventoryCache{Version: 1, SavedAt: time.Now().UTC(), Selection: key, Snapshot: copy})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(file), ".inventory-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	if _, err := temp.Write(data); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Rename(temp.Name(), file)
}

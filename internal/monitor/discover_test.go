package monitor

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestAutomaticTargetsPreferCurrentRepository(t *testing.T) {
	repo := fixture(t)
	nested := filepath.Join(repo, "nested")
	if err := os.Mkdir(nested, 0755); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	repos, roots, err := DefaultTargets(context.Background(), nested, home)
	if err != nil || len(repos) != 1 || repos[0] != nested || len(roots) != 0 {
		t.Fatalf("inside repo: %v %v %v", repos, roots, err)
	}
	repos, roots, err = DefaultTargets(context.Background(), home, home)
	if err != nil || len(repos) != 0 || len(roots) != 1 || roots[0] != home {
		t.Fatalf("outside repo: %v %v %v", repos, roots, err)
	}
	writeTest(t, filepath.Join(home, ".git"), "invalid git pointer\n")
	_, roots, err = DefaultTargets(context.Background(), home, home)
	if err == nil || len(roots) != 0 {
		t.Fatal("broken repository silently widened discovery")
	}
}

func TestDashboardDiscoversOtherReposWhenLaunchedInsideCheckout(t *testing.T) {
	repo := fixture(t)
	home := filepath.Dir(repo)
	other := filepath.Join(home, "other")
	if err := os.Mkdir(other, 0755); err != nil {
		t.Fatal(err)
	}
	gitTest(t, other, "init", "-b", "other-main")
	repos, roots, err := DashboardTargets(context.Background(), repo, home)
	if err != nil || len(repos) != 0 || len(roots) != 1 || roots[0] != home {
		t.Fatalf("dashboard still limited to current repo: %v %v %v", repos, roots, err)
	}
	snapshot := ScanRoots(context.Background(), repos, roots, 1)
	if !snapshot.Complete || len(snapshot.Repositories) != 2 {
		t.Fatalf("dashboard missed other checkouts: %+v", snapshot)
	}
	outside := fixture(t)
	repos, roots, err = DashboardTargets(context.Background(), outside, home)
	if err != nil || len(repos) != 1 || repos[0] != outside || len(roots) != 1 || roots[0] != home {
		t.Fatalf("outside-home current checkout was lost: %v %v %v", repos, roots, err)
	}
}

func TestDiscoveryFindsHiddenCheckoutsAndSkipsToolCaches(t *testing.T) {
	_ = fixture(t) // Isolate Git configuration from the workstation.
	home := t.TempDir()
	for _, relative := range []string{"Documents/code/app", ".dotfiles", ".config/nvim", ".npm/cache-copy", ".cache/tool-copy"} {
		path := filepath.Join(home, relative)
		if err := os.MkdirAll(path, 0755); err != nil {
			t.Fatal(err)
		}
		gitTest(t, path, "init", "-b", "main")
	}
	paths, warnings := Discover(context.Background(), []string{home})
	if len(warnings) != 0 || len(paths) != 3 {
		t.Fatalf("home discovery: %v %v", paths, warnings)
	}
	for _, relative := range []string{"Documents/code/app", ".dotfiles", ".config/nvim"} {
		found := false
		for _, path := range paths {
			if path == filepath.Join(home, relative) {
				found = true
			}
		}
		if !found {
			t.Fatalf("missing checkout %s", relative)
		}
	}
	// Home-relative tool storage, such as Codex's temporary plugin clones.
	t.Setenv("HOME", home)
	for _, relative := range []string{".codex/tmp", ".codex/.tmp", ".codex/plugins/cache"} {
		if !skipDiscoveryDirectory(filepath.Join(home, relative)) {
			t.Fatalf("%s not skipped", relative)
		}
	}
	if skipDiscoveryDirectory(filepath.Join(home, ".codex")) {
		t.Fatal(".codex itself skipped")
	}
	paths, warnings = Discover(context.Background(), []string{filepath.Join(home, ".npm")})
	if len(warnings) != 0 || len(paths) != 1 || paths[0] != filepath.Join(home, ".npm/cache-copy") {
		t.Fatalf("explicit root should bypass default exclusion: %v %v", paths, warnings)
	}
}

func TestDiscoverySkipsMacOSMediaFolders(t *testing.T) {
	_ = fixture(t) // Isolate Git configuration from the workstation.
	home := t.TempDir()
	t.Setenv("HOME", home)
	macOS := runtime.GOOS == "darwin"
	for _, name := range []string{"Music", "Movies", "Pictures"} {
		if skipped := skipDiscoveryDirectory(filepath.Join(home, name)); skipped != macOS {
			t.Fatalf("%s skipped on %s: %t, want %t", name, runtime.GOOS, skipped, macOS)
		}
	}
	if !macOS {
		t.Skip("media folders are skipped on macOS only")
	}
	for _, relative := range []string{"src/app", "Music/kept", "Movies/kept", "Pictures/kept"} {
		path := filepath.Join(home, relative)
		if err := os.MkdirAll(path, 0755); err != nil {
			t.Fatal(err)
		}
		gitTest(t, path, "init", "-b", "main")
	}
	// Stands in for a library macOS will not open.
	locked := filepath.Join(home, "Music", "GarageBand")
	if err := os.Mkdir(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0755) })
	snapshot := ScanRoots(context.Background(), nil, []string{home}, 1)
	var found []string
	for _, repo := range snapshot.Repositories {
		found = append(found, repo.Path)
	}
	if !snapshot.Complete || len(snapshot.Warnings) != 0 || len(found) != 1 || found[0] != filepath.Join(home, "src/app") {
		t.Fatalf("home scan searched media folders: complete=%t warnings=%v repositories=%v", snapshot.Complete, snapshot.Warnings, found)
	}
	if skipDiscoveryDirectory(filepath.Join(home, "src", "Music")) {
		t.Fatal("a nested Music folder was skipped")
	}
	paths, _ := Discover(context.Background(), []string{filepath.Join(home, "Music")})
	if len(paths) != 1 || paths[0] != filepath.Join(home, "Music/kept") {
		t.Fatalf("explicit root should still be searched: %v", paths)
	}
}

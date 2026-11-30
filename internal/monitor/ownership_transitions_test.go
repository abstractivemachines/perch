package monitor

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/fsnotify/fsnotify"
)

func TestBranchConditionalConfigRestoresMonitoring(t *testing.T) {
	repo, identity := otherFixture(t)
	gitTest(t, repo, "remote", "remove", "origin")
	other, mine := filepath.Join(t.TempDir(), "other.gitconfig"), filepath.Join(t.TempDir(), "mine.gitconfig")
	writeTest(t, other, "[remote \"origin\"]\nurl = https://github.com/third-party/repo.git\n")
	writeTest(t, mine, "[remote \"origin\"]\nurl = https://github.com/developer/repo.git\n")
	gitTest(t, repo, "config", "includeIf.onbranch:main.path", other)
	gitTest(t, repo, "config", "includeIf.onbranch:mine.path", mine)
	gitTest(t, repo, "branch", "mine")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w, err := NewWatcher(ctx)
	if err != nil {
		t.Fatal(err)
	}
	s := Refresh(ctx, nil, []string{repo}, 1, identity, nil)
	if !s.Repositories[0].InventoryOnly {
		t.Fatalf("fixture not Other: %+v", s.Repositories[0].Ownership)
	}
	w.Update(s, []string{repo})
	waitRefresh(t, w.Events)
	expectIdle(t, w.Events)
	gitTest(t, repo, "switch", "mine")
	waitRefresh(t, w.Events)
	s = Refresh(ctx, nil, []string{repo}, 1, identity, nil)
	if s.Repositories[0].InventoryOnly || s.Repositories[0].Ownership.Group != "owned" || s.Repositories[0].Worktrees[0].Status == nil {
		t.Fatal("HEAD-dependent ownership did not restore monitoring")
	}
}

func TestGitHubAccountSwitchWakesOwnershipRefresh(t *testing.T) {
	for _, custom := range []bool{false, true} {
		t.Run(map[bool]string{false: "xdg", true: "override"}[custom], func(t *testing.T) {
			repo, _ := otherFixture(t)
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
			t.Setenv("XDG_CACHE_HOME", filepath.Join(home, "cache"))
			t.Setenv("GH_HOST", "github.com")
			t.Setenv("GH_CONFIG_DIR", "")
			for _, key := range []string{"GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN"} {
				t.Setenv(key, "")
			}
			if custom {
				t.Setenv("GH_CONFIG_DIR", filepath.Join(home, "custom-gh"))
			}
			directory := githubConfigDirectory()
			if err := os.MkdirAll(directory, 0700); err != nil {
				t.Fatal(err)
			}
			account := filepath.Join(directory, "hosts.yml")
			writeTest(t, account, "developer")
			t.Setenv("BRANCHWATCH_TEST_ACCOUNT", account)
			script := `#!/bin/sh
login=$(cat "$BRANCHWATCH_TEST_ACCOUNT")
if [ "$1" = config ]; then printf '%s\n' "$login"; exit 0; fi
case "$*" in
 *memberships*) printf '[]\n';;
 *) printf '{"login":"%s","id":42}\n' "$login";;
esac
`
			if err := os.WriteFile(filepath.Join(home, "gh"), []byte(script), 0755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", home+string(os.PathListSeparator)+os.Getenv("PATH"))
			provider := &IdentityProvider{}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			w, err := NewWatcher(ctx)
			if err != nil {
				t.Fatal(err)
			}
			s := Refresh(ctx, nil, []string{repo}, 1, provider.Get(ctx), nil)
			if !s.Repositories[0].InventoryOnly {
				t.Fatal("fixture not Other")
			}
			w.Update(s, []string{repo})
			waitRefresh(t, w.Events)
			expectIdle(t, w.Events)
			writeTest(t, filepath.Join(directory, "unrelated.json"), "noise")
			expectIdle(t, w.Events)
			writeTest(t, account, "third-party")
			waitRefresh(t, w.Events)
			s = Refresh(ctx, nil, []string{repo}, 1, provider.Get(ctx), nil)
			if s.Repositories[0].InventoryOnly || s.Repositories[0].Ownership.Group != "owned" {
				t.Fatal("account switch did not restore monitoring")
			}
			// Offline snapshots do not subscribe to unused account settings.
			s = Refresh(ctx, nil, []string{repo}, 1, Identity{}, nil)
			native, err := fsnotify.NewWatcher()
			if err != nil {
				t.Fatal(err)
			}
			defer native.Close()
			rules, _, err := updateWatches(ctx, native, watchSet{snapshot: s, roots: []string{repo}})
			if err != nil {
				t.Fatal(err)
			}
			if rules.relevant(fsnotify.Event{Name: account, Op: fsnotify.Write}) {
				t.Fatal("offline mode watches account settings")
			}
		})
	}
}

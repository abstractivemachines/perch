package monitor

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestInventoryCacheIsScopedPrivateAndDoesNotCacheChanges(t *testing.T) {
	repo := fixture(t)
	writeTest(t, filepath.Join(repo, "private-file"), "private contents")
	snapshot := Scan(context.Background(), []string{repo}, 1)
	snapshot.Repositories[0].Ownership = Ownership{Group: "owned", Reason: "test"}
	directory := t.TempDir()
	if err := SaveInventory(directory, []string{repo}, nil, snapshot); err != nil {
		t.Fatal(err)
	}
	file, _, _ := cacheFile(directory, []string{repo}, nil)
	info, _ := os.Stat(file)
	if info.Mode().Perm() != 0600 {
		t.Fatalf("cache permissions: %v", info.Mode())
	}
	data, _ := os.ReadFile(file)
	if strings.Contains(string(data), "private-file") || strings.Contains(string(data), "private contents") {
		t.Fatal("cached working changes")
	}
	cached, err := LoadInventory(directory, []string{repo}, nil)
	if err != nil || !cached.Cached || cached.Complete || cached.Repositories[0].Worktrees[0].Status != nil || cached.Repositories[0].Ownership.Group != "uncertain" {
		t.Fatalf("unsafe cached state: %+v %v", cached, err)
	}
	if snapshot.Repositories[0].Worktrees[0].Status == nil || snapshot.Repositories[0].Ownership.Group != "owned" {
		t.Fatal("saving cache mutated live snapshot")
	}
	if _, err := LoadInventory(directory, nil, []string{repo}); err == nil {
		t.Fatal("cache crossed explicit repo/root boundary")
	}
	var stored inventoryCache
	if err := json.Unmarshal(data, &stored); err != nil {
		t.Fatal(err)
	}
	stored.SavedAt = time.Now().Add(-8 * 24 * time.Hour)
	expired, _ := json.Marshal(stored)
	if err := os.WriteFile(file, expired, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadInventory(directory, []string{repo}, nil); err == nil {
		t.Fatal("accepted expired cache")
	}
}

func TestOwnershipUsesAccountAndRolesWithoutEquatingAuthorshipWithOwnership(t *testing.T) {
	repo := fixture(t)
	gitTest(t, repo, "config", "user.email", "developer@example.test")
	identity := Identity{Host: "github.com", Login: "developer", Emails: []string{"developer@example.test"}, Organizations: map[string]string{"owned-org": "admin", "member-org": "member"}, OrganizationsKnown: true}
	localGroup := "uncertain"
	if ownedByCurrentUser(repo) && ownedByCurrentUser(filepath.Join(repo, ".git")) {
		localGroup = "owned"
	}
	for _, tc := range []struct{ name, url, want string }{
		{"personal", "https://github.com/developer/repo.git", "owned"},
		{"admin", "git@github.com:owned-org/repo.git", "owned"},
		{"member", "ssh://git@github.com/member-org/repo.git", "uncertain"},
		{"third-party", "https://github.com/third-party/repo.git", "other"},
		{"other-host", "https://gitlab.com/developer/repo.git", "uncertain"},
		{"no-remote", "", localGroup},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := Repository{Path: repo, Config: []ConfigEntry{}}
			if tc.url != "" {
				r.Config = append(r.Config, ConfigEntry{Key: "remote.origin.url", Value: tc.url})
			}
			result := AssessOwnership(context.Background(), r, identity)
			if result.Group != tc.want {
				t.Fatalf("%s: %+v", tc.name, result)
			}
		})
	}
	r := Repository{Path: repo, Config: []ConfigEntry{{Key: "remote.origin.url", Value: "https://github.com/third-party/repo.git"}}}
	identity.Emails = append(identity.Emails, "fixture@example.test")
	result := AssessOwnership(context.Background(), r, identity)
	if result.Group != "uncertain" || result.AuthorMatches != 1 {
		t.Fatalf("authorship treated as ownership: %+v", result)
	}
	identity.Emails = []string{"developer@example.test"}
	r.Config = append(r.Config, ConfigEntry{Key: "remote.fork.url", Value: "https://github.com/developer/repo.git"})
	if result := AssessOwnership(context.Background(), r, identity); result.Group != "uncertain" {
		t.Fatalf("fork evidence ignored: %+v", result)
	}
	identity.Login = ""
	r.Config = []ConfigEntry{{Key: "remote.origin.url", Value: "https://github.com/developer/repo.git"}}
	if result := AssessOwnership(context.Background(), r, identity); result.Group != "uncertain" {
		t.Fatal("unverified identity asserted ownership")
	}
}

func TestProgressReportsDiscoveryAndCompletedWorktrees(t *testing.T) {
	repo := fixture(t)
	var events []Progress
	progress := Reporter(func(p Progress) { events = append(events, p) })
	_, warnings := DiscoverWithProgress(context.Background(), []string{filepath.Dir(repo)}, progress)
	if len(warnings) != 0 {
		t.Fatal(warnings)
	}
	snapshot := ScanWithProgress(context.Background(), []string{repo}, 2, progress)
	if !snapshot.Complete {
		t.Fatal("fixture scan failed")
	}
	found := false
	for _, p := range events {
		if p.Total > 0 && p.Completed > p.Total {
			t.Fatal("progress exceeds total")
		}
		if p.Phase == "Reading worktrees" && p.Total == 1 && p.Completed == 1 {
			found = true
		}
	}
	if !found {
		t.Fatal("missing completed worktree progress")
	}
}

func TestIdentityCacheTracksActiveAccountAndOrganizationRoles(t *testing.T) {
	_ = fixture(t)
	directory := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", filepath.Join(directory, "cache"))
	t.Setenv("GH_HOST", "github.com")
	for _, key := range []string{"GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN"} {
		t.Setenv(key, "")
	}
	active := filepath.Join(directory, "active")
	t.Setenv("BRANCHWATCH_TEST_ACCOUNT", active)
	writeTest(t, active, "alice")
	script := `#!/bin/sh
login=$(cat "$BRANCHWATCH_TEST_ACCOUNT")
if [ "$1" = config ]; then printf '%s\n' "$login"; exit 0; fi
case "$*" in
  *memberships*) printf '%s\n' '[{"role":"admin","state":"active","organization":{"login":"Owned"}}]' '[{"role":"member","state":"active","organization":{"login":"Shared"}}]' ;;
  *) printf '{"login":"%s","id":42}\n' "$login" ;;
esac
`
	path := filepath.Join(directory, "gh")
	if err := os.WriteFile(path, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", directory+string(os.PathListSeparator)+os.Getenv("PATH"))
	p := &IdentityProvider{}
	first := p.Get(context.Background())
	if first.Login != "alice" || first.Organizations["owned"] != "admin" || first.Organizations["shared"] != "member" {
		t.Fatalf("identity: %+v", first)
	}
	writeTest(t, active, "bob")
	second := p.Get(context.Background())
	if second.Login != "bob" {
		t.Fatalf("reused previous account: %+v", second)
	}
	p = &IdentityProvider{}
	if again := p.Get(context.Background()); again.Login != "bob" {
		t.Fatal("disk cache crossed account boundary")
	}
}

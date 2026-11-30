package monitor

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func resetAccessMemo(t *testing.T) {
	t.Helper()
	reset := func() {
		accessMemo.Lock()
		accessMemo.cache, accessMemo.loaded = accessCache{}, false
		accessMemo.Unlock()
	}
	reset()
	t.Cleanup(reset)
}

// fakeGHScript installs a gh that logs each invocation's arguments, one per
// line, then runs body. It also sandboxes the cache and clears token overrides.
func fakeGHScript(t *testing.T, body string) (logPath string) {
	t.Helper()
	directory := t.TempDir()
	logPath = filepath.Join(directory, "calls.log")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> '" + logPath + "'\n" + body + "\n"
	if err := os.WriteFile(filepath.Join(directory, "gh"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", directory+string(os.PathListSeparator)+os.Getenv("PATH"))
	for _, key := range []string{"GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN"} {
		t.Setenv(key, "")
	}
	t.Setenv("XDG_CACHE_HOME", filepath.Join(directory, "cache"))
	return logPath
}

// fakeGH installs a gh that prints response and exits with status.
func fakeGH(t *testing.T, response string, status int) (logPath string) {
	t.Helper()
	responsePath := filepath.Join(t.TempDir(), "response.json")
	writeTest(t, responsePath, response)
	return fakeGHScript(t, fmt.Sprintf("cat '%s'\nexit %d", responsePath, status))
}

func ghCalls(t *testing.T, logPath string) []string {
	t.Helper()
	data, err := os.ReadFile(logPath)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
}

func accessCachePath() string {
	return filepath.Join(os.Getenv("XDG_CACHE_HOME"), "perch", "access.json")
}

func writeAccessCache(t *testing.T, cache accessCache) {
	t.Helper()
	if err := writePrivateJSON(accessCachePath(), cache); err != nil {
		t.Fatal(err)
	}
}

func readAccessCache(t *testing.T) (accessCache, bool) {
	t.Helper()
	data, err := os.ReadFile(accessCachePath())
	if os.IsNotExist(err) {
		return accessCache{}, false
	}
	if err != nil {
		t.Fatal(err)
	}
	var cache accessCache
	if err := json.Unmarshal(data, &cache); err != nil {
		t.Fatal(err)
	}
	return cache, true
}

func ageAccessEntry(key string, age time.Duration) {
	accessMemo.Lock()
	defer accessMemo.Unlock()
	entry := accessMemo.cache.Entries[key]
	at := time.Now().UTC().Add(-age)
	entry.ObservedAt, entry.CheckedAt = at, at
	accessMemo.cache.Entries[key] = entry
}

func memberIdentity() Identity {
	return Identity{
		Host:               "github.com",
		Login:              "developer",
		Organizations:      map[string]string{"member-org": "member", "owned-org": "admin"},
		OrganizationsKnown: true,
	}
}

func TestOrganizationPushAccessMarksRepositoryYours(t *testing.T) {
	identity := memberIdentity()
	repo := Repository{Path: t.TempDir(), Config: []ConfigEntry{{Key: "remote.origin.url", Value: "git@github.com:Member-Org/App.git"}}}
	if key := accessKey(repo, identity); key != "member-org/app" {
		t.Fatalf("access key = %q", key)
	}
	const pushable = "You can push to the primary remote"
	const readOnly = "Organization membership without push access does not establish ownership"
	const unverified = "Organization membership does not establish ownership"
	for _, tc := range []struct{ permission, group, reason, evidence string }{
		{"write", "owned", pushable, "GitHub repository permission: write"},
		{"maintain", "owned", pushable, "GitHub repository permission: maintain"},
		{"admin", "owned", pushable, "GitHub repository permission: admin"},
		{"triage", "uncertain", readOnly, "GitHub repository permission: triage"},
		{"read", "uncertain", readOnly, "GitHub repository permission: read"},
		{"none", "uncertain", readOnly, "GitHub reports no access to this repository for this account or token"},
		{"unavailable", "uncertain", unverified, "GitHub declined to report this repository's permission (organization SSO or app restrictions, for example)"},
		{"", "uncertain", unverified, "Repository permission not verified"},
	} {
		result := assessOwnership(context.Background(), repo, identity, tc.permission)
		if result.Group != tc.group || result.Reason != tc.reason {
			t.Errorf("permission %q: %s / %s", tc.permission, result.Group, result.Reason)
		}
		found := false
		for _, evidence := range result.Evidence {
			found = found || evidence == tc.evidence
		}
		if !found {
			t.Errorf("permission %q: evidence %q missing from %v", tc.permission, tc.evidence, result.Evidence)
		}
	}
}

func TestAccessKeyOnlyCoversNonAdministeredOrganizations(t *testing.T) {
	identity := memberIdentity()
	for url, want := range map[string]string{
		"https://github.com/member-org/app.git":       "member-org/app",
		"https://github.com/owned-org/app.git":        "", // already Yours
		"https://github.com/developer/app.git":        "", // already Yours
		"https://github.com/stranger/app.git":         "", // not an organization of the account
		"https://gitlab.com/member-org/app.git":       "", // another host
		"https://github.com/member-org/group/app":     "", // not a GitHub owner
		"/srv/git/member-org/app.git":                 "",
		"https://github.com/member-org/app.git/":      "member-org/app",
		"ssh://git@github.com/member-org/a.b-c_d.git": "member-org/a.b-c_d",
	} {
		repo := Repository{Config: []ConfigEntry{{Key: "remote.origin.url", Value: url}}}
		if got := accessKey(repo, identity); got != want {
			t.Errorf("%s: %q, want %q", url, got, want)
		}
	}
	repo := Repository{Config: []ConfigEntry{{Key: "remote.origin.url", Value: "https://github.com/member-org/app.git"}}}
	if got := accessKey(repo, Identity{}); got != "" {
		t.Errorf("offline identity looked up %q", got)
	}
}

func TestRepositoryAccessBatchesAndCachesForTheActiveAccount(t *testing.T) {
	resetAccessMemo(t)
	// gh exits nonzero when any alias fails but still prints the others.
	log := fakeGH(t, `{"data":{"r0":{"viewerPermission":"WRITE"},"r1":null},"errors":[{"type":"NOT_FOUND","path":["r1"]}]}`, 1)
	identity := memberIdentity()
	keys := []string{"member-org/app", "", "member-org/gone", "member-org/app"}
	calls := func() int { return len(ghCalls(t, log)) }

	got := repositoryAccess(context.Background(), identity, keys)
	if len(got) != 2 || got["member-org/app"] != "write" || got["member-org/gone"] != "none" {
		t.Fatalf("access = %v", got)
	}
	if calls() != 1 {
		t.Fatalf("want one batched request, got %q", ghCalls(t, log))
	}
	request := ghCalls(t, log)[0]
	for _, want := range []string{"graphql", "o0=member-org", "n0=app", "n1=gone"} {
		if !strings.Contains(request, want) {
			t.Fatalf("request %q lacks %q", request, want)
		}
	}
	if strings.Contains(request, "n2=") {
		t.Fatalf("duplicate or empty key queried: %q", request)
	}

	if again := repositoryAccess(context.Background(), identity, keys); len(again) != 2 || calls() != 1 {
		t.Fatalf("memory cache unused: %v, %d calls", again, calls())
	}
	resetAccessMemo(t) // a new process reads the disk cache
	if again := repositoryAccess(context.Background(), identity, keys); again["member-org/app"] != "write" || calls() != 1 {
		t.Fatalf("disk cache unused: %v, %d calls", again, calls())
	}

	// Answers expire after accessTTL, in memory and on disk.
	ageAccessEntry("member-org/app", accessTTL+time.Second)
	repositoryAccess(context.Background(), identity, keys[:1])
	if calls() != 2 {
		t.Fatalf("expired answer reused: %d calls", calls())
	}
	stale := time.Now().UTC().Add(-accessTTL - time.Second)
	writeAccessCache(t, accessCache{Version: accessVersion, Host: "github.com", Login: "developer", Entries: map[string]accessEntry{
		"member-org/app": {Permission: "read", ObservedAt: stale, CheckedAt: stale},
	}})
	resetAccessMemo(t)
	if again := repositoryAccess(context.Background(), identity, keys[:1]); again["member-org/app"] != "write" || calls() != 3 {
		t.Fatalf("expired disk answer reused: %v, %d calls", again, calls())
	}

	// Another login or another host on the same login is another account.
	other := identity
	other.Login = "someone-else"
	repositoryAccess(context.Background(), other, keys[:1])
	if calls() != 4 {
		t.Fatal("cached permissions crossed an account boundary")
	}
	enterprise := identity
	enterprise.Host = "ghe.example.com"
	repositoryAccess(context.Background(), enterprise, keys[:1])
	if calls() != 5 || !strings.Contains(ghCalls(t, log)[4], "--hostname ghe.example.com") {
		t.Fatalf("cached permissions crossed a host boundary: %q", ghCalls(t, log))
	}
	// Switching accounts within one process reads the new account's disk
	// cache rather than querying again.
	now := time.Now().UTC()
	writeAccessCache(t, accessCache{Version: accessVersion, Host: "github.com", Login: "developer", Entries: map[string]accessEntry{
		"member-org/app": {Permission: "maintain", ObservedAt: now, CheckedAt: now},
	}})
	if again := repositoryAccess(context.Background(), identity, keys[:1]); again["member-org/app"] != "maintain" || calls() != 5 {
		t.Fatalf("disk cache not reloaded after an account switch: %v, %d calls", again, calls())
	}
}

func TestRepositoryAccessSplitsRequestsAtTheBatchSize(t *testing.T) {
	resetAccessMemo(t)
	// docs/reference.md promises one request per 50 repositories. Every
	// request answers only its first alias.
	const batch = 50
	log := fakeGH(t, `{"data":{"r0":{"viewerPermission":"WRITE"}}}`, 0)
	keys := make([]string, batch+1)
	for i := range keys {
		keys[i] = fmt.Sprintf("member-org/repo-%d", i)
	}
	got := repositoryAccess(context.Background(), memberIdentity(), keys)
	calls := ghCalls(t, log)
	if len(calls) != 2 {
		t.Fatalf("%d keys took %d requests", len(keys), len(calls))
	}
	first, second := calls[0], calls[1]
	if !strings.Contains(first, "n0=repo-0 ") {
		first, second = second, first
	}
	if !strings.Contains(first, fmt.Sprintf("n%d=repo-%d", batch-1, batch-1)) || strings.Contains(first, fmt.Sprintf("n%d=", batch)) {
		t.Fatalf("first request is not one full batch: %q", first)
	}
	if !strings.Contains(second, fmt.Sprintf("n0=repo-%d", batch)) {
		t.Fatalf("second request: %q", second)
	}
	if got[keys[0]] != "write" || got[keys[batch]] != "write" || got[keys[1]] != "" || len(got) != 2 {
		t.Fatalf("answers mapped to the wrong keys: %v", got)
	}
}

func TestRepositoryAccessRetriesFailuresWithoutPersistingThem(t *testing.T) {
	resetAccessMemo(t)
	log := fakeGH(t, "", 1)
	identity := memberIdentity()
	keys := []string{"member-org/app"}
	if got := repositoryAccess(context.Background(), identity, keys); len(got) != 0 {
		t.Fatalf("failed lookup produced %v", got)
	}
	repositoryAccess(context.Background(), identity, keys)
	if calls := ghCalls(t, log); len(calls) != 1 {
		t.Fatalf("failure retried immediately: %d calls", len(calls))
	}
	if stored, ok := readAccessCache(t); ok && len(stored.Entries) != 0 {
		t.Fatalf("failure persisted: %+v", stored)
	}
	ageAccessEntry("member-org/app", 2*accessRetry)
	repositoryAccess(context.Background(), identity, keys)
	if calls := ghCalls(t, log); len(calls) != 2 {
		t.Fatalf("failure not retried after %s: %d calls", accessRetry, len(calls))
	}
}

func TestRepositoryAccessKeepsTheLastAnswerWhileLookupsFail(t *testing.T) {
	resetAccessMemo(t)
	log := fakeGH(t, "", 1)
	identity := memberIdentity()
	keys := []string{"member-org/app"}
	observed := time.Now().UTC().Add(-accessTTL - time.Minute)
	writeAccessCache(t, accessCache{Version: accessVersion, Host: "github.com", Login: "developer", Entries: map[string]accessEntry{
		"member-org/app": {Permission: "write", ObservedAt: observed, CheckedAt: observed},
	}})
	if got := repositoryAccess(context.Background(), identity, keys); got["member-org/app"] != "write" {
		t.Fatalf("a failed refresh dropped the last answer: %v", got)
	}
	if len(ghCalls(t, log)) != 1 {
		t.Fatal("expired answer was not refreshed")
	}
	if got := repositoryAccess(context.Background(), identity, keys); got["member-org/app"] != "write" || len(ghCalls(t, log)) != 1 {
		t.Fatalf("failed refresh retried immediately or lost the answer: %v", got)
	}
	if stored, _ := readAccessCache(t); stored.Entries["member-org/app"].Permission != "write" {
		t.Fatalf("last answer not kept on disk: %+v", stored)
	}
	ageAccessEntry("member-org/app", accessStale+time.Second)
	if got := repositoryAccess(context.Background(), identity, keys); len(got) != 0 {
		t.Fatalf("answer older than %s still used: %v", accessStale, got)
	}
}

func TestRepositoryAccessCachesRefusals(t *testing.T) {
	resetAccessMemo(t)
	log := fakeGH(t, `{"data":{"r0":null,"r1":{"viewerPermission":"READ"}},"errors":[{"type":"FORBIDDEN","path":["r0"]}]}`, 1)
	keys := []string{"member-org/sso", "member-org/open"}
	got := repositoryAccess(context.Background(), memberIdentity(), keys)
	if got["member-org/sso"] != "unavailable" || got["member-org/open"] != "read" {
		t.Fatalf("access = %v", got)
	}
	repositoryAccess(context.Background(), memberIdentity(), keys)
	if len(ghCalls(t, log)) != 1 {
		t.Fatal("a refusal was retried like a failure")
	}
	if stored, _ := readAccessCache(t); stored.Entries["member-org/sso"].Permission != "unavailable" {
		t.Fatalf("refusal not cached: %+v", stored)
	}
}

func TestRepositoryAccessIgnoresTheDiskCacheForTokenOverrides(t *testing.T) {
	resetAccessMemo(t)
	log := fakeGH(t, `{"data":{"r0":{"viewerPermission":"WRITE"}}}`, 0)
	now := time.Now().UTC()
	writeAccessCache(t, accessCache{Version: accessVersion, Host: "github.com", Login: "developer", Entries: map[string]accessEntry{
		"member-org/app": {Permission: "read", ObservedAt: now, CheckedAt: now},
	}})
	before, err := os.ReadFile(accessCachePath())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GH_TOKEN", "test-token")
	got := repositoryAccess(context.Background(), memberIdentity(), []string{"member-org/app"})
	if got["member-org/app"] != "write" || len(ghCalls(t, log)) != 1 {
		t.Fatalf("token override read the disk cache: %v, %d calls", got, len(ghCalls(t, log)))
	}
	if after, err := os.ReadFile(accessCachePath()); err != nil || string(after) != string(before) {
		t.Fatalf("token override wrote the disk cache: %v", err)
	}
}

func TestAccountChangeInvalidatesRepositoryAccess(t *testing.T) {
	resetAccessMemo(t)
	log := fakeGH(t, `{"data":{"r0":{"viewerPermission":"WRITE"}}}`, 0)
	keys := []string{"member-org/app"}
	repositoryAccess(context.Background(), memberIdentity(), keys)
	(&IdentityProvider{}).Invalidate()
	repositoryAccess(context.Background(), memberIdentity(), keys)
	if calls := ghCalls(t, log); len(calls) != 2 {
		t.Fatalf("permissions survived an account change (memory or disk): %d calls", len(calls))
	}
}

func TestRepositoryAccessSharesOneDeadline(t *testing.T) {
	resetAccessMemo(t)
	previous := accessDeadline
	accessDeadline = 200 * time.Millisecond
	t.Cleanup(func() { accessDeadline = previous })
	fakeGHScript(t, "exec sleep 10")
	keys := make([]string, 9*accessBatch) // three waves of requests
	for i := range keys {
		keys[i] = fmt.Sprintf("member-org/repo-%d", i)
	}
	started := time.Now()
	if got := repositoryAccess(context.Background(), memberIdentity(), keys); len(got) != 0 {
		t.Fatalf("hung lookups produced %v", got)
	}
	if elapsed := time.Since(started); elapsed > 3*time.Second {
		t.Fatalf("hung lookups took %s", elapsed)
	}
}

func TestRefreshMarksPushableOrganizationRepositoryYours(t *testing.T) {
	resetAccessMemo(t)
	pushable := fixture(t)
	gitTest(t, pushable, "remote", "add", "origin", "https://github.com/member-org/app.git")
	repository := func(name, url string) string {
		path := filepath.Join(filepath.Dir(pushable), name)
		if err := os.Mkdir(path, 0755); err != nil {
			t.Fatal(err)
		}
		gitTest(t, path, "init", "-b", "main")
		gitTest(t, path, "remote", "add", "origin", url)
		return path
	}
	readOnly := repository("readonly", "https://github.com/member-org/api.git")
	stranger := repository("stranger", "https://github.com/stranger/tool.git")
	log := fakeGH(t, `{"data":{"r0":{"viewerPermission":"MAINTAIN"},"r1":{"viewerPermission":"READ"}}}`, 0)

	snapshot := Refresh(context.Background(), []string{pushable, readOnly, stranger}, nil, 2, memberIdentity(), nil)
	groups := map[string]Ownership{}
	for _, repo := range snapshot.Repositories {
		groups[filepath.Base(repo.Path)] = repo.Ownership
	}
	if got := groups[filepath.Base(pushable)]; got.Group != "owned" || got.Reason != "You can push to the primary remote" {
		t.Fatalf("pushable organization repository: %+v", got)
	}
	if got := groups["readonly"]; got.Group != "uncertain" {
		t.Fatalf("read-only organization repository: %+v", got)
	}
	if got := groups["stranger"]; got.Group != "other" {
		t.Fatalf("third-party repository: %+v", got)
	}
	calls := ghCalls(t, log)
	if len(calls) != 1 || !strings.Contains(calls[0], "n0=app") || !strings.Contains(calls[0], "n1=api") || strings.Contains(calls[0], "tool") {
		t.Fatalf("want one batched lookup of both organization repositories, got %q", calls)
	}
}

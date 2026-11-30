package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// Organization membership alone does not make a repository Yours: an
// organization can give every member read access to everything. Push access
// does. GitHub's write, maintain and admin permissions are what "a repository I
// work in" means to its developers, so the account's permission on the primary
// remote decides ownership for repositories in its organizations.
//
// Only repositories found on disk are looked up, and only when the primary
// remote is in one of the account's organizations (administered organizations
// are already Yours). One GraphQL request covers up to accessBatch
// repositories, and all of one scan's requests share accessDeadline. Answers
// are reused for accessTTL. When a lookup fails, the last answer keeps being
// used for up to accessStale, so a GitHub outage does not empty Yours, and the
// lookup is not retried for accessRetry. The cache holds the active account
// only, on disk unless a token environment variable overrides gh's own
// account, and an account change clears it.
const (
	accessTTL     = 15 * time.Minute
	accessRetry   = time.Minute
	accessStale   = 24 * time.Hour
	accessBatch   = 50
	accessLimit   = 4096
	accessVersion = 1
)

// accessDeadline bounds every permission request of one scan together, so a
// hung network delays a scan by seconds, not by seconds per batch.
var accessDeadline = 6 * time.Second

// GitHub owner and repository names. Anything else (a nested GitLab group, a
// local path) is not looked up.
var (
	githubOwner = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?$`)
	githubName  = regexp.MustCompile(`^[a-z0-9._-]+$`)
)

type accessEntry struct {
	// Permission is GitHub's lowercase permission (read, triage, write,
	// maintain, admin); "none" when GitHub reports no such repository for
	// this account or token; "unavailable" when GitHub declined to answer for
	// this repository (organization SSO or app restrictions, say); or "" when
	// no lookup has succeeded yet.
	Permission string    `json:"permission"`
	ObservedAt time.Time `json:"observed_at"` // when GitHub gave Permission
	CheckedAt  time.Time `json:"checked_at"`  // the latest attempt, successful or not
}

type accessCache struct {
	Version int                    `json:"version"`
	Host    string                 `json:"host"`
	Login   string                 `json:"login"`
	Entries map[string]accessEntry `json:"entries"`
}

var accessMemo struct {
	sync.Mutex
	cache  accessCache
	loaded bool
}

// invalidateRepositoryAccess forgets every cached permission, in memory and
// (on the next write) on disk. It runs when the gh account changes, since a
// new login or token scope can change every answer.
func invalidateRepositoryAccess() {
	accessMemo.Lock()
	defer accessMemo.Unlock()
	accessMemo.cache.Entries = map[string]accessEntry{}
	accessMemo.loaded = true
}

func canPush(permission string) bool {
	switch permission {
	case "write", "maintain", "admin":
		return true
	}
	return false
}

// primaryRemote is Git's first fetch URL for origin, or for the only remote.
func primaryRemote(config []ConfigEntry) string {
	remotes := map[string]string{}
	for _, entry := range config {
		if strings.HasPrefix(entry.Key, "remote.") && strings.HasSuffix(entry.Key, ".url") {
			name := strings.TrimSuffix(strings.TrimPrefix(entry.Key, "remote."), ".url")
			if _, exists := remotes[name]; !exists {
				// Git fetches from the first URL of a remote, even when later
				// config entries provide additional URLs for the same remote.
				remotes[name] = entry.Value
			}
		}
	}
	if origin, exists := remotes["origin"]; exists {
		return origin
	}
	if len(remotes) == 1 {
		for _, value := range remotes {
			return value
		}
	}
	return ""
}

// accessKey names the repository whose permission decides ownership, as
// "owner/name", or returns "" when no lookup applies.
func accessKey(repo Repository, identity Identity) string {
	if identity.Login == "" || identity.Host == "" {
		return ""
	}
	host, owner, name := remoteRepository(primaryRemote(repo.Config))
	if host != identity.Host || !githubOwner.MatchString(owner) || !githubName.MatchString(name) {
		return ""
	}
	if role := identity.Organizations[owner]; role == "" || role == "admin" {
		return ""
	}
	return owner + "/" + name
}

func githubTokenOverride() bool {
	for _, key := range []string{"GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN"} {
		if os.Getenv(key) != "" {
			return true
		}
	}
	return false
}

// repositoryAccess returns the account's permission for each requested
// "owner/name" key. Keys without a usable answer are left out.
func repositoryAccess(ctx context.Context, identity Identity, keys []string) map[string]string {
	result := map[string]string{}
	if identity.Login == "" || identity.Host == "" || len(keys) == 0 {
		return result
	}
	accessMemo.Lock()
	defer accessMemo.Unlock()
	cachePath := ""
	if cacheBase, _ := cacheRoot(); cacheBase != "" && !githubTokenOverride() {
		cachePath = filepath.Join(cacheBase, "perch", "access.json")
	}
	memo := &accessMemo.cache
	if memo.Host != identity.Host || !strings.EqualFold(memo.Login, identity.Login) {
		*memo = accessCache{Host: identity.Host, Login: identity.Login, Entries: map[string]accessEntry{}}
		accessMemo.loaded = false
	}
	if memo.Entries == nil {
		memo.Entries = map[string]accessEntry{}
	}
	if !accessMemo.loaded && cachePath != "" {
		accessMemo.loaded = true
		if data, err := readCacheFile(cachePath, 1<<20); err == nil {
			var cached accessCache
			if json.Unmarshal(data, &cached) == nil && cached.Version == accessVersion && cached.Host == memo.Host && strings.EqualFold(cached.Login, memo.Login) {
				for key, entry := range cached.Entries {
					if entry.Permission != "" {
						memo.Entries[key] = entry
					}
				}
			}
		}
	}
	now := time.Now().UTC()
	within := func(at time.Time, limit time.Duration) bool {
		age := now.Sub(at)
		return age >= 0 && age < limit
	}
	// usable is the answer to classify with: a fresh one, or while lookups
	// fail, the last one for up to accessStale.
	usable := func(entry accessEntry) string {
		if entry.Permission != "" && within(entry.ObservedAt, accessStale) {
			return entry.Permission
		}
		return ""
	}
	var missing []string
	seen := map[string]bool{}
	for _, key := range keys {
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		entry, ok := memo.Entries[key]
		if ok && ((entry.Permission != "" && within(entry.ObservedAt, accessTTL)) || within(entry.CheckedAt, accessRetry)) {
			if permission := usable(entry); permission != "" {
				result[key] = permission
			}
			continue
		}
		missing = append(missing, key)
	}
	if len(missing) == 0 {
		return result
	}
	lookupCtx, cancel := context.WithTimeout(ctx, accessDeadline)
	defer cancel()
	batches := (len(missing) + accessBatch - 1) / accessBatch
	answers := make([]map[string]string, batches)
	forEachParallel(batches, 4, func(i int) {
		batch := missing[i*accessBatch : min(len(missing), (i+1)*accessBatch)]
		answers[i], _ = lookupRepositoryAccess(lookupCtx, identity.Host, batch)
	})
	for i := range batches {
		for _, key := range missing[i*accessBatch : min(len(missing), (i+1)*accessBatch)] {
			entry := memo.Entries[key]
			entry.CheckedAt = now
			if permission := answers[i][key]; permission != "" {
				entry.Permission, entry.ObservedAt = permission, now
			}
			memo.Entries[key] = entry
			if permission := usable(entry); permission != "" {
				result[key] = permission
			}
		}
	}
	for key, entry := range memo.Entries {
		if usable(entry) == "" && !within(entry.CheckedAt, accessRetry) {
			delete(memo.Entries, key)
		}
	}
	if cachePath != "" {
		stored := accessCache{Version: accessVersion, Host: memo.Host, Login: memo.Login, Entries: map[string]accessEntry{}}
		var answered []string
		for key, entry := range memo.Entries {
			if entry.Permission != "" {
				answered = append(answered, key)
			}
		}
		// Keep the newest answers within the read limit.
		slices.SortFunc(answered, func(a, b string) int {
			return memo.Entries[b].ObservedAt.Compare(memo.Entries[a].ObservedAt)
		})
		for _, key := range answered[:min(len(answered), accessLimit)] {
			stored.Entries[key] = memo.Entries[key]
		}
		_ = writePrivateJSON(cachePath, stored)
	}
	return result
}

// lookupRepositoryAccess asks GitHub for the viewer's permission on each
// "owner/name" key in one GraphQL request. Names travel as variables, never
// as query text. gh exits nonzero when any alias fails (a missing repository,
// say) but still prints the others, so its output is read either way.
func lookupRepositoryAccess(ctx context.Context, host string, keys []string) (map[string]string, error) {
	var query strings.Builder
	query.WriteString("query(")
	args := []string{"api", "--hostname", host, "graphql"}
	for i, key := range keys {
		owner, name, _ := strings.Cut(key, "/")
		if i > 0 {
			query.WriteString(",")
		}
		fmt.Fprintf(&query, "$o%d:String!,$n%d:String!", i, i)
		args = append(args, "-f", fmt.Sprintf("o%d=%s", i, owner), "-f", fmt.Sprintf("n%d=%s", i, name))
	}
	query.WriteString("){")
	for i := range keys {
		fmt.Fprintf(&query, "r%d:repository(owner:$o%d,name:$n%d){viewerPermission} ", i, i, i)
	}
	query.WriteString("}")
	args = append(args, "-f", "query="+query.String())

	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "gh", args...)
	out := &boundedBuffer{limit: 1 << 20}
	cmd.Stdout = out
	cmd.WaitDelay = time.Second
	runErr := cmd.Run()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	var response struct {
		Data map[string]*struct {
			ViewerPermission string `json:"viewerPermission"`
		} `json:"data"`
		Errors []struct {
			Type string `json:"type"`
			Path []any  `json:"path"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(out.Bytes(), &response); err != nil || response.Data == nil {
		if runErr != nil {
			return nil, runErr
		}
		return nil, errors.New("GitHub returned no repository permissions")
	}
	// An error on one alias is about that repository: NOT_FOUND means this
	// account or token cannot see it; any other type (FORBIDDEN under SSO
	// enforcement, say) is GitHub declining to answer. Both are answers, cached
	// like a permission, rather than failures to retry every minute.
	refused := map[string]string{}
	for _, e := range response.Errors {
		if alias, ok := firstPathElement(e.Path); ok && e.Type != "" {
			if e.Type == "NOT_FOUND" {
				refused[alias] = "none"
			} else {
				refused[alias] = "unavailable"
			}
		}
	}
	result := map[string]string{}
	for i, key := range keys {
		alias := fmt.Sprintf("r%d", i)
		if repo := response.Data[alias]; repo != nil && repo.ViewerPermission != "" {
			result[key] = strings.ToLower(repo.ViewerPermission)
		} else if answer := refused[alias]; answer != "" {
			result[key] = answer
		}
	}
	return result, nil
}

func firstPathElement(path []any) (string, bool) {
	if len(path) != 1 {
		return "", false
	}
	alias, ok := path[0].(string)
	return alias, ok
}

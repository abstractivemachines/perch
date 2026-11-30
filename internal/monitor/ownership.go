package monitor

import (
	"context"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"time"
)

type Ownership struct {
	Group          string   `json:"group"`
	Reason         string   `json:"reason"`
	Evidence       []string `json:"evidence"`
	AuthorMatches  int      `json:"author_matches"`
	SampledCommits int      `json:"sampled_commits"`
}

func remoteNamespace(raw string) (host, owner string) {
	host, owner, _ = remoteRepository(raw)
	return host, owner
}

// remoteRepository splits a remote URL into its lowercase host, owner
// namespace and repository name (without a trailing .git).
func remoteRepository(raw string) (host, owner, name string) {
	if strings.HasPrefix(raw, "[value hidden]") {
		return "", "", ""
	}
	if !strings.Contains(raw, "://") {
		if at := strings.Index(raw, "@"); at >= 0 {
			raw = raw[at+1:]
		}
		if colon := strings.Index(raw, ":"); colon > 0 {
			raw = "ssh://" + raw[:colon] + "/" + raw[colon+1:]
		} else {
			return "", "", ""
		}
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return "", "", ""
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) < 2 {
		return "", "", ""
	}
	name = strings.ToLower(strings.TrimSuffix(parts[len(parts)-1], ".git"))
	return strings.ToLower(u.Hostname()), strings.ToLower(strings.Join(parts[:len(parts)-1], "/")), name
}

// AssessOwnership classifies a repository without a repository permission
// lookup; scans use assessOwnership with the permission they looked up.
func AssessOwnership(ctx context.Context, repo Repository, identity Identity) Ownership {
	return assessOwnership(ctx, repo, identity, "")
}

// assessOwnership classifies a repository. permission is the account's GitHub
// permission on the primary remote (see accessEntry), or "" when it was not
// looked up or GitHub gave no answer.
func assessOwnership(ctx context.Context, repo Repository, identity Identity, permission string) Ownership {
	result := Ownership{Group: "uncertain", Reason: "No verified ownership evidence", Evidence: []string{}}
	// "Yours" includes a local ownership inference when there is no configured
	// remote. Check Git's actual remote names (including URL-less definitions)
	// and filesystem ownership; a copied path or a missing config is not proof.
	// Only remote.<name>.<key> defines a remote. A two-part key such as a global
	// remote.pushDefault applies to every repository and defines none.
	hasRemoteDefinition := false
	for _, entry := range repo.Config {
		if strings.HasPrefix(entry.Key, "remote.") && strings.Count(entry.Key, ".") >= 2 {
			hasRemoteDefinition = true
			break
		}
	}
	if !hasRemoteDefinition && len(repo.Errors) == 0 {
		remotes, remoteErr := git(ctx, repo.Path, "remote")
		common, commonErr := git(ctx, repo.Path, "rev-parse", "--path-format=absolute", "--git-common-dir")
		if remoteErr == nil && commonErr == nil && strings.TrimSpace(string(remotes)) == "" {
			result.Evidence = append(result.Evidence, "No Git remotes configured")
			if ownedByCurrentUser(strings.TrimSuffix(string(common), "\n")) && ownedByCurrentUser(repo.Path) {
				result.Group, result.Reason = "owned", "Local ownership inferred from your filesystem account"
				result.Evidence = append(result.Evidence, "Checkout and shared Git metadata are owned by the current OS user")
				return result
			}
			result.Evidence = append(result.Evidence, "Filesystem ownership could not be attributed to the current OS user")
		}
	}
	otherOwnedRemote := false
	for _, entry := range repo.Config {
		if strings.HasPrefix(entry.Key, "remote.") && strings.HasSuffix(entry.Key, ".url") {
			host, owner := remoteNamespace(entry.Value)
			if host == identity.Host && identity.Login != "" && (strings.EqualFold(owner, identity.Login) || identity.Organizations[owner] == "admin") {
				otherOwnedRemote = true
			}
		}
	}
	primary := primaryRemote(repo.Config)
	host, owner := remoteNamespace(primary)
	if host != "" {
		result.Evidence = append(result.Evidence, "Primary remote namespace: "+host+"/"+owner)
	}
	if identity.Login != "" {
		result.Evidence = append(result.Evidence, "Verified GitHub account: "+identity.Host+"/"+identity.Login)
	}
	emails := append([]string{}, identity.Emails...)
	if data, err := git(ctx, repo.Path, "config", "--get", "user.email"); err == nil {
		email := strings.TrimSpace(string(data))
		if email != "" {
			emails = append(emails, email)
		}
	}
	if data, err := git(ctx, repo.Path, "log", "--all", "-100", "--format=%ae"); err == nil {
		for _, email := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			if email == "" {
				continue
			}
			result.SampledCommits++
			for _, own := range emails {
				if strings.EqualFold(email, own) {
					result.AuthorMatches++
					break
				}
			}
		}
	}
	if result.SampledCommits > 0 {
		result.Evidence = append(result.Evidence, fmt.Sprintf("Git/account email matches %d of %d sampled commits", result.AuthorMatches, result.SampledCommits))
	}
	if identity.Login != "" && strings.EqualFold(filepath.Base(filepath.Dir(repo.Path)), identity.Login) {
		result.Evidence = append(result.Evidence, "Checkout directory matches account namespace (supporting hint only)")
	}
	switch {
	case identity.Login == "":
		result.Reason = "Signed-in account not verified"
	case host == identity.Host && strings.EqualFold(owner, identity.Login):
		result.Group, result.Reason = "owned", "Primary remote belongs to your account"
	case host == identity.Host && identity.Organizations[owner] == "admin":
		result.Group, result.Reason = "owned", "You administer the primary remote's organization"
		result.Evidence = append(result.Evidence, "Verified organization role: admin")
	case host == identity.Host && identity.Organizations[owner] != "" && canPush(permission):
		result.Group, result.Reason = "owned", "You can push to the primary remote"
		result.Evidence = append(result.Evidence, "Verified organization role: "+identity.Organizations[owner], permissionEvidence(permission))
	case host == identity.Host && identity.Organizations[owner] != "":
		result.Reason = "Organization membership does not establish ownership"
		result.Evidence = append(result.Evidence, "Verified organization role: "+identity.Organizations[owner], permissionEvidence(permission))
		switch permission {
		case "", "unavailable":
		default:
			result.Reason = "Organization membership without push access does not establish ownership"
		}
	case result.AuthorMatches > 0:
		result.Reason = "Your authorship is present; ownership is unconfirmed"
	case otherOwnedRemote:
		result.Reason = "A remote belongs to you, but the primary remote does not establish ownership"
		result.Evidence = append(result.Evidence, "Account or administered-organization namespace found on another remote")
	case host == identity.Host && owner != "" && identity.OrganizationsKnown:
		result.Group, result.Reason = "other", "Primary remote is outside your account and organizations"
	case primary == "":
		result.Reason = "No unambiguous primary remote"
	default:
		result.Reason = "Remote ownership could not be verified"
	}
	return result
}

func permissionEvidence(permission string) string {
	switch permission {
	case "":
		return "Repository permission not verified"
	case "none":
		return "GitHub reports no access to this repository for this account or token"
	case "unavailable":
		return "GitHub declined to report this repository's permission (organization SSO or app restrictions, for example)"
	}
	return "GitHub repository permission: " + permission
}

func Refresh(ctx context.Context, paths, roots []string, workers int, identity Identity, progress Reporter) Snapshot {
	return RefreshWithOwnedRepositories(ctx, paths, roots, workers, identity, progress, nil)
}

// Manual ownership is a UI preference, kept separate from inferred evidence.
// It also opts the selected repository into live inspection if inference later
// changes to Other. The caller supplies an immutable set for this scan.
func RefreshWithOwnedRepositories(ctx context.Context, paths, roots []string, workers int, identity Identity, progress Reporter, owned map[string]bool) Snapshot {
	started := time.Now().UTC()
	discovered, warnings, warningPaths := discoverDetailed(ctx, roots, progress)
	all := append(append([]string{}, paths...), discovered...)
	snapshot := scanWithPolicy(ctx, all, workers, progress, ownershipPolicy(ctx, paths, identity, owned))
	snapshot.Warnings = warnings
	snapshot.discoveryWarnings = warningPaths
	snapshot.identityWarning = identity.Warning
	snapshot.identityInfo = identity
	snapshot.watchAccountConfig = identity.Host != ""
	if len(warnings) > 0 {
		snapshot.Complete = false
	}
	if identity.Warning != "" {
		snapshot.Warnings = append(snapshot.Warnings, identity.Warning)
	}
	snapshot.StartedAt, snapshot.ObservedAt = started, time.Now().UTC()
	return snapshot
}

func ownershipPolicy(ctx context.Context, paths []string, identity Identity, owned map[string]bool) *repositoryPolicy {
	explicit := map[string]bool{}
	for _, path := range paths {
		explicit[canonicalPath(path)] = true
	}
	var access map[string]string
	return &repositoryPolicy{
		// Batched permission lookups (accessBatch repositories per request)
		// for the scan's repositories that need one, before the parallel
		// classification reads the answers.
		prepare: func(repos []Repository) {
			keys := make([]string, 0, len(repos))
			for _, repo := range repos {
				keys = append(keys, accessKey(repo, identity))
			}
			access = repositoryAccess(ctx, identity, keys)
		},
		classify: func(repo *Repository) {
			repo.Ownership = assessOwnership(ctx, *repo, identity, access[accessKey(*repo, identity)])
			selected := explicit[canonicalPath(repo.Path)]
			for _, w := range repo.Worktrees {
				selected = selected || explicit[canonicalPath(w.Path)]
			}
			repo.InventoryOnly = repo.Ownership.Group == "other" && !selected && !owned[RepositoryID(*repo)]
		},
	}
}

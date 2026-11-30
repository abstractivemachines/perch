package monitor

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

type ConfigEntry struct {
	Scope    string `json:"scope"`
	Origin   string `json:"origin"`
	Key      string `json:"key"`
	Value    string `json:"value"`
	Redacted bool   `json:"redacted"`
}

var urlCredentials = regexp.MustCompile(`(https?://)[^/@\s]+@`)

func readConfig(ctx context.Context, path string) ([]ConfigEntry, error) {
	data, err := git(ctx, path, "config", "--null", "--show-origin", "--show-scope", "--list")
	if err != nil {
		return nil, err
	}
	parts := strings.Split(strings.TrimSuffix(string(data), "\x00"), "\x00")
	entries := []ConfigEntry{}
	if len(data) == 0 {
		return entries, nil
	}
	if len(parts)%3 != 0 {
		return nil, fmt.Errorf("invalid Git config records")
	}
	for i := 0; i < len(parts); i += 3 {
		key, value, _ := strings.Cut(parts[i+2], "\n")
		if parts[i] == "command" && (key == "core.fsmonitor" || key == "core.untrackedcache" || key == "color.ui") {
			continue
		}
		value, redacted := configValue(key, value)
		safeKey := urlCredentials.ReplaceAllString(key, "${1}[redacted]@")
		if safeKey != key {
			redacted = true
			key = safeKey
		}
		entries = append(entries, ConfigEntry{Scope: parts[i], Origin: parts[i+1], Key: key, Value: value, Redacted: redacted})
	}
	return entries, nil
}

func configValue(key, value string) (string, bool) {
	lower := strings.ToLower(key)
	// Default-deny values: credentials, aliases and arbitrary tool settings can
	// embed tokens. Their keys and origins remain visible.
	safe := false
	for _, exact := range []string{"core.repositoryformatversion", "core.filemode", "core.bare", "core.logallrefupdates", "core.ignorecase", "core.precomposeunicode", "core.autocrlf", "core.eol", "core.safecrlf", "core.worktree", "core.excludesfile", "core.hookspath", "core.untrackedcache", "extensions.worktreeconfig", "extensions.objectformat", "init.defaultbranch", "pull.rebase", "pull.ff", "push.default", "push.autosetupremote", "fetch.prune", "fetch.prunetags", "diff.algorithm", "diff.renames", "merge.conflictstyle", "include.path"} {
		if lower == exact {
			safe = true
			break
		}
	}
	if strings.HasPrefix(lower, "branch.") {
		for _, suffix := range []string{".remote", ".merge", ".rebase", ".pushremote"} {
			if strings.HasSuffix(lower, suffix) {
				safe = true
			}
		}
	}
	if strings.HasPrefix(lower, "includeif.") && strings.HasSuffix(lower, ".path") {
		safe = true
	}
	if strings.HasPrefix(lower, "remote.") {
		if strings.HasSuffix(lower, ".fetch") || strings.HasSuffix(lower, ".prune") {
			safe = true
		}
		if strings.HasSuffix(lower, ".url") || strings.HasSuffix(lower, ".pushurl") {
			u, err := url.Parse(value)
			if err == nil && u.Host != "" && (u.Scheme == "https" || u.Scheme == "http" || u.Scheme == "ssh" || u.Scheme == "git") {
				redacted := u.User != nil || u.RawQuery != "" || u.Fragment != ""
				u.User, u.RawQuery, u.Fragment = nil, "", ""
				return u.String(), redacted
			}
			if strings.HasPrefix(value, "git@") && !strings.ContainsAny(value, "\n\r ?#") {
				return value, false
			}
		}
	}
	if safe {
		return value, false
	}
	return "[value hidden]", true
}

// Package testenv makes package tests hermetic and portable. Only tests import it.
package testenv

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Main runs m in a sandbox and returns its exit code.
//
// t.TempDir lives under TMPDIR, which is a symlink on macOS (/var is
// /private/var). Branchwatch reports resolved paths, so fixtures start from a
// resolved TMPDIR. HOME, cache, state, Git and gh configuration default to an
// empty sandbox, so a test that forgets to isolate one cannot read or overwrite
// the developer's own files or account; tests still override them with Setenv.
// Git's repository-selection variables are cleared too: Git exports GIT_DIR to
// hooks, and fixture commands would otherwise write into that repository.
func Main(m *testing.M) int {
	if dir, err := filepath.EvalSymlinks(os.TempDir()); err == nil {
		os.Setenv("TMPDIR", dir)
	}
	sandbox, err := os.MkdirTemp("", "branchwatch-test-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer os.RemoveAll(sandbox)
	home := filepath.Join(sandbox, "home")
	if err := os.Mkdir(home, 0700); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	for key, value := range map[string]string{
		"HOME":                home,
		"XDG_CACHE_HOME":      filepath.Join(sandbox, "cache"),
		"XDG_STATE_HOME":      filepath.Join(sandbox, "state"),
		"XDG_CONFIG_HOME":     filepath.Join(sandbox, "config"),
		"GH_CONFIG_DIR":       filepath.Join(sandbox, "gh"),
		"GIT_CONFIG_GLOBAL":   filepath.Join(sandbox, "gitconfig"),
		"GIT_CONFIG_NOSYSTEM": "1",
	} {
		os.Setenv(key, value)
	}
	for _, key := range []string{"GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN", "GIT_CONFIG_SYSTEM",
		"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES",
		"GIT_PREFIX", "GIT_NAMESPACE", "GIT_CEILING_DIRECTORIES", "GIT_CONFIG_PARAMETERS", "GIT_CONFIG_COUNT"} {
		os.Unsetenv(key)
	}
	for _, entry := range os.Environ() {
		// GIT_CONFIG_COUNT's numbered GIT_CONFIG_KEY_n / GIT_CONFIG_VALUE_n pairs.
		if key, _, _ := strings.Cut(entry, "="); strings.HasPrefix(key, "GIT_CONFIG_KEY_") || strings.HasPrefix(key, "GIT_CONFIG_VALUE_") {
			os.Unsetenv(key)
		}
	}
	return m.Run()
}

package monitor

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDocumentedWorktreeKindsOutsideDiscoveryRoot(t *testing.T) {
	repo := fixture(t)
	linked := filepath.Join(t.TempDir(), ".worktrees", "task")
	gitTest(t, repo, "worktree", "add", "-b", "task", linked)
	// Starting from a linked checkout must still identify the main worktree;
	// discovery under the main checkout must enumerate links outside that root.
	for _, start := range []string{repo, linked} {
		s := ScanRoots(context.Background(), nil, []string{start}, 2)
		if !s.Complete || len(s.Repositories) != 1 {
			t.Fatalf("scan: %+v", s)
		}
		ws := s.Repositories[0].Worktrees
		if len(ws) != 2 || ws[0].Kind != "main" || ws[1].Kind != "linked" || ws[1].Path != linked {
			t.Fatalf("kinds: %+v", ws)
		}
	}
	bare := filepath.Join(t.TempDir(), "bare.git")
	gitTest(t, repo, "clone", "--bare", repo, bare)
	s := Scan(context.Background(), []string{bare}, 1)
	if len(s.Repositories) != 1 || len(s.Repositories[0].Worktrees) != 1 || s.Repositories[0].Worktrees[0].Kind != "bare" {
		t.Fatalf("bare: %+v", s)
	}
}

func TestFileStatsRenameBinaryAndSafeHelpers(t *testing.T) {
	repo := fixture(t)
	marker := filepath.Join(t.TempDir(), "helper-ran")
	gitTest(t, repo, "config", "diff.external", "touch "+marker)
	writeTest(t, filepath.Join(repo, "file.txt"), "replacement\ntwo\nthree\nextra\n")
	stats, err := FileStats(context.Background(), repo, false)
	if err != nil || stats["file.txt"].Added != 2 || stats["file.txt"].Deleted != 1 {
		t.Fatalf("stats=%v err=%v", stats, err)
	}
	gitTest(t, repo, "add", "file.txt")
	gitTest(t, repo, "commit", "-m", "changed contents")
	gitTest(t, repo, "mv", "file.txt", "new\tname.txt")
	stats, err = FileStats(context.Background(), repo, true)
	_, renamed := stats["new\tname.txt"]
	if err != nil || !renamed || len(stats) != 1 || stats["new\tname.txt"].Added != 0 {
		t.Fatalf("rename=%v err=%v", stats, err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("numstat ran external helper")
	}
	parsed, err := parseNumstat([]byte("-\t-\tbinary\x001\t2\t\x00old\nname\x00new\tname\x00"))
	if err != nil || !parsed["binary"].Binary || parsed["new\tname"].Deleted != 2 {
		t.Fatalf("binary/rename parse: %v %v", parsed, err)
	}
	for _, invalid := range []string{"bad\x00", "1\t2\t\x00old\x00", "NaN\t2\tname\x00"} {
		if _, err := parseNumstat([]byte(invalid)); err == nil {
			t.Fatalf("accepted %q", invalid)
		}
	}
	diff, err := FileDiff(context.Background(), repo, Change{Path: "new\tname.txt", Original: "file.txt", Kind: "rename"}, true)
	if err != nil || !strings.Contains(diff.Text, "rename to") {
		t.Fatalf("diff: %v %v", diff, err)
	}
}

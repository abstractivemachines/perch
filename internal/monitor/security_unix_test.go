//go:build unix

package monitor

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestObservationDisablesCleanAndProcessFiltersIncludingNestedSubmodules(t *testing.T) {
	for _, kind := range []string{"clean", "process"} {
		for _, nested := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/nested=%t", kind, nested), func(t *testing.T) {
				repo := fixture(t)
				writeTest(t, filepath.Join(repo, ".gitattributes"), "*.txt filter=MiXeD\n")
				gitTest(t, repo, "add", ".gitattributes")
				gitTest(t, repo, "commit", "-m", "attributes")
				observed, filtered := repo, repo
				if nested {
					middle := fixture(t)
					gitTest(t, middle, "-c", "protocol.file.allow=always", "submodule", "add", repo, "nested")
					gitTest(t, middle, "commit", "-am", "nested module")
					observed = fixture(t)
					gitTest(t, observed, "-c", "protocol.file.allow=always", "submodule", "add", middle, "module")
					gitTest(t, observed, "-c", "protocol.file.allow=always", "submodule", "update", "--init", "--recursive")
					gitTest(t, observed, "commit", "-am", "module")
					filtered = filepath.Join(observed, "module", "nested")
				}
				directory := t.TempDir()
				marker, helper := filepath.Join(directory, "executed"), filepath.Join(directory, "filter")
				body := "#!/bin/sh\ntouch '" + marker + "'\ncat\n"
				if kind == "process" {
					body = "#!/bin/sh\ntouch '" + marker + "'\nexit 1\n"
				}
				writeTest(t, helper, body)
				if err := os.Chmod(helper, 0700); err != nil {
					t.Fatal(err)
				}
				// Include indirection exercises effective configuration, while a
				// child-only definition checks discovery beyond the parent config.
				included := filepath.Join(directory, "included")
				writeTest(t, included, fmt.Sprintf("[filter \"MiXeD\"]\n%s = '%s'\nrequired = true\n", kind, helper))
				if !nested && kind == "process" {
					t.Setenv("GIT_CONFIG_GLOBAL", included)
				} else {
					gitTest(t, filtered, "config", "include.path", included)
				}
				writeTest(t, filepath.Join(filtered, "file.txt"), "ONE\nTWO\nTHREE\n")
				gitTest(t, observed, "config", "diff.submodule", "diff")
				status, err := git(context.Background(), observed, "status", "--porcelain=v2", "-z", "--ignore-submodules=none")
				if err != nil || len(status) == 0 {
					t.Fatalf("status failed or lost dirty file/submodule: %q %v", status, err)
				}
				change := Change{Path: "file.txt", Kind: "tracked"}
				if nested {
					change.Path = "module"
				}
				if _, err := FileDiff(context.Background(), observed, change, false); err != nil {
					t.Fatal(err)
				}
				if _, err := os.Stat(marker); !os.IsNotExist(err) {
					t.Fatalf("%s helper executed: %v", kind, err)
				}
			})
		}
	}
}

func TestObservationRejectsFilterNamesThatCannotBeOverridden(t *testing.T) {
	repo := fixture(t)
	writeTest(t, filepath.Join(repo, ".gitattributes"), "*.txt filter=foo=bar\n")
	gitTest(t, repo, "add", ".gitattributes")
	gitTest(t, repo, "commit", "-m", "attributes")
	marker := filepath.Join(t.TempDir(), "executed")
	gitTest(t, repo, "config", "filter.foo=bar.clean", "touch '"+marker+"'; cat")
	writeTest(t, filepath.Join(repo, "file.txt"), "ONE\nTWO\nTHREE\n")
	if _, err := git(context.Background(), repo, "status", "--porcelain=v2"); err == nil || !strings.Contains(err.Error(), "cannot be safely overridden") {
		t.Fatalf("unrepresentable filter name must fail closed: %v", err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("filter with equals in name executed")
	}
}

func TestSubmoduleSummaryDisablesNestedExternalAndTextconvHelpers(t *testing.T) {
	for _, kind := range []string{"external", "textconv"} {
		t.Run(kind, func(t *testing.T) {
			source, parent := fixture(t), fixture(t)
			gitTest(t, parent, "-c", "protocol.file.allow=always", "submodule", "add", source, "module")
			gitTest(t, parent, "commit", "-am", "module")
			module := filepath.Join(parent, "module")
			marker, helper := filepath.Join(t.TempDir(), "executed"), filepath.Join(t.TempDir(), "helper")
			writeTest(t, helper, "#!/bin/sh\ntouch '"+marker+"'\nexit 0\n")
			if err := os.Chmod(helper, 0700); err != nil {
				t.Fatal(err)
			}
			if kind == "external" {
				gitTest(t, module, "config", "diff.external", helper)
			} else {
				writeTest(t, filepath.Join(module, ".gitattributes"), "*.txt diff=probe\n")
				gitTest(t, module, "config", "diff.probe.textconv", helper)
			}
			gitTest(t, parent, "config", "diff.submodule", "diff")
			writeTest(t, filepath.Join(module, "file.txt"), "modified\n")
			diff, err := FileDiff(context.Background(), parent, Change{Path: "module", Kind: "tracked"}, false)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(marker); !os.IsNotExist(err) {
				t.Fatalf("nested %s helper executed", kind)
			}
			if !strings.Contains(diff.Text, "Subproject commit ") || !strings.Contains(diff.Text, "-dirty") {
				t.Fatalf("submodule dirty summary lost: %s", diff.Text)
			}
		})
	}
}

func TestObservationDisablesSignatureHelpers(t *testing.T) {
	repo := fixture(t)
	marker, helper := filepath.Join(t.TempDir(), "executed"), filepath.Join(t.TempDir(), "gpg")
	writeTest(t, helper, "#!/bin/sh\ntouch '"+marker+"'\nexit 1\n")
	if err := os.Chmod(helper, 0700); err != nil {
		t.Fatal(err)
	}
	tree, parent := gitTest(t, repo, "rev-parse", "HEAD^{tree}"), gitTest(t, repo, "rev-parse", "HEAD")
	commit := fmt.Sprintf("tree %s\nparent %s\nauthor Test <test@example.com> 1700000000 +0000\ncommitter Test <test@example.com> 1700000000 +0000\ngpgsig -----BEGIN PGP SIGNATURE-----\n dummy\n -----END PGP SIGNATURE-----\n\nfixture\n", tree, parent)
	cmd := exec.Command("git", "-C", repo, "hash-object", "-t", "commit", "-w", "--stdin")
	cmd.Stdin = strings.NewReader(commit)
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	gitTest(t, repo, "update-ref", "HEAD", strings.TrimSpace(string(out)))
	gitTest(t, repo, "config", "log.showSignature", "true")
	gitTest(t, repo, "config", "gpg.program", helper)
	if _, err := git(context.Background(), repo, "log", "--all", "-100", "--format=%ae"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("signature helper executed")
	}
}

func TestDiffDoesNotLazyFetchPromisedObjects(t *testing.T) {
	source := fixture(t)
	gitTest(t, source, "config", "uploadpack.allowFilter", "true")
	repo := filepath.Join(t.TempDir(), "partial")
	gitTest(t, source, "clone", "--filter=blob:none", "--no-checkout", "file://"+filepath.ToSlash(source), repo)
	gitTest(t, repo, "read-tree", "HEAD")
	writeTest(t, filepath.Join(repo, "file.txt"), "replacement\n")
	trace := filepath.Join(t.TempDir(), "trace")
	t.Setenv("GIT_TRACE", trace)
	_, err := FileDiff(context.Background(), repo, Change{Kind: "tracked", Path: "file.txt"}, false)
	if err == nil {
		t.Fatal("diff should report unavailable promised object")
	}
	data, readErr := os.ReadFile(trace)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if strings.Contains(string(data), "fetch origin") {
		t.Fatal("diff fetched missing objects")
	}
}

func TestPreviewRejectsFIFODescriptorAndCancellation(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "pipe")
	if err := syscall.Mkfifo(path, 0600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	// Directly opening a FIFO is the state reached when it replaces a regular
	// file between Lstat and open. This must complete without a writer.
	done := make(chan error, 1)
	go func() {
		file, err := openPreviewFile(root, "pipe")
		if file != nil {
			defer file.Close()
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("opened FIFO descriptor accepted as a regular file")
		}
	case <-time.After(time.Second):
		t.Fatal("opening replaced FIFO blocks")
	}
	if _, err := FileDiff(context.Background(), directory, Change{Path: "pipe", Kind: "untracked"}, false); err == nil {
		t.Fatal("FIFO preview accepted")
	}
	writeTest(t, filepath.Join(directory, "file"), "content\n")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := FileDiff(ctx, directory, Change{Path: "file", Kind: "untracked"}, false); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled preview: %v", err)
	}
	if err := os.Symlink("file", filepath.Join(directory, "link")); err != nil {
		t.Fatal(err)
	}
	diff, err := FileDiff(context.Background(), directory, Change{Path: "link", Kind: "untracked"}, false)
	if err != nil || strings.Contains(diff.Text, "content") || !strings.Contains(diff.Text, "+file") {
		t.Fatalf("symlink preview did not preserve link text: %+v %v", diff, err)
	}
}

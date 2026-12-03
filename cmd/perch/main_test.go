package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/abstractivemachines/perch/internal/monitor"
)

func TestVersionWithoutRepositoryAccess(t *testing.T) {
	// Version reporting must work without Git, gh, a repository, or a live context.
	t.Setenv("PATH", t.TempDir())
	cache := filepath.Join(t.TempDir(), "cache")
	state := filepath.Join(t.TempDir(), "state")
	t.Setenv("XDG_CACHE_HOME", cache)
	t.Setenv("XDG_STATE_HOME", state)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, args := range [][]string{
		{"--version"},
		{"-version"},
		{"status", "--version"},
		{"watch", "--version"},
		{"--version", "--repo", filepath.Join(t.TempDir(), "missing")},
	} {
		var out, errors bytes.Buffer
		if code := run(ctx, args, &out, &errors); code != 0 {
			t.Fatalf("args %v: exit %d, %s", args, code, errors.String())
		}
		if got, want := out.String(), "perch "+version+"\n"; got != want || errors.Len() != 0 {
			t.Fatalf("args %v: stdout %q, stderr %q; want %q and no stderr", args, got, errors.String(), want)
		}
	}
	for _, path := range []string{cache, state} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("version reporting touched %s: %v", path, err)
		}
	}
}

func TestVersionOutputFailure(t *testing.T) {
	reader, writer := io.Pipe()
	reader.Close()
	defer writer.Close()
	var errors bytes.Buffer
	if code := run(context.Background(), []string{"--version"}, writer, &errors); code != 1 {
		t.Fatalf("output failure exited %d, want 1", code)
	}
	if !strings.Contains(errors.String(), io.ErrClosedPipe.Error()) {
		t.Fatalf("missing output error: %q", errors.String())
	}
}

func TestInvalidArgumentsAndPartialJSON(t *testing.T) {
	for _, args := range [][]string{{"unknown"}, {""}, {"--workers", "0"}, {"--interval", "1ms"}, {"--interval", "-1s"}, {"status", "positional-path"}} {
		var out, errors bytes.Buffer
		if code := run(context.Background(), args, &out, &errors); code != 2 {
			t.Fatalf("args %v: exit %d, %s", args, code, errors.String())
		}
	}
	var out, errors bytes.Buffer
	if code := run(context.Background(), []string{"status", "--offline", "--json", "--repo", t.TempDir()}, &out, &errors); code != 1 {
		t.Fatalf("expected partial scan exit, got %d", code)
	}
	var snapshot monitor.Snapshot
	if err := json.Unmarshal(out.Bytes(), &snapshot); err != nil {
		t.Fatal(err)
	}
	if snapshot.Complete || snapshot.SchemaVersion != 1 || len(snapshot.Repositories[0].Errors) == 0 {
		t.Fatalf("invalid error snapshot: %+v", snapshot)
	}
}

func TestExplicitRootOverridesAutomaticSelection(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	parent := t.TempDir()
	selected := filepath.Join(parent, "selected")
	for _, path := range []string{selected, filepath.Join(parent, "other")} {
		if err := os.Mkdir(path, 0755); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command("git", "-C", path, "init", "-b", "main").CombinedOutput(); err != nil {
			t.Fatalf("init: %v %s", err, out)
		}
	}
	var out, errors bytes.Buffer
	if code := run(context.Background(), []string{"status", "--offline", "--json", "--root", selected}, &out, &errors); code != 0 {
		t.Fatalf("exit %d: %s %s", code, errors.String(), out.String())
	}
	var snapshot monitor.Snapshot
	if err := json.Unmarshal(out.Bytes(), &snapshot); err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Repositories) != 1 || snapshot.Repositories[0].Path != selected {
		t.Fatal("explicit root included a repository outside its boundary")
	}
}

func TestInterruptedStatusExitsPartial(t *testing.T) {
	repo := t.TempDir()
	if out, err := exec.Command("git", "-C", repo, "init", "-b", "main").CombinedOutput(); err != nil {
		t.Fatalf("init: %v %s", err, out)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var out, errors bytes.Buffer
	if code := run(ctx, []string{"status", "--offline", "--repo", repo}, &out, &errors); code != 1 {
		t.Fatalf("interrupted status exited %d", code)
	}
}

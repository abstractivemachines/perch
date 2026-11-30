//go:build unix

package monitor

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestInventoryAndIdentityCachesRejectFIFOsWithoutBlocking(t *testing.T) {
	repo := fixture(t)
	directory := t.TempDir()
	file, _, err := cacheFile(directory, []string{repo}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(file, 0600); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() { _, err := LoadInventory(directory, []string{repo}, nil); result <- err }()
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("FIFO inventory accepted")
		}
	case <-time.After(time.Second):
		t.Fatal("inventory FIFO blocked startup")
	}
	t.Setenv("XDG_CACHE_HOME", directory)
	t.Setenv("GH_HOST", "github.com")
	for _, key := range []string{"GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN"} {
		t.Setenv(key, "")
	}
	if err := os.Mkdir(filepath.Join(directory, "branchwatch"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(directory, "branchwatch", "identity.json"), 0600); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nif [ \"$1\" = config ]; then printf 'developer\\n'; exit 0; fi\ncase \"$*\" in\n*memberships*) printf '[]\\n';;\n*) printf '{\"login\":\"developer\",\"id\":42}\\n';;\nesac\n"
	if err := os.WriteFile(filepath.Join(directory, "gh"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", directory+string(os.PathListSeparator)+os.Getenv("PATH"))
	identity := make(chan Identity, 1)
	go func() { identity <- (&IdentityProvider{}).Get(context.Background()) }()
	select {
	case got := <-identity:
		if got.Login != "developer" {
			t.Fatalf("invalid cache prevented fallback: %+v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("identity FIFO blocked startup")
	}
}

func TestCacheReadersRejectOversizedDataAndSymlinks(t *testing.T) {
	directory := t.TempDir()
	file := filepath.Join(directory, "identity.json")
	writeTest(t, file, strings.Repeat(" ", (1<<20)+1))
	if data, err := readCacheFile(file, 1<<20); err == nil || data != nil {
		t.Fatal("oversized cache was returned")
	}
	link := filepath.Join(directory, "linked-cache")
	if err := os.Symlink(file, link); err != nil {
		t.Fatal(err)
	}
	if _, err := readCacheFile(link, 1<<20); err == nil {
		t.Fatal("cache symlink followed")
	}
	inventory, _, err := cacheFile(directory, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	writeTest(t, inventory, strings.Repeat(" ", (8<<20)+1))
	if _, err := LoadInventory(directory, nil, nil); err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("inventory size not bounded: %v", err)
	}
}

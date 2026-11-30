package ui

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/abstractivemachines/branchwatch/internal/monitor"
	"github.com/charmbracelet/x/ansi"
)

func TestFileTypeIconsRecognizeNamesBeforeExtensions(t *testing.T) {
	for _, tc := range []struct{ path, kind string }{
		{"src/main.go", "go"}, {"go.mod", "go"}, {"go.sum", "go"},
		{"Cargo.toml", "rust"}, {"Cargo.lock", "rust"}, {"settings.toml", "config"},
		{"App.tsx", "react"}, {"src/main.TS", "typescript"}, {"app.py", "python"},
		{"Dockerfile.dev", "docker"}, {"compose.yaml", "docker"}, {"settings.yaml", "yaml"},
		{".gitignore", "git"}, {".env.production", "env"}, {"Makefile", "make"},
		{"LICENSE.md", "license"}, {"README.md", "markdown"}, {"README", "markdown"},
		{"package.json", "npm"}, {"data.json", "json"}, {"archive.tar.gz", "archive"},
		{"image.svg", "image"}, {"unknown.xyz", "text"}, {"/missing/extensionless", "text"},
	} {
		if got := fileTypeIcon(tc.path); got != fileIcons[tc.kind] {
			t.Fatalf("%s got %+v, want %s", tc.path, got, tc.kind)
		}
	}
	for kind, icon := range fileIcons {
		if ansi.StringWidth(icon.glyph) != 1 || len([]rune(icon.glyph)) != 1 {
			t.Fatalf("file icon %s does not fit one cell", kind)
		}
	}
}

func TestFileIconsPreserveNamesSelectionAndWidth(t *testing.T) {
	m := testModel()
	m.snapshot.Repositories[0].Worktrees[0].Status.Changes = []monitor.Change{
		{Path: "new.go", Original: "old.rs", Index: "R", Worktree: "."},
		{Path: "README.md", Index: ".", Worktree: "M"},
		{Path: "dir/newfile.txt", Index: "?", Worktree: "?", Kind: "untracked"},
		{Path: "文件夹/源文件.go", Index: ".", Worktree: "M"},
		{Path: "unsafe\x1b]52;clipboard\a.go", Index: ".", Worktree: "M"},
	}
	m.statsPath, m.statsStaged = "/repo", false
	m.stats = map[string]monitor.FileStat{"new.go": {Added: 1234, Deleted: 5678}}
	changes := m.changes()
	for width := 18; width <= 80; width++ {
		entries := m.fileEntries(width)
		for _, entry := range entries {
			text := ansi.Strip(entry.text)
			if ansi.StringWidth(entry.text) > width || strings.ContainsAny(text, "\x1b\a") {
				t.Fatalf("unsafe or overflowing row at width %d: %q", width, entry.text)
			}
			if entry.group {
				if ansi.Cut(text, 4, 8) != "    " || ansi.Cut(text, 8, 9) != folderIcon {
					t.Fatalf("folder did not leave status columns blank and align with root files: %q", text)
				}
				continue
			}
			change := changes[entry.index]
			if ansi.Cut(text, 4, 7) != fileStatusGlyphs(change) {
				t.Fatalf("Git-status columns moved with file indentation: %q", text)
			}
			iconColumn := 8
			if filepath.Dir(change.Path) != "." {
				iconColumn += 2
				if ansi.Cut(text, 8, 10) != "  " {
					t.Fatalf("nested file did not indent only its icon and name: %q", text)
				}
			}
			if ansi.Cut(text, iconColumn, iconColumn+1) != fileTypeIcon(change.Path).glyph {
				t.Fatalf("file icon lost its hierarchy column: %q", text)
			}
			if strings.Contains(text, "newfile") && !strings.Contains(text, "newfile.txt") && width >= 20 {
				t.Fatalf("file type displaced a short filename: %q", text)
			}
			if entry.index == m.file {
				if _, body, ok := strings.Cut(entry.text, listSelected); !ok || strings.Count(body, reset) != 1 {
					t.Fatal("file-type color interrupted selected-row highlighting")
				}
			}
		}
	}
	wide := strings.Join(m.fileLines(20, 80), "\n")
	if !strings.Contains(ansi.Strip(wide), fileIcons["go"].glyph+" old.rs → new.go") || !strings.Contains(wide, fileIcons["go"].color) || !strings.Contains(wide, "+1234 −5678") {
		t.Fatal("rename, file-type color, or measured counts lost")
	}
}

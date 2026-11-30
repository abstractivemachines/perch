package ui

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/abstractivemachines/branchwatch/internal/monitor"
	"github.com/charmbracelet/x/ansi"
)

func TestSelectionMarkersAndStatusGlyphs(t *testing.T) {
	m := testModel()
	m.snapshot.Repositories[0].Worktrees[0].Status.Changes = []monitor.Change{{Path: "dir/new.txt", Index: "?", Worktree: "?", Kind: "untracked"}}
	files := strings.Join(m.fileLines(10, 40), "\n")
	if !strings.Contains(ansi.Strip(files), "▌   "+statusGlyph(".")+" "+statusGlyph("?")+"   "+fileTypeIcon("new.txt").glyph+" new.txt") || strings.Contains(files, "??") || strings.Contains(files, "›") || strings.Contains(files, "▾") {
		t.Fatalf("misleading file markers: %q", files)
	}
	navigation := strings.Join(m.worktreeLines(10), "\n")
	if !strings.Contains(ansi.Strip(navigation), "▌   − "+repoIcon) || !strings.Contains(navigation, "[main]") || strings.Contains(navigation, "▾") || strings.Contains(navigation, "›") {
		t.Fatalf("selection confused with disclosure: %q", navigation)
	}
	m = press(m, 'z')
	if !strings.Contains(ansi.Strip(strings.Join(m.worktreeLines(10), "\n")), "▌   + "+repoIcon) {
		t.Fatal("collapsed selection has no non-colour indicator")
	}
	m = press(m, '/')
	search := ansi.Strip(strings.Join(m.searchLines(), "\n"))
	if !strings.Contains(search, "▌ ") || strings.Contains(search, "›") {
		t.Fatal("search still uses arrow selection")
	}
	for _, test := range []struct {
		change monitor.Change
		want   string
	}{
		{monitor.Change{Index: ".", Worktree: "M"}, "\U000f0374 \U000f03eb"},
		{monitor.Change{Index: "A", Worktree: "."}, "\U000f0419 \U000f0374"},
		{monitor.Change{Index: "R", Worktree: "M"}, "\U000f1031 \U000f03eb"},
		{monitor.Change{Index: "D", Worktree: "D", Kind: "conflict"}, "\U000f002a  "},
		{monitor.Change{Index: "C", Worktree: "T"}, "\U000f018f \U000f04e1"},
		{monitor.Change{Index: ".", Worktree: "D"}, "\U000f0374 \U000f0377"},
	} {
		got := fileStatusGlyphs(test.change)
		if got != test.want || ansi.StringWidth(got) != 3 {
			t.Fatalf("status %+v = %q", test.change, got)
		}
	}
}

func TestUntrackedMetadataComesFromFileContents(t *testing.T) {
	for _, tc := range []struct{ text, want string }{
		{"Binary file formats explained\n", "+1"}, {"++counter;\n", "+1"}, {"", "+0"}, {"first\nsecond", "+2"}, {"\x00data", "binary"},
	} {
		t.Run(tc.want+tc.text[:min(3, len(tc.text))], func(t *testing.T) {
			root := t.TempDir()
			name := "new.txt"
			if err := os.WriteFile(filepath.Join(root, name), []byte(tc.text), 0600); err != nil {
				t.Fatal(err)
			}
			change := monitor.Change{Path: name, Kind: "untracked", Index: "?", Worktree: "?"}
			diff, err := monitor.FileDiff(context.Background(), root, change, false)
			if err != nil {
				t.Fatal(err)
			}
			m := testModel()
			m.snapshot.Repositories[0].Worktrees[0].Status.Changes = []monitor.Change{change}
			m.diff = diff
			if got := ansi.Strip(m.fileEntries(80)[0].text); !strings.HasSuffix(got, tc.want) {
				t.Fatalf("%q: got %q, want %q", tc.text, got, tc.want)
			}
		})
	}
}

func TestFractionalProgressAndBusyBarKeepCellWidth(t *testing.T) {
	for _, tc := range []struct {
		fraction float64
		want     string
	}{
		{0, "    "}, {1.0 / 32, "▏   "}, {3.0 / 32, "▍   "}, {.375, "█▌  "}, {31.0 / 32, "███▉"}, {1, "████"}, {2, "████"}, {-1, "    "}, {math.NaN(), "    "},
	} {
		got := progressBar(4, tc.fraction)
		if got != tc.want {
			t.Fatalf("progress %f: %q != %q", tc.fraction, got, tc.want)
		}
	}
	for width := 1; width <= 22; width++ {
		for frame := 0; frame < 150; frame++ {
			bar := busyBar(width, frame)
			if ansi.StringWidth(bar) != width || strings.Contains(bar, "%") {
				t.Fatalf("busy width %d frame %d: %q", width, frame, bar)
			}
		}
	}
	m := testModel()
	m.progress = monitor.Progress{Phase: "Reading worktrees", Completed: 1, Total: 32}
	line := ansi.Strip(m.progressLine())
	if !strings.Contains(line, "▋") || !strings.Contains(line, "1/32") {
		t.Fatalf("fractional progress not wired into view: %s", line)
	}
}

func TestInventoryOnlyViewDoesNotPromiseLiveFiles(t *testing.T) {
	m := testModel()
	m.snapshot.Repositories[0].InventoryOnly = true
	view := ansi.Strip(m.View().Content)
	if !strings.Contains(view, "inventory only") || !strings.Contains(view, "--repo") {
		t.Fatal("inventory-only policy is hidden")
	}
	if m.loadDiff(true) != nil || m.loadStats() != nil {
		t.Fatal("inventory-only selection started file reads")
	}
}

package monitor

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const previewLimit = 512 << 10

type Diff struct {
	Text       string
	Truncated  bool
	Binary     bool
	AddedLines int // Exact for a complete untracked preview; not inferred from patch text.
}

// FileDiff disables Git's external diff and text conversion commands.
func FileDiff(ctx context.Context, path string, change Change, staged bool) (Diff, error) {
	if err := ctx.Err(); err != nil {
		return Diff{}, err
	}
	if change.Kind == "untracked" {
		return untrackedDiffContext(ctx, path, change.Path)
	}
	// Inline submodule diffs launch child Git commands that do not inherit the
	// no-ext-diff/no-textconv flags. Keep gitlink previews as bounded summaries.
	args := []string{"diff", "--no-ext-diff", "--no-textconv", "--submodule=short", "--no-color", "--unified=12"}
	if change.Kind == "conflict" && !staged {
		args = append(args, "--base")
	}
	if staged {
		args = append(args, "--cached")
	}
	args = append(args, "--", change.Path)
	if change.Original != "" {
		args = append(args, change.Original)
	}
	// Keep one byte past the preview so trimDiff marks it truncated; a diff
	// larger than the buffered output limit is previewed instead of failing.
	data, _, err := gitPreview(ctx, path, previewLimit+1, args...)
	if err != nil {
		return Diff{}, err
	}
	return trimDiff(data), nil
}

func trimDiff(data []byte) Diff {
	truncated := len(data) > previewLimit
	if truncated {
		data = data[:previewLimit]
	}
	// Patch content lines start with a space, + or -, so this notice is Git's.
	// Detecting it once here keeps the file list from scanning every cached
	// preview on each frame.
	binary := bytes.HasPrefix(data, []byte("Binary files ")) || bytes.Contains(data, []byte("\nBinary files "))
	return Diff{Text: string(data), Truncated: truncated, Binary: binary}
}

func untrackedDiff(root, name string) (Diff, error) {
	return untrackedDiffContext(context.Background(), root, name)
}

func untrackedDiffContext(ctx context.Context, root, name string) (Diff, error) {
	if filepath.IsAbs(name) || name == ".." || strings.HasPrefix(filepath.Clean(name), ".."+string(filepath.Separator)) {
		return Diff{}, fmt.Errorf("path escapes worktree")
	}
	// os.Root prevents traversal through intermediate symlinks outside the worktree.
	r, err := os.OpenRoot(root)
	if err != nil {
		return Diff{}, err
	}
	defer r.Close()
	info, err := r.Lstat(name)
	if err != nil {
		return Diff{}, err
	}
	var data []byte
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := r.Readlink(name)
		if err != nil {
			return Diff{}, err
		}
		data = []byte(target)
	} else {
		if !info.Mode().IsRegular() {
			return Diff{}, fmt.Errorf("preview unavailable for non-regular file")
		}
		f, err := openPreviewFile(r, name)
		if err != nil {
			return Diff{}, err
		}
		defer f.Close()
		data, err = io.ReadAll(io.LimitReader(contextReader{ctx, f}, previewLimit+1))
		if err != nil {
			return Diff{}, err
		}
	}
	if err := ctx.Err(); err != nil {
		return Diff{}, err
	}
	truncated := len(data) > previewLimit
	if truncated {
		data = data[:previewLimit]
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return Diff{Text: "Binary file (new file)\n", Truncated: truncated, Binary: true}, nil
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if len(data) == 0 {
		return Diff{Text: "Empty new file\n"}, nil
	}
	var result strings.Builder
	fmt.Fprintf(&result, "--- /dev/null\n+++ b/%s\n@@ -0,0 +1,%d @@\n", name, len(lines))
	for _, line := range lines {
		fmt.Fprintf(&result, "+%s\n", line)
	}
	if data[len(data)-1] != '\n' && !truncated {
		result.WriteString("\\ No newline at end of file\n")
	}
	return Diff{Text: result.String(), Truncated: truncated, AddedLines: len(lines)}, nil
}

func openPreviewFile(root *os.Root, name string) (*os.File, error) {
	f, err := openPreviewDescriptor(root, name)
	if err != nil {
		return nil, err
	}
	// Validate the opened descriptor: the pathname can change after Lstat.
	info, err := f.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = fmt.Errorf("preview unavailable for non-regular file")
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

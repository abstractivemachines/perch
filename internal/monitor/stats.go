package monitor

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

type FileStat struct {
	Added, Deleted int
	Binary         bool
}

// FileStats reads one selected worktree, not every repository on each scan.
// The same helper restrictions as FileDiff apply. Untracked previews are counted
// separately, only when opened, to avoid reading an unbounded set of new files.
func FileStats(ctx context.Context, path string, staged bool) (map[string]FileStat, error) {
	args := []string{"diff", "--numstat", "-z", "--no-ext-diff", "--no-textconv", "--submodule=short", "--no-color"}
	if staged {
		args = append(args, "--cached")
	}
	args = append(args, "--")
	data, err := git(ctx, path, args...)
	if err != nil {
		return nil, err
	}
	return parseNumstat(data)
}

func parseNumstat(data []byte) (map[string]FileStat, error) {
	result := map[string]FileStat{}
	records := strings.Split(string(data), "\x00")
	for i := 0; i < len(records); i++ {
		if records[i] == "" {
			continue
		}
		parts := strings.SplitN(records[i], "\t", 3)
		if len(parts) != 3 {
			return nil, fmt.Errorf("invalid numstat record")
		}
		name := parts[2]
		if name == "" {
			if i+2 >= len(records) || records[i+1] == "" || records[i+2] == "" {
				return nil, fmt.Errorf("invalid numstat rename")
			}
			name = records[i+2]
			i += 2
		}
		stat := FileStat{Binary: parts[0] == "-" || parts[1] == "-"}
		if !stat.Binary {
			var err error
			stat.Added, err = strconv.Atoi(parts[0])
			if err != nil || stat.Added < 0 {
				return nil, fmt.Errorf("invalid added count")
			}
			stat.Deleted, err = strconv.Atoi(parts[1])
			if err != nil || stat.Deleted < 0 {
				return nil, fmt.Errorf("invalid deleted count")
			}
		}
		result[name] = stat
	}
	return result, nil
}

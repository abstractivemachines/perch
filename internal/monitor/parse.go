package monitor

import (
	"fmt"
	"strings"
)

func parseWorktrees(data []byte) ([]Worktree, error) {
	worktrees := []Worktree{}
	var current *Worktree
	for _, field := range strings.Split(string(data), "\x00") {
		if field == "" {
			current = nil
			continue
		}
		key, value, _ := strings.Cut(field, " ")
		if key == "worktree" {
			kind := "linked"
			if len(worktrees) == 0 {
				kind = "main"
			}
			worktrees = append(worktrees, Worktree{Path: value, Kind: kind})
			current = &worktrees[len(worktrees)-1]
			continue
		}
		if current == nil {
			return nil, fmt.Errorf("invalid worktree record: missing path")
		}
		switch key {
		case "HEAD":
			current.Head = value
		case "branch":
			current.Branch = strings.TrimPrefix(value, "refs/heads/")
		case "detached":
			current.Detached = true
		case "bare":
			current.Bare = true
			current.Kind = "bare"
		case "locked":
			current.Locked, current.LockReason = true, value
		case "prunable":
			current.Prunable, current.PruneReason = true, value
		}
	}
	return worktrees, nil
}

func parseStatus(data []byte) (*Status, error) {
	s := &Status{Changes: []Change{}}
	records := strings.Split(string(data), "\x00")
	for i := 0; i < len(records); i++ {
		record := records[i]
		if record == "" {
			continue
		}
		var c Change
		switch record[0] {
		case '?':
			if !strings.HasPrefix(record, "? ") {
				return nil, fmt.Errorf("invalid untracked status record")
			}
			c = Change{Path: record[2:], Index: "?", Worktree: "?", Kind: "untracked"}
			s.Untracked++
		case '1', '2', 'u':
			count := 9
			if record[0] == '2' {
				count = 10
			} else if record[0] == 'u' {
				count = 11
			}
			parts := strings.SplitN(record, " ", count)
			if len(parts) != count || len(parts[1]) != 2 {
				return nil, fmt.Errorf("invalid tracked status record")
			}
			c = Change{Path: parts[count-1], Index: parts[1][:1], Worktree: parts[1][1:], Kind: "tracked"}
			if record[0] == 'u' {
				c.Kind = "conflict"
				s.Conflicts++
			} else {
				if c.Index != "." {
					s.Staged++
				}
				if c.Worktree != "." {
					s.Unstaged++
				}
				// Submodule dirtiness may be represented in the sub field.
				if c.Worktree == "." && parts[2] != "N..." && parts[2] != "S..." {
					s.Unstaged++
				}
			}
			if record[0] == '2' {
				i++
				if i >= len(records) || records[i] == "" {
					return nil, fmt.Errorf("rename missing original path")
				}
				c.Original, c.Kind = records[i], "rename"
			}
		case '!':
			// A path matching an ignore pattern; a matched directory ends in "/".
			if strings.HasPrefix(record, "! ") && len(s.ignored) < ignoredLimit {
				s.ignored = append(s.ignored, record[2:])
			}
			continue
		case '#':
			// Git's "No commits yet": the branch has no commit to compare
			// against, so every file in the worktree is new.
			if record == "# branch.oid (initial)" {
				s.noCommits = true
			}
			continue
		default:
			return nil, fmt.Errorf("unsupported status record")
		}
		s.Changes = append(s.Changes, c)
	}
	return s, nil
}

func parseBranches(data []byte) ([]Branch, error) {
	branches := []Branch{}
	for _, line := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
		if line == "" {
			continue
		}
		p := strings.Split(line, "\x00")
		if len(p) != 6 {
			return nil, fmt.Errorf("invalid branch record")
		}
		branches = append(branches, Branch{Name: strings.TrimPrefix(p[0], "refs/heads/"), Ref: p[0], Head: p[1], Upstream: p[2], Tracking: p[3], CommittedAt: p[4], Subject: p[5]})
	}
	return branches, nil
}

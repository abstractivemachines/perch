//go:build !(darwin || dragonfly || freebsd || netbsd || openbsd)

package monitor

import "math"

// inotify and Windows use one handle per watched directory, which the
// 16,384-directory watch limit already bounds.
func watchDescriptorBudget() int { return math.MaxInt }

func watchDescriptorCost(string) int { return 1 }

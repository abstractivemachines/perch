//go:build unix

package monitor

import (
	"os"
	"syscall"
)

func ownedByCurrentUser(path string) bool {
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		return false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && os.Geteuid() >= 0 && uint64(stat.Uid) == uint64(os.Geteuid())
}

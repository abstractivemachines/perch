//go:build darwin || dragonfly || freebsd || netbsd || openbsd

package monitor

import (
	"os"
	"syscall"
)

// kqueue opens a descriptor for each watched directory and for every entry in
// it, files included, so the directory limit alone does not bound descriptors.
// Running out would also stop Git subprocesses, which need pipes, so watches
// may use half of the process limit (Go raises it to kern.maxfilesperproc).
func watchDescriptorBudget() int {
	var limit syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &limit); err != nil || limit.Cur <= 0 {
		return 1024
	}
	return int(min(uint64(limit.Cur)/2, 1<<20))
}

func watchDescriptorCost(directory string) int {
	f, err := os.Open(directory)
	if err != nil {
		return 1
	}
	defer f.Close()
	names, _ := f.Readdirnames(-1)
	return 1 + len(names)
}

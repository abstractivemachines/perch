//go:build darwin

package monitor

import (
	"io/fs"
	"syscall"
	"time"
)

// statusChanged returns a file's status-change time (ctime). Access-time
// updates leave it alone; permission changes, writes and truncation set it.
func statusChanged(info fs.FileInfo) time.Time {
	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		return time.Unix(stat.Ctimespec.Unix())
	}
	return time.Time{}
}

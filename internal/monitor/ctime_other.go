//go:build !darwin && !linux

package monitor

import (
	"io/fs"
	"time"
)

// statusChanged is unavailable here; callers fall back to mode, size and
// modification time.
func statusChanged(fs.FileInfo) time.Time { return time.Time{} }

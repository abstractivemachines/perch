//go:build unix

package monitor

import (
	"os"
	"syscall"
)

// A file can be replaced with a FIFO or symlink after the caller's Lstat.
// Open without waiting for a FIFO writer; the caller validates the descriptor.
func openPreviewDescriptor(root *os.Root, name string) (*os.File, error) {
	return root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
}

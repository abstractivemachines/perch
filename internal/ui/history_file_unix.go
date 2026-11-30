//go:build unix

package ui

import (
	"os"
	"syscall"
)

func openHistoryFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
}

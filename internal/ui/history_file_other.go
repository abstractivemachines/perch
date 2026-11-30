//go:build !unix

package ui

import (
	"fmt"
	"os"
)

func openHistoryFile(path string) (*os.File, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("saved activity must be a regular file")
	}
	return os.Open(path)
}

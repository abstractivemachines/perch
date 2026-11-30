//go:build !unix

package monitor

import "os"

func openPreviewDescriptor(root *os.Root, name string) (*os.File, error) {
	return root.Open(name)
}

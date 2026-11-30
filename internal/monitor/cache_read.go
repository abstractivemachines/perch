package monitor

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// A cache is optional. Refuse special files and cap bytes before decoding.
// openPreviewFile opens nonblocking on Unix and validates the descriptor, so
// replacing a pathname with a FIFO cannot stall startup between stat and open.
func readCacheFile(path string, limit int64) ([]byte, error) {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := openPreviewFile(root, filepath.Base(path))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("cache exceeds %d byte limit", limit)
	}
	return data, nil
}

package ui

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestNonRegularStateCannotBlockStartup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ui.json")
	if err := syscall.Mkfifo(path, 0600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := loadUIState(path); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("accepted a FIFO as saved state")
		}
	case <-time.After(time.Second):
		// Unblock the reader before failing, so regressions leave no goroutine.
		f, err := os.OpenFile(path, os.O_WRONLY|syscall.O_NONBLOCK, 0600)
		if err == nil {
			f.Close()
			<-done
		}
		t.Fatal("saved state blocked startup on a FIFO")
	}
}

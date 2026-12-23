//go:build unix

package textbound

import (
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// Opening a FIFO that has no writer blocks unless O_NONBLOCK is set, so the refusal of a
// non-regular file must not wait for one.
func TestOpenNoFollowRegularFIFO(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fifo")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		f, err := OpenNoFollowRegular(path)
		if err == nil {
			f.Close()
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Error("opened a FIFO as a regular file")
		}
	case <-time.After(5 * time.Second):
		t.Error("blocked on a FIFO")
		// Opening the write end releases the reader.
		if fd, err := syscall.Open(path, syscall.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
			_ = syscall.Close(fd)
		}
		<-done
	}
}

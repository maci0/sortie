//go:build unix

package textbound

import (
	"fmt"
	"os"
	"syscall"
)

// OpenNoFollowRegular opens path without following a final symlink and rejects
// non-regular files (O_NONBLOCK prevents FIFO hangs); callers stat the handle
// and enforce owner/mode policy.
func OpenNoFollowRegular(path string) (*os.File, error) {
	// path is the caller's configured credential path, not user input.
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		f.Close()
		return nil, fmt.Errorf("%s is not a regular file", DisplayPath(path))
	}
	return f, nil
}

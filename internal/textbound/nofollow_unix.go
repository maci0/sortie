//go:build unix

package textbound

import (
	"fmt"
	"os"
	"syscall"
)

// OpenNoFollowRegular opens path without following a final symlink and
// refuses a non-regular file, so a credential read (private key, deploy
// material) cannot follow a planted link in a shared/writable location to an
// attacker-chosen target. O_NONBLOCK, which regular files ignore, keeps the open
// of a FIFO from waiting for a writer. Callers stat the returned handle, so a later swap
// cannot redirect the read. Owner/mode policy stays with the caller (session
// files refuse wider than 0600; a private key may legitimately be 0644 and
// ssh only warns).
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

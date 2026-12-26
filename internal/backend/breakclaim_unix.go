//go:build unix

package backend

import (
	"os"
	"syscall"
)

// openBreakClaim opens the break claim file without following symlinks and takes an exclusive,
// non-blocking flock on it. Closing the file (process death included) drops the lock, so a crashed
// breaker cannot strand it.
func openBreakClaim(path string) (*os.File, bool) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, false
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, false
	}
	return f, true
}

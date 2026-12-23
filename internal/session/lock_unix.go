//go:build unix

package session

import (
	"errors"
	"os"
	"syscall"
)

// tryLockStore locks the store directory itself, so no lock file joins the records. The kernel
// drops the lock of a killed process.
func tryLockStore(dir string) (unlock func(), err error) {
	f, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EINTR) {
			return nil, errStoreBusy
		}
		return nil, err
	}
	return func() { f.Close() }, nil
}

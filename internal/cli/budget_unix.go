//go:build unix

package cli

import (
	"errors"
	"os"
	"syscall"
)

// Keep locking the directory to serialize with older releases.
func tryLockBudget(dir string) (func(), error) {
	f, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errOperationBusy
		}
		return nil, err
	}
	return func() { _ = f.Close() }, nil
}

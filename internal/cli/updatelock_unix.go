//go:build unix

package cli

import (
	"context"
	"errors"
	"os"
	"syscall"
	"time"

	"github.com/maci0/sortie/internal/retry"
)

// lockInstallDir takes an exclusive flock on dir, serializing concurrent self-updates of binaries
// in it. The kernel drops the lock if the process dies, so a crashed update never blocks the next.
func lockInstallDir(ctx context.Context, dir string) (unlock func(), err error) {
	f, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	// Polled: a blocking flock would ignore ctx, and with it Ctrl-C.
	delay := 20 * time.Millisecond
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EINTR) {
			err = retry.Sleep(ctx, delay)
			delay = min(delay*2, 200*time.Millisecond)
		}
		if err != nil {
			return nil, errors.Join(err, f.Close())
		}
	}
	// Closing the fd releases the flock; a read-only directory fd has nothing to flush.
	return func() { _ = f.Close() }, nil
}

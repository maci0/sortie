//go:build unix

package cli

import "os"

// Keep locking the directory to serialize with older releases.
func tryLockBudget(dir string) (func(), error) {
	f, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	return flockNonBlocking(f)
}

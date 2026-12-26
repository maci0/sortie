//go:build unix

package backend

import (
	"os"
	"syscall"
)

func openFileKey(f *os.File) (fileKey, error) {
	st, err := f.Stat()
	if err != nil {
		return fileKey{}, err
	}
	return lockFileKey(st), nil
}

// statFileKey inspects path without following a final symlink so a dangling
// symlink at a lock path can still be observed and broken when stale.
func statFileKey(path string) (fileKey, error) {
	st, err := os.Lstat(path)
	if err != nil {
		return fileKey{}, err
	}
	return lockFileKey(st), nil
}

func lockFileKey(st os.FileInfo) fileKey {
	var dev, ino uint64
	if sys, ok := st.Sys().(*syscall.Stat_t); ok {
		dev, ino = uint64(sys.Dev), uint64(sys.Ino)
	}
	return fileKey{dev: dev, ino: ino, mtime: st.ModTime(), size: st.Size()}
}

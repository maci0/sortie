//go:build !windows

package textbound

import "os"

func openSyncDir(dir string) (*os.File, error) { return os.Open(dir) }

// syncDirHandle fsyncs an open directory handle (POSIX).
func syncDirHandle(d *os.File) error {
	return d.Sync()
}

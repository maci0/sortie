//go:build windows

package textbound

import (
	"os"

	"golang.org/x/sys/windows"
)

// openSyncDir opens dir for writing, which FlushFileBuffers requires: through
// an os.Open handle it fails with "Access is denied", and with it every durable
// publish (session store, release cache, CLI logs, trust files).
func openSyncDir(dir string) (*os.File, error) {
	p, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: dir, Err: err}
	}
	h, err := windows.CreateFile(p, windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: dir, Err: err}
	}
	return os.NewFile(uintptr(h), dir), nil
}

// syncDirHandle flushes a directory opened by openSyncDir.
func syncDirHandle(d *os.File) error {
	return windows.FlushFileBuffers(windows.Handle(d.Fd()))
}

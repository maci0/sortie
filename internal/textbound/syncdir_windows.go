//go:build windows

package textbound

import (
	"os"

	"golang.org/x/sys/windows"
)

// syncDirHandle flushes a directory handle on Windows, where File.Sync on a
// directory fails (unsupported) and would break every durable publish
// (session store, release cache, CLI logs, trust files) on the windows/amd64
// build. FlushFileBuffers accepts the os.Open handle.
func syncDirHandle(d *os.File) error {
	return windows.FlushFileBuffers(windows.Handle(d.Fd()))
}

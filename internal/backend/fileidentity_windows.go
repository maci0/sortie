//go:build windows

package backend

import (
	"os"
	"syscall"
	"time"
)

// openFileKey reads (volume serial, file index, mtime, size) directly from f's
// handle via GetFileInformationByHandle. os.FileInfo.Sys on Windows returns
// *syscall.Win32FileAttributeData, which lacks file identity.
func openFileKey(f *os.File) (fileKey, error) {
	var info syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(syscall.Handle(f.Fd()), &info); err != nil {
		return fileKey{}, err
	}
	return byHandleFileKey(&info), nil
}

// statFileKey reads path's identity without following reparse points so a
// dangling symlink at a lock path can still be observed and broken when stale.
func statFileKey(path string) (fileKey, error) {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return fileKey{}, err
	}
	attrs := uint32(syscall.FILE_FLAG_BACKUP_SEMANTICS | syscall.FILE_FLAG_OPEN_REPARSE_POINT)
	share := uint32(syscall.FILE_SHARE_READ | syscall.FILE_SHARE_WRITE | syscall.FILE_SHARE_DELETE)
	h, err := syscall.CreateFile(p, 0, share, nil, syscall.OPEN_EXISTING, attrs, 0)
	if err != nil {
		return fileKey{}, err
	}
	defer syscall.CloseHandle(h)
	var info syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(h, &info); err != nil {
		return fileKey{}, err
	}
	return byHandleFileKey(&info), nil
}

func byHandleFileKey(info *syscall.ByHandleFileInformation) fileKey {
	return fileKey{
		dev:   uint64(info.VolumeSerialNumber),
		ino:   (uint64(info.FileIndexHigh) << 32) | uint64(info.FileIndexLow),
		mtime: time.Unix(0, info.LastWriteTime.Nanoseconds()),
		size:  (int64(info.FileSizeHigh) << 32) | int64(info.FileSizeLow),
	}
}

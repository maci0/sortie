package textbound

import (
	"os"
	"path/filepath"
)

// AtomicWriteOptions configures WriteFileAtomic. By default it writes a temp
// file beside path, fsyncs and closes it, and publishes it with os.Rename.
type AtomicWriteOptions struct {
	// Pattern is passed to os.CreateTemp; empty uses ".tmp-*".
	Pattern string
	// Perm, when non-zero, sets temp file permissions via Chmod before publish.
	Perm os.FileMode
	// DirPerm, when non-zero, creates missing parent directories via os.MkdirAll.
	DirPerm os.FileMode
	// SkipSyncFile skips fsyncing the temp file before closing and publishing.
	SkipSyncFile bool
	// SyncDir fsyncs the parent directory after publishing.
	SyncDir bool
	// Exclusive publishes via os.Link instead of os.Rename so an existing
	// target is never overwritten (returns an error wrapping os.ErrExist).
	Exclusive bool
}

// WriteFileAtomic writes data to a temporary file in path's directory and
// publishes it to path via os.Rename (or os.Link when opts.Exclusive is true).
// Any temporary file left after a failure (or after Exclusive links path) is removed.
func WriteFileAtomic(path string, data []byte, opts AtomicWriteOptions) error {
	dir := filepath.Dir(path)
	var created []string
	if opts.DirPerm != 0 {
		if opts.SyncDir {
			created = MissingDirs(dir)
		}
		if err := os.MkdirAll(dir, opts.DirPerm); err != nil {
			return err
		}
	}
	pattern := opts.Pattern
	if pattern == "" {
		pattern = ".tmp-*"
	}
	f, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return err
	}
	tmp := f.Name()
	removeTmp := true
	defer func() {
		if removeTmp {
			_ = os.Remove(tmp)
		}
	}()
	if opts.Perm != 0 {
		if err := f.Chmod(opts.Perm); err != nil {
			_ = f.Close()
			return err
		}
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if !opts.SkipSyncFile {
		if err := f.Sync(); err != nil {
			_ = f.Close()
			return err
		}
	}
	if err := f.Close(); err != nil {
		return err
	}
	if opts.Exclusive {
		if err := os.Link(tmp, path); err != nil {
			return err
		}
		_ = os.Remove(tmp)
		removeTmp = false
	} else {
		if err := os.Rename(tmp, path); err != nil {
			return err
		}
		removeTmp = false
	}
	if opts.SyncDir {
		if err := SyncDir(dir); err != nil {
			return err
		}
		for _, d := range created {
			if err := SyncDir(filepath.Dir(d)); err != nil {
				return err
			}
		}
	}
	return nil
}

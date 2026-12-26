//go:build windows

package textbound

import (
	"fmt"
	"os"
)

// OpenNoFollowRegular is the Windows counterpart: refuse a symlink
// (Lstat) and a non-regular file. No portable O_NOFOLLOW exists there;
// the Lstat check closes the planted-link path for the common case.
func OpenNoFollowRegular(path string) (*os.File, error) {
	li, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if li.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%s is a symlink", DisplayPath(path))
	}
	if !li.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", DisplayPath(path))
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		f.Close()
		return nil, fmt.Errorf("%s is not a regular file", DisplayPath(path))
	}
	if !os.SameFile(li, fi) {
		f.Close()
		return nil, fmt.Errorf("%s changed while opening", DisplayPath(path))
	}
	return f, nil
}

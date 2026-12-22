//go:build windows

package session

import (
	"os"

	"github.com/maci0/sortie/internal/textbound"
)

// openSessionFile is the Windows counterpart of the unix guard: the no-follow
// guard refuses a symlink (Lstat) and a non-regular file. Ownership and mode
// go unchecked: the stdlib has no portable uid/perm view of Windows ACLs, and
// save()'s 0700/0600 modes are not ACLs there.
func openSessionFile(path string) (*os.File, error) {
	return textbound.OpenNoFollowRegular(path)
}

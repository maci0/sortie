//go:build unix

package session

import (
	"fmt"
	"os"
	"syscall"

	"github.com/maci0/sortie/internal/textbound"
)

// openSessionFile opens path through the no-follow guard, then applies the
// store's owner/mode policy. Session files hold gauntlet args (possibly
// secrets) and steer dial, workdir and deploy-key deletion; save() writes
// 0600 into a 0700 dir, so anything wider or foreign is not this principal's
// record: ls/attach/rm must not act on a shape-valid file (well-formed addr,
// user, workdir, deploy-key id) planted by another local user. Load stats
// the open handle, so a swap after the check cannot widen it.
func openSessionFile(path string) (*os.File, error) {
	f, err := textbound.OpenNoFollowRegular(path)
	if err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	if fi.Mode().Perm()&0o077 != 0 {
		f.Close()
		return nil, fmt.Errorf("permissions %o are wider than 0600", fi.Mode().Perm())
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Geteuid() {
		f.Close()
		return nil, fmt.Errorf("owned by uid %d, not the current user", st.Uid)
	}
	return f, nil
}

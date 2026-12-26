//go:build unix

package backend

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A dangling symlink planted at target+".lock" makes O_CREATE|O_EXCL return
// EEXIST while os.Stat returns ENOENT. statFileKey uses Lstat so the stale
// symlink is observed and broken instead of deadlocking every future launch.
func TestTrustLockRecoversDanglingSymlink(t *testing.T) {
	oldTimeout, oldNow, oldSleep := lockTimeout, lockNow, lockSleep
	defer func() { lockTimeout, lockNow, lockSleep = oldTimeout, oldNow, oldSleep }()
	lockTimeout = time.Minute

	dir := t.TempDir()
	target := filepath.Join(dir, "settings.json")
	lockPath := target + ".lock"
	if err := os.Symlink(filepath.Join(dir, "missing-target"), lockPath); err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	lockNow = func() time.Time { return now }
	lockSleep = func(d time.Duration) { now = now.Add(d) }

	l, err := acquireTrustLock(t.Context(), target)
	if err != nil {
		t.Fatalf("acquireTrustLock over dangling symlink: %v", err)
	}
	defer l.release()
	fi, err := os.Lstat(lockPath)
	if err != nil || fi.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("lock after recovery = %v (err %v), want regular file", fi.Mode(), err)
	}
}

// openBreakClaim refuses symlinks via O_NOFOLLOW so a planted .break link
// cannot redirect lock creation to another file.
func TestOpenBreakClaimRefusesSymlink(t *testing.T) {
	dir := t.TempDir()
	victim := filepath.Join(dir, "victim")
	link := filepath.Join(dir, "settings.json.break")
	if err := os.Symlink(victim, link); err != nil {
		t.Fatal(err)
	}
	if f, ok := openBreakClaim(link); ok {
		_ = f.Close()
		t.Fatal("openBreakClaim followed symlink")
	}
	if _, err := os.Stat(victim); !os.IsNotExist(err) {
		t.Errorf("openBreakClaim created symlink target: %v", err)
	}
}

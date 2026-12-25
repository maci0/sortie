package backend

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/maci0/sortie/internal/textbound"
)

// trustLock serializes trust-file read-modify-write via an O_EXCL sidecar
// (target+".lock"), retrying up to lockTimeout and breaking a lock unchanged
// for staleAfter (safe because callers re-read inside the lock).
type trustLock struct {
	path string
	f    *os.File
	once sync.Once // prevents removing a successor's re-created lock
	key  fileKey   // identity+version at acquire (guards against recycled inodes)
}

// Test seams for shrinking timeouts or driving virtual time.
var (
	// lockTimeout must exceed staleAfter so crashed locks are broken before timeout;
	// live holders finish inside staleAfter via bound.
	lockTimeout = 45 * time.Second
	staleAfter  = 30 * time.Second
	lockNow     func() time.Time // monotonic clock; nil = time.Now
	lockSleep   func(time.Duration)
)

// lockMu guards lockNow/lockSleep; readers snapshot and invoke outside the lock.
var lockMu sync.Mutex

func lockNowTime() time.Time {
	lockMu.Lock()
	now := lockNow
	lockMu.Unlock()
	if now != nil {
		return now()
	}
	return time.Now()
}

func lockSleepFor(d time.Duration) {
	lockMu.Lock()
	sleep := lockSleep
	lockMu.Unlock()
	if sleep != nil {
		sleep(d)
		return
	}
	time.Sleep(d)
}

// SetLockClock wires now/sleep (nil = wall clock/time.Sleep). Sleep must
// advance Now or the acquire loop spins forever.
func SetLockClock(now func() time.Time, sleep func(ctx context.Context, d time.Duration) error) {
	lockMu.Lock()
	lockNow = now
	if sleep == nil {
		lockSleep = nil
		lockMu.Unlock()
		return
	}
	lockSleep = func(d time.Duration) {
		// The poll loop re-checks its ctx and deadline after every poll.
		_ = sleep(context.Background(), d)
	}
	lockMu.Unlock()
}

const (
	lockPoll    = 5 * time.Millisecond
	lockPollMax = 100 * time.Millisecond
)

// fileKey is the observed identity+version of a lock file: (dev,ino) is
// recycled by unlink+create, so mtime+size distinguish a successor reusing
// it. mtime is compared, never used as elapsed time.
type fileKey struct {
	dev, ino uint64
	mtime    time.Time
	size     int64
}

func (k fileKey) hasIdentity() bool { return k.dev != 0 || k.ino != 0 }

func lockFileKey(st os.FileInfo) fileKey {
	dev, ino := fileIdentity(st)
	return fileKey{dev: dev, ino: ino, mtime: st.ModTime(), size: st.Size()}
}

func acquireTrustLock(ctx context.Context, target string) (*trustLock, error) {
	lockPath := target + ".lock"
	disp := textbound.DisplayPath(lockPath)
	// Monotonic deadline (time.Now carries a monotonic reading): a
	// wall-clock step (NTP/manual) must not shorten or extend the wait.
	deadline := lockNowTime().Add(lockTimeout)
	poll := lockPoll
	var firstSeen time.Time
	var firstSeenKey fileKey
	for {
		f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			l := &trustLock{path: lockPath, f: f}
			if st, serr := f.Stat(); serr == nil {
				l.key = lockFileKey(st)
			}
			return l, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, fmt.Errorf("trust lock %s: %w", disp, textbound.RedactFSErr(err))
		}
		// Break only after one unchanged lock (full key; mtime is a version
		// token, never an age, to stay immune to wall-clock steps) persists
		// for staleAfter of monotonic time. Live holders finish inside bound.
		broken := false
		if fi, serr := os.Stat(lockPath); serr == nil {
			key := lockFileKey(fi)
			if firstSeen.IsZero() || firstSeenKey != key {
				firstSeen = lockNowTime()
				firstSeenKey = key
			} else if lockNowTime().Sub(firstSeen) > staleAfter {
				firstSeen = time.Time{}
				// Re-stat and unlink under the break claim so two waiters
				// cannot race and delete a successor's fresh lock.
				if release, ok := claimBreak(lockPath); ok {
					if st, serr := os.Stat(lockPath); serr == nil && lockFileKey(st) == key {
						_ = os.Remove(lockPath) // crashed holder; retry the create
						broken = true
					}
					release()
				}
			}
		}
		if broken {
			poll = lockPoll
			continue
		}
		if lockNowTime().After(deadline) {
			return nil, fmt.Errorf("trust lock %s: held by another launch for over %s", disp, lockTimeout)
		}
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("trust lock %s: %w", disp, err)
		}
		lockSleepFor(poll)
		poll = min(poll*2, lockPollMax)
	}
}

// claimBreak takes a kernel-released OS file lock beside lockPath so only one
// waiter unlinks a stale lock. The 0600 .break file is kept on disk so
// unlinking it cannot split waiters across two inodes.
func claimBreak(lockPath string) (release func(), ok bool) {
	claim := strings.TrimSuffix(lockPath, ".lock") + ".break"
	f, ok := openBreakClaim(claim)
	if !ok {
		return nil, false
	}
	return func() { _ = f.Close() }, true
}

// bound limits network work done under the lock to half of staleAfter: a waiter breaks a lock it
// has seen unchanged for staleAfter, so a holder still working past it runs beside a second holder.
func (l *trustLock) bound(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, staleAfter/2)
}

func (l *trustLock) release() {
	l.once.Do(func() {
		if l.f != nil {
			if err := l.f.Close(); err != nil {
				// A failed close can leave the fd open until exit; the
				// remove below still runs, but warn.
				fmt.Fprintf(os.Stderr, "warning: close trust lock %s: %s\n", textbound.DisplayPath(l.path), textbound.SingleLine(textbound.RedactFSErr(err).Error()))
			}
		}
		// Remove only our own lock file (full key: a successor can reuse our
		// inode): removing a successor's after a stale-break would let a
		// third racer in alongside it.
		if l.key.hasIdentity() {
			st, err := os.Stat(l.path)
			if err != nil {
				return
			}
			if lockFileKey(st) != l.key {
				return
			}
		}
		if err := os.Remove(l.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			// Best-effort (the next acquirer breaks a stale lock), but warn.
			fmt.Fprintf(os.Stderr, "warning: remove trust lock %s: %s\n", textbound.DisplayPath(l.path), textbound.SingleLine(textbound.RedactFSErr(err).Error()))
		}
	})
}

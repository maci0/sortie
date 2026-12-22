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

// trustLock serializes trust-file read-modify-write across concurrent
// launches (double-launched sortie). Without it both racers read "not
// trusted yet" and append/rename: grok gets duplicate TOML sections, agy
// settings lose one racer's entry (last rename wins).
//
// The lock is an O_EXCL file beside the target (target+".lock"), removed
// on release. Acquisition retries for up to lockTimeout; a lock observed
// unchanged for staleAfter is broken (its holder crashed, and the caller
// re-reads state inside the lock before writing, so breaking is safe).
type trustLock struct {
	path string
	f    *os.File
	// once makes release idempotent: once our file is gone, a second
	// release could not tell a successor's re-created lock from ours.
	once sync.Once
	// key (identity+version at acquire) tells this holder's file from a
	// successor's under the same path after a stale-break. Inode numbers
	// recycle after unlink, so mtime+size ride along (stable: the lock
	// file is never written after creation).
	key fileKey
}

// Test seams (like AddressTimeout): a test that must wait out lockTimeout
// shrinks it instead of burning real seconds (staleAfter stays far above
// the shrunk timeout, so a stale-break still cannot fire first).
var (
	// lockTimeout must exceed staleAfter, else acquire times out before a
	// crashed holder can be observed stale and it blocks every later
	// launch forever; a live holder releases inside staleAfter (bound).
	lockTimeout = 45 * time.Second
	staleAfter  = 30 * time.Second
	// lockNow is the monotonic clock for deadline/stale observation; nil
	// is time.Now. A simulator/test sets it to advance on virtual time;
	// it must be monotonic-consistent (Sub/Before only).
	lockNow func() time.Time
	// lockSleep waits lockPoll between tries; nil is time.Sleep. A
	// simulator sets it to step virtual time per poll.
	lockSleep func(time.Duration)
)

// lockMu guards lockNow/lockSleep: cli.dispatch rewires both per run
// (SetLockClock) while an acquire poll loop may read them (same shape as
// vm.DialSleep). Reads (lockNowTime/lockSleepFor) snapshot, then call
// outside the lock so a slow fake never stalls a rewire; tests assign the
// vars before any concurrent reader.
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

// SetLockClock mirrors cli.App.Now into lockNow and cli.App.Sleep into
// lockSleep; nil keeps the real clock/timer. acquireTrustLock runs on paths
// with no Env/App, so cli.dispatch calls this once per run (like
// SetRPCSleep/SetRPCNow). Sleep must advance the clock Now reads: a fixed
// Now that never advances spins the poll loop forever.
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

const lockPoll = 5 * time.Millisecond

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
		// Break only when one unchanged lock file (full key, so a
		// successor reusing the inode resets the window) has been observed
		// for staleAfter of monotonic time, with or without identity. mtime
		// is a version token, never an age: a wall-clock step or
		// future-dated mtime would make a crashed lock look fresh or break
		// a live one under its holder.
		// A live holder ends inside staleAfter: a file read-modify-write is
		// short, and network work under the lock runs under bound.
		broken := false
		if fi, serr := os.Stat(lockPath); serr == nil {
			key := lockFileKey(fi)
			if firstSeen.IsZero() || firstSeenKey != key {
				firstSeen = lockNowTime()
				firstSeenKey = key
			} else if lockNowTime().Sub(firstSeen) > staleAfter {
				firstSeen = time.Time{}
				// Remove only under the break claim, and re-stat under it:
				// two waiters that saw one stale key could otherwise both
				// stat it, and one's Remove could land after the other had
				// created its fresh lock, leaving two holders.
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
			continue
		}
		if lockNowTime().After(deadline) {
			return nil, fmt.Errorf("trust lock %s: held by another launch for over %s", disp, lockTimeout)
		}
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("trust lock %s: %w", disp, err)
		}
		lockSleepFor(lockPoll)
	}
}

// claimBreak takes the break claim beside lockPath, or reports false when
// another waiter holds it. Only the claim holder removes a stale lock, so
// two waiters cannot remove in turn and leave a successor's fresh lock gone.
// The claim is an OS file lock held until release: the kernel drops it if the
// breaker dies, so no stale claim has to be reclaimed by racing waiters.
// The claim file itself stays (empty, 0600): removing it while another waiter
// holds it open would let a third acquire a fresh inode alongside.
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

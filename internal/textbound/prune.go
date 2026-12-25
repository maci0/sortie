package textbound

import (
	"os"
	"path/filepath"
	"time"
)

// StaleTempMaxAge is the default age past which stranded temps are swept.
// Long-streaming ops (e.g. pull) pass a larger maxAge.
const StaleTempMaxAge = time.Hour

// PruneStaleTemps best-effort removes regular files directly in dir matching
// pattern with mtime older than maxAge (reclaiming crash/SIGKILL-stranded
// temps in shared dirs without touching dirs, symlinks, or live publishers).
// Call before creating a new temp so the caller's file is never swept.
func PruneStaleTemps(dir, pattern string, maxAge time.Duration) {
	PruneStaleTempsAt(dir, pattern, maxAge, time.Now())
}

// PruneStaleTempsAt is PruneStaleTemps at instant now (zero = wall clock).
func PruneStaleTempsAt(dir, pattern string, maxAge time.Duration, now time.Time) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	if now.IsZero() {
		now = time.Now()
	}
	cutoff := now.Add(-maxAge)
	for _, e := range ents {
		ok, err := filepath.Match(pattern, e.Name())
		if err != nil || !ok {
			continue
		}
		path := filepath.Join(dir, e.Name())
		// Lstat judges the entry itself, not a symlink target.
		fi, err := os.Lstat(path)
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		if fi.ModTime().Before(cutoff) {
			_ = os.Remove(path)
		}
	}
}

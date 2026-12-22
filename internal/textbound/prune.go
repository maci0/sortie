package textbound

import (
	"os"
	"path/filepath"
	"time"
)

// StaleTempMaxAge is the age past which a sweep removes a stranded pattern
// temp. It must exceed the longest operation holding such a temp; pull
// (bundle temp streams for up to pullTimeout) passes its own larger age.
// Every other publisher is a sub-second write+rename, so an hour outlasts
// any plausible repair window while bounding growth to one stranded temp
// per hour of crashes.
const StaleTempMaxAge = time.Hour

// PruneStaleTemps removes regular files directly inside dir whose names
// match pattern (a filepath.Match pattern for one package's os.CreateTemp
// names) and whose mtime is older than maxAge. It covers what a deferred
// os.Remove cannot: SIGKILL, power loss or a panic past the defer strands
// the temp, and stranded pull bundles (up to 2 GiB) or salvaged logs (up to
// 256 MiB) accumulate in a directory nothing revisits.
//
// The directories are shared (.git, the state store, $HOME/.grok), so only
// regular files directly in dir are unlinked (never directories or
// symlinks), and only past maxAge; a live publisher's temp is far younger.
// A hung publisher older than maxAge loses its temp and its publish fails
// loudly, the accepted trade for a bounded directory. Best-effort: a missing
// dir or failed remove (racing sweep, permissions) is ignored until the next
// sweep. Callers sweep before creating their own temp, so a sweep never
// removes the caller's live file.
func PruneStaleTemps(dir, pattern string, maxAge time.Duration) {
	PruneStaleTempsAt(dir, pattern, maxAge, time.Now())
}

// PruneStaleTempsAt is PruneStaleTemps at instant now, so callers with a
// simulator clock (cli.App.Now) replay the staleness decision exactly. A
// zero now means the wall clock.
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

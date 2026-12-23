package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/maci0/sortie/internal/github"
	"github.com/maci0/sortie/internal/textbound"
	"github.com/maci0/sortie/internal/version"
)

// update replaces the running binary with the latest release, verified against its checksums.txt.
func (a *App) update(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("update", flag.ContinueOnError)
	a.setUsage(fs, "sortie update [--check]", "Install the latest checksum-verified release. With --check, exit 3 if an update is available.\n\nExample: sortie update --check")
	checkOnly := fs.Bool("check", false, "only report whether a newer release exists")
	fs.BoolVar(checkOnly, "c", false, "short for --check")
	extra, help, err := a.parseMixed(fs, args)
	if help {
		return nil
	}
	if err != nil {
		return err
	}
	if len(extra) > 0 {
		return usageErrf("update takes no arguments")
	}
	// Windows has no release binary (README: compile-only). replaceFileAt refuses it
	// too, but only after the API check and a download. --check only reads the tag.
	if runtime.GOOS == "windows" && !*checkOnly {
		return errors.New("self-update is not supported on Windows; build sortie from source")
	}
	var self, cache string
	if !*checkOnly {
		if self, err = os.Executable(); err != nil {
			return err
		}
		if self, err = filepath.EvalSymlinks(self); err != nil {
			return err
		}
		if err := refuseSymlinkDst(self); err != nil {
			return err
		}
		if cache, err = cacheDir(); err != nil {
			return err
		}
	}
	// The token is optional (public releases download anonymously), but a token
	// error (broken gh, unreadable credential store) is not "no token": the
	// anonymous fallback is rate-limited, so warn with the cause.
	token, terr := github.TokenCtx(ctx)
	if terr != nil && ctx.Err() == nil && !a.json {
		fmt.Fprintf(a.Err, "warning: GitHub token unavailable (%s); checking for a release anonymously\n", textbound.SingleLine(textbound.RedactHome(terr.Error())))
	}
	gh := github.New(token).WithNow(a.Now).WithSleep(a.Sleep)
	rel, err := gh.LatestRelease(ctx, github.Self.Repo)
	if err != nil {
		return err
	}
	tag := rel.Tag
	if upToDate(tag, a.Version) {
		// Equal, or running ahead of the latest release: never downgrade.
		if a.json {
			return a.emit(updateResult{Current: a.Version, Latest: textbound.SingleLine(tag)})
		}
		fmt.Fprintf(a.Out, "sortie %s is up to date (latest release: %s)\n", textbound.SingleLine(a.Version), textbound.SingleLine(tag))
		return nil
	}
	if *checkOnly {
		// tag comes from the release API: SingleLine stops a hostile tag
		// forging a line or repainting the terminal.
		if a.json {
			if err := a.emit(updateResult{Current: a.Version, Latest: textbound.SingleLine(tag), UpdateAvailable: true}); err != nil {
				return err
			}
		} else {
			fmt.Fprintf(a.Out, "sortie %s is available (running %s); run sortie update\n", textbound.SingleLine(tag), textbound.SingleLine(a.Version))
		}
		return exitCode(exitUpdateAvailable)
	}
	path, tag, _, err := gh.FetchRelease(ctx, github.Self, cache, rel)
	if err != nil {
		return err
	}
	keptPrev, err := replaceFileAt(ctx, path, self, a.now())
	if err != nil {
		return fmt.Errorf("replace %s: %w", textbound.DisplayPath(self), err)
	}
	if a.json {
		res := updateResult{Current: a.Version, Latest: textbound.SingleLine(tag), UpdateAvailable: true, Changed: true}
		if keptPrev {
			res.Previous = optional(textbound.DisplayPath(self + ".prev"))
		}
		return a.emit(res)
	}
	if keptPrev {
		fmt.Fprintf(a.Out, "sortie updated %s -> %s (%s); previous binary kept at %s\n", textbound.SingleLine(a.Version), textbound.SingleLine(tag), textbound.DisplayPath(self), textbound.DisplayPath(self+".prev"))
	} else {
		fmt.Fprintf(a.Out, "sortie updated %s -> %s (%s); no previous binary kept (could not preserve %s)\n", textbound.SingleLine(a.Version), textbound.SingleLine(tag), textbound.DisplayPath(self), textbound.DisplayPath(self+".prev"))
	}
	return nil
}

// sameFileBytes reports whether a and b have equal SHA-256 hashes. Any error
// (missing, unreadable) reads as not-same, so the caller takes the normal install
// path, which surfaces its own error.
func sameFileBytes(a, b string) bool {
	ha, err := github.FileSHA256(a)
	if err != nil {
		return false
	}
	hb, err := github.FileSHA256(b)
	return err == nil && ha == hb
}

// refuseSymlinkDst refuses when dst or dst+".prev" is a symlink: in a user-writable
// install dir a planted link must not steer the .prev hardlink (os.Link follows a
// symlinked dst to its target inode, aliasing the victim as the rollback copy) or
// the same-bytes probe. update passes an EvalSymlinks-resolved dst; one that became
// a link since (or another caller's dst) is refused, not followed. Symlinked
// directory components are the operator's install layout and stay allowed.
func refuseSymlinkDst(dst string) error {
	for _, p := range []string{dst, dst + ".prev"} {
		li, err := os.Lstat(p)
		if err == nil && li.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%s is a symlink; refusing self-update through it (replace the link with the real binary)", textbound.DisplayPath(p))
		} else if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// replaceFileAt copies src next to dst and renames it over dst, so dst is never half-written.
// The replaced binary is kept at dst+".prev" for local rollback; the bool reports whether that
// copy exists, so the caller never promises a missing .prev. Windows cannot rename over a running
// (locked) executable and has no directory Sync, so it is refused before dst is touched; update
// assumes a POSIX host (README). A zero now means the wall clock (PruneStaleTempsAt).
func replaceFileAt(ctx context.Context, src, dst string, now time.Time) (bool, error) {
	if runtime.GOOS == "windows" {
		return false, errors.New("self-update is not supported on Windows; build sortie from source")
	}
	// Serialize with any other update of this install dir: interleaved, the second would link dst
	// after the first replaced it, so .prev would hold the new release instead of the old one.
	unlock, err := lockInstallDir(ctx, filepath.Dir(dst))
	if err != nil {
		return false, fmt.Errorf("lock %s for update: %w", textbound.DisplayPath(filepath.Dir(dst)), textbound.RedactFSErr(err))
	}
	defer unlock()
	if err := refuseSymlinkDst(dst); err != nil {
		return false, err
	}
	in, err := os.Open(src)
	if err != nil {
		return false, err
	}
	defer in.Close()
	// Sweep temps (each a whole release binary) a killed update never removed.
	textbound.PruneStaleTempsAt(filepath.Dir(dst), ".sortie-update-*", textbound.StaleTempMaxAge, now)
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".sortie-update-*")
	if err != nil {
		return false, err
	}
	defer os.Remove(tmp.Name()) // no-op after the rename
	if _, err := io.Copy(tmp, in); err != nil {
		cerr := tmp.Close()
		return false, errors.Join(err, cerr)
	}
	if err := tmp.Chmod(0o755); err != nil {
		cerr := tmp.Close()
		return false, errors.Join(err, cerr)
	}
	// Flush before the rename and fsync the directory after it, or a power loss can
	// leave a truncated or absent binary. dst changes only once the bytes are durable.
	if err := tmp.Sync(); err != nil {
		cerr := tmp.Close()
		return false, errors.Join(err, cerr)
	}
	if err := tmp.Close(); err != nil {
		return false, err
	}
	// Keep the replaced binary as dst+".prev" (one generation): a bad release rolls
	// back by renaming it, with no re-download and no window where dst is absent or
	// half-written. The hard link and a directory fsync precede the rename, so a
	// crash cannot leave the new dst with .prev absent or stale. A link failure fails
	// closed (dst intact); cross-device is impossible (same dir). A stale .prev is
	// removed first, unless dst already holds src's bytes: rerunning a converged
	// update would overwrite .prev (the pre-update copy) with the new binary, so it
	// returns with dst and .prev untouched and the deferred Remove discards the temp.
	if sameFileBytes(dst, tmp.Name()) {
		if _, err := os.Stat(dst + ".prev"); err == nil {
			return true, nil
		}
		return false, nil
	}
	// A Remove failure other than "already gone" fails before the rename (dst
	// intact): the stale, older .prev would read as this update's rollback.
	if err := os.Remove(dst + ".prev"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if err := os.Link(dst, dst+".prev"); err != nil {
		return false, fmt.Errorf("keep previous binary %s: %w", textbound.DisplayPath(dst+".prev"), textbound.RedactFSErr(err))
	}
	if err := textbound.SyncDir(filepath.Dir(dst)); err != nil {
		return true, fmt.Errorf("sync dir %s: %w", textbound.DisplayPath(filepath.Dir(dst)), textbound.RedactFSErr(err))
	}
	if err := os.Rename(tmp.Name(), dst); err != nil {
		return true, err
	}
	if err := textbound.SyncDir(filepath.Dir(dst)); err != nil {
		return true, fmt.Errorf("sync dir %s: %w", textbound.DisplayPath(filepath.Dir(dst)), textbound.RedactFSErr(err))
	}
	return true, nil
}

// upToDate reports whether tag offers a build of vers nothing newer. A suffix counts as in semver:
// 0.32.1-0.DATE-COMMIT, which go install ...@main embeds, is above 0.32.0 and below 0.32.1.
func upToDate(tag, vers string) bool {
	core := vers
	if i := strings.IndexAny(vers, "-+"); i >= 0 {
		core = vers[:i]
	}
	return tag == "v"+strings.TrimPrefix(vers, "v") || version.CompareTags(tag, vers) == 0 || olderThree(tag, core)
}

// olderThree reports whether tag is strictly older than vers, both a.b.c, so a build
// ahead of the latest release is never downgraded. A side that is unparseable or not
// three components (dev build, odd tag) is never older: update falls back to its
// inequality check. Three components is the self-update contract; version.Parse is
// variable-length.
func olderThree(tag, vers string) bool {
	pa, _ := version.Parse(tag)
	pb, _ := version.Parse(vers)
	if len(pa) != 3 || len(pb) != 3 { // an unparseable tag has no components
		return false
	}
	return version.Compare(pa, pb) == -1
}

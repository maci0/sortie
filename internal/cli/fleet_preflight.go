package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/maci0/sortie/internal/backend"
	"github.com/maci0/sortie/internal/textbound"
	"github.com/maci0/sortie/internal/vm"
)

func (a *App) preflightFleet(ctx context.Context, jobs []job, dry bool) error {
	names := map[string]bool{}
	if !dry {
		all, err := a.Store.List()
		if err != nil {
			// SaveNew ignores the name of a record it cannot read. A launch only needs a usable store.
			if _, dirErr := os.ReadDir(a.Store.Dir); dirErr != nil {
				return err
			}
			a.writeErrLocked(unreadable(err) + "\n")
		}
		for _, s := range all {
			names[s.Name] = true
			for _, j := range jobs {
				if j.reconcile && composeMember(j, s) {
					names[j.run.name] = true
				}
			}
		}
	}

	var downloads []string
	sshUploads := map[backend.Backend][]string{}
	for i, j := range jobs {
		f := j.run
		target := fleetTarget(j, i) + ": "
		if j.single {
			target = ""
		}
		if f.name != "" && names[f.name] {
			return usageErrf("%sduplicate or occupied session name", target)
		}
		names[f.name] = true
		if err := checkExperimentalBackend(f.backend); err != nil {
			return usageErrf("%s%s", target, err)
		}
		b, err := backend.New(f.backend, f.options())
		if err != nil {
			return usageErrf("%s%s", target, err)
		}
		if err := validateFleetConfig(f, b.Cloud(), dry); err != nil {
			return fmt.Errorf("%s%w", target, err)
		}
		var uploads []string
		if f.backend == "ssh" {
			uploads = sshUploads[b]
		}
		others := len(uploads)
		for _, t := range f.uploads {
			p, err := fleetRemotePath(t.remote)
			if err != nil {
				return fmt.Errorf("%supload: %w", target, err)
			}
			for k, prev := range uploads {
				// A launch uploads in order, so a later path can be inside an earlier one of its own.
				if p == prev || strings.HasPrefix(prev, p+"/") || k < others && strings.HasPrefix(p, prev+"/") {
					return usageErrf("%soverlapping upload destinations", target)
				}
			}
			uploads = append(uploads, p)
			if err = pack(ctx, nil, t.local, true); err != nil {
				return fmt.Errorf("%s%w", target, uploadErr(t, err))
			}
		}
		if f.backend == "ssh" {
			sshUploads[b] = uploads
		}
		if downloads, err = downloadPaths(j.downloads, downloads, target, false); err != nil {
			return err
		}
	}
	return ctx.Err()
}

// checkFleetArgs applies checkProfileArgs to jobs about to launch or to be saved. Running services keep
// working with arguments a newer sortie refuses.
func checkFleetArgs(jobs []job) error {
	for i, j := range jobs {
		if err := checkProfileArgs(j.run.profile, j.run.gauntlet, false); err != nil {
			return fmt.Errorf("%s: %w", fleetTarget(j, i), err)
		}
	}
	return nil
}

// downloadPaths adds the canonical absolute destinations of downloads to paths and refuses overlaps.
// Symlinks in existing ancestors are resolved so aliases to the same destination are caught before
// launch. Downloads that run in order may nest: a directory copied first can take a later one inside
// it. target prefixes errors.
func downloadPaths(downloads []transfer, paths []string, target string, ordered bool) ([]string, error) {
	for _, t := range downloads {
		if _, err := fleetRemotePath(t.remote); err != nil {
			return nil, fmt.Errorf("%sdownload: %w", target, err)
		}
		p, err := canonicalDownloadPath(t.local)
		if err != nil {
			return nil, fmt.Errorf("%s%w", target, err)
		}
		for _, prev := range paths {
			if within(p, prev) || !ordered && within(prev, p) {
				return nil, usageErrf("%soverlapping download destinations", target)
			}
		}
		paths = append(paths, p)
	}
	return paths, nil
}

// canonicalDownloadPath resolves symlinks in existing ancestor directories of p without following p
// itself, so paths reaching the same destination through a symlink compare equal before launch.
func canonicalDownloadPath(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	dir, base := filepath.Dir(abs), filepath.Base(abs)
	if dir == abs {
		return abs, nil
	}
	var tail []string
	cur := dir
	for {
		resolved, err := filepath.EvalSymlinks(cur)
		if err == nil {
			parts := make([]string, 0, len(tail)+2)
			parts = append(parts, resolved)
			for _, t := range slices.Backward(tail) {
				parts = append(parts, t)
			}
			parts = append(parts, base)
			return filepath.Join(parts...), nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("download: %s: %w", textbound.DisplayPath(abs), textbound.RedactFSErr(err))
		}
		if _, lerr := os.Lstat(cur); lerr == nil {
			return "", fmt.Errorf("download: %s: %w", textbound.DisplayPath(abs), textbound.RedactFSErr(err))
		} else if !errors.Is(lerr, os.ErrNotExist) {
			return "", fmt.Errorf("download: %s: %w", textbound.DisplayPath(abs), textbound.RedactFSErr(lerr))
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return abs, nil
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}

// checkDownloads refuses destinations copyPath would refuse after the workload: it replaces nothing,
// not even an empty directory.
func checkDownloads(downloads []transfer) error {
	paths, err := downloadPaths(downloads, nil, "", true)
	if err != nil {
		return err
	}
	for _, p := range paths {
		if _, err := os.Lstat(p); err == nil {
			return fmt.Errorf("download: %s already exists; the destination must be new", textbound.DisplayPath(p))
		} else if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("download: %s: %w", textbound.DisplayPath(p), textbound.RedactFSErr(err))
		}
	}
	return nil
}

func fleetRemotePath(p string) (string, error) {
	if !validSyncPath(p) {
		return "", usageErrf("specify a remote file or subdirectory")
	}
	p = path.Clean(p)
	// Login-relative and ~/ paths share an upload destination.
	return strings.TrimPrefix(p, "~/"), nil
}

func within(base, target string) bool {
	rel, err := filepath.Rel(base, target)
	return err == nil && filepath.IsLocal(rel)
}

func validateFleetConfig(f runFlags, cloud, dry bool) error {
	if err := vm.KeyPathErr(); err != nil {
		return err
	}
	if !cloud {
		if err := vm.AgentSockErr(); err != nil {
			return err
		}
	}
	l := launch{flags: f}
	if f.profile == "" {
		if err := l.readEnvFile(); err != nil {
			return err
		}
		if _, err := cacheDir(); err != nil {
			return err
		}
	} else if err := l.readProfile(); err != nil {
		return err
	}
	if !dry {
		var binaries []string
		switch f.backend {
		case "agy":
			binaries = []string{"agy", "tmux"}
		case "provider":
			binaries = []string{backend.ProviderBinary(f.provider)}
		}
		for _, bin := range binaries {
			if _, err := exec.LookPath(bin); err != nil {
				return fmt.Errorf("%s: %w", bin, err)
			}
		}
	}
	return nil
}

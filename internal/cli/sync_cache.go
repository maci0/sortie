package cli

import (
	"bufio"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/maci0/sortie/internal/remote"
	"github.com/maci0/sortie/internal/textbound"
	"github.com/maci0/sortie/internal/vm"
)

const (
	buildCacheAge   = 30 * 24 * time.Hour
	buildCacheLimit = 32
)

func init() {
	addCommand((*App).cacheSave, "cache-save ID [REMOTE...]", "Save build cache directories from a session. By default use the session's configured cache paths.", "cache-save worker", "non_idempotent", []schemaArg{
		requiredIDArg, {Name: "REMOTE", Type: "string[]", Description: "override the configured remote directories"},
	}, str("id"), stringsField("saved"))
}

func cachePath(p string) string {
	p = path.Clean(p)
	if !strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "~/") {
		return "~/" + p
	}
	return p
}

func validateCaches(paths []string) error {
	normalized := make([]string, 0, len(paths))
	for _, p := range paths {
		if !validSyncPath(p) {
			return usageErrf("cache paths must name remote subdirectories without parent traversal or control characters")
		}
		p = cachePath(p)
		for _, other := range normalized {
			if p == other || strings.HasPrefix(p, other+"/") || strings.HasPrefix(other, p+"/") {
				return usageErrf("cache paths must be distinct and must not overlap")
			}
		}
		normalized = append(normalized, p)
	}
	return nil
}

func buildCacheKey(p string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(p)))
}

func withBuildCache(create bool, visit func(*os.Root) error) error {
	dir, err := cacheDir()
	if err != nil {
		return err
	}
	if create {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
	}
	return withCacheDir(nil, dir, func(root *os.Root) error {
		if create {
			if err := root.Mkdir("builds", 0700); err != nil && !errors.Is(err, fs.ErrExist) {
				return err
			}
		}
		return withCacheDir(root, "builds", func(builds *os.Root) error {
			info, err := builds.Stat(".")
			if err != nil {
				return err
			}
			if runtime.GOOS != "windows" && info.Mode().Perm()&0022 != 0 {
				return errors.New("build cache directory is writable by other users")
			}
			return visit(builds)
		})
	})
}

type buildSnapshot struct {
	key, name string
	saved     time.Time
}

func pruneBuildCaches(ctx context.Context, root *os.Root, now time.Time) (map[string]string, error) {
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil, err
	}
	var snapshots []buildSnapshot
	cutoff := now.Add(-buildCacheAge)
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		name := entry.Name()
		key, suffix, ok := strings.Cut(name, "-")
		pending := strings.HasPrefix(name, ".pending-")
		if !entry.Type().IsRegular() || !pending && (!ok || len(key) != 64 || !strings.HasSuffix(suffix, ".tar")) {
			continue
		}
		if _, err := hex.DecodeString(key); !pending && err != nil {
			continue
		}
		info, err := entry.Info()
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if pending {
			if !info.ModTime().After(cutoff) {
				_ = root.Remove(name)
			}
			continue
		}
		snapshots = append(snapshots, buildSnapshot{key, name, info.ModTime()})
	}
	slices.SortFunc(snapshots, func(a, b buildSnapshot) int {
		if order := b.saved.Compare(a.saved); order != 0 {
			return order
		}
		return cmp.Compare(b.name, a.name)
	})
	latest := make(map[string]string)
	for _, snapshot := range snapshots {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if snapshot.saved.After(cutoff) && latest[snapshot.key] == "" && len(latest) < buildCacheLimit {
			latest[snapshot.key] = snapshot.name
			continue
		}
		if err := root.Remove(snapshot.name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
	return latest, nil
}

func cacheDirectory(ctx context.Context, v *vm.VM, p string) (bool, error) {
	q := remote.Path(p)
	result, err := v.OutputCtx(ctx, syncParents(p)+syncNoLink(p)+" && "+syncRequire(p, "not a directory", "! -e", "-d")+" && if test -d "+q+"; then echo present; fi")
	return result == "present", err
}

func (a *App) cacheSave(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] == "" {
		return usageErrf("cache-save expects a session ID or name")
	}
	if err := validateCaches(args[1:]); err != nil {
		return err
	}
	s, err := a.resolve(ctx, args[0])
	if err != nil {
		return err
	}
	paths := args[1:]
	if len(paths) == 0 {
		paths = s.CachePaths
	}
	if len(paths) == 0 {
		return usageErrf("session has no configured caches; specify remote directories")
	}
	if err := validateCaches(paths); err != nil {
		return err
	}
	v, err := vm.Dial(ctx, connOf(s))
	if err != nil {
		return err
	}
	defer v.Close()
	saved := []string{}
	err = withBuildCache(true, func(root *os.Root) error {
		for _, p := range paths {
			found, err := saveBuildCache(ctx, v, root, cachePath(p))
			if err != nil {
				return fmt.Errorf("save cache %s: %w", textbound.DisplayPath(p), err)
			}
			if found {
				saved = append(saved, p)
			}
		}
		_, err := pruneBuildCaches(ctx, root, a.now())
		return err
	})
	if err != nil {
		return err
	}
	if a.json {
		return a.emit(map[string]any{"id": s.ID, "saved": saved})
	}
	for _, p := range saved {
		fmt.Fprintln(a.Out, textbound.DisplayPath(p))
	}
	return nil
}

func saveBuildCache(ctx context.Context, v *vm.VM, root *os.Root, p string) (bool, error) {
	found, err := cacheDirectory(ctx, v, p)
	if err != nil || !found {
		return false, err
	}
	tmp, err := os.MkdirTemp("", "sortie-cache-*")
	if err != nil {
		return false, err
	}
	defer os.RemoveAll(tmp)
	local := filepath.Join(tmp, "cache")
	if err := copyPath(ctx, v, transfer{local, p}, true, true); err != nil {
		return false, err
	}
	staged := ".pending-" + rand.Text()
	f, err := root.OpenFile(staged, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return false, err
	}
	defer root.Remove(staged)
	bw := bufio.NewWriterSize(f, 128<<10)
	if err := errors.Join(pack(ctx, bw, local, true), bw.Flush(), f.Sync(), f.Close()); err != nil {
		return false, err
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := root.Rename(staged, buildCacheKey(p)+"-"+rand.Text()+".tar"); err != nil {
		return false, err
	}
	return true, textbound.SyncDir(root.Name())
}

func (a *App) restoreCaches(ctx context.Context, v *vm.VM, paths []string) error {
	if err := validateCaches(paths); err != nil || len(paths) == 0 {
		return err
	}
	return withBuildCache(false, func(root *os.Root) error {
		for _, p := range paths {
			// A concurrent cache-save can replace snapshots during a slow restore.
			latest, err := pruneBuildCaches(ctx, root, a.now())
			if err != nil {
				return err
			}
			p = cachePath(p)
			if name := latest[buildCacheKey(p)]; name != "" {
				if err := restoreBuildCache(ctx, v, root, name, p); err != nil {
					return fmt.Errorf("restore cache %s: %w", textbound.DisplayPath(p), err)
				}
			}
		}
		return nil
	})
}

func restoreBuildCache(ctx context.Context, v *vm.VM, root *os.Root, name, p string) error {
	found, err := cacheDirectory(ctx, v, p)
	if err != nil || found {
		return err
	}
	before, err := root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !before.Mode().IsRegular() {
		return errors.New("cache snapshot is not a regular file")
	}
	f, err := root.Open(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(before, opened) {
		return errors.New("cache snapshot changed during inspection")
	}
	tmp, err := os.MkdirTemp("", "sortie-cache-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if err := unpack(ctx, f, tmp, "data", true, false); err != nil {
		return err
	}
	// Close before the upload so Windows can prune this snapshot during a slow transfer.
	if err := f.Close(); err != nil {
		return err
	}
	return copyPath(ctx, v, transfer{filepath.Join(tmp, "data"), p}, false, true)
}

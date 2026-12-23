package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/maci0/sortie/internal/github"
	"github.com/maci0/sortie/internal/textbound"
)

func init() {
	addCommand((*App).cache, "cache ls | cache prune [--dry-run | --yes]", "List cached release binaries or preview their removal.", "cache prune", "idempotent", []schemaArg{
		{Name: "ACTION", Type: "string", Required: true, Enum: []string{"ls", "prune"}, Description: "list entries or preview pruning"},
		pruneDryArg, {Name: "--yes", Short: "-y", Type: "boolean", Description: "remove the listed entries with prune"},
	}, str("action"), boolean("dry_run"), stringsField("entries"), stringsField("removed"))
}

var pruneDryArg = schemaArg{Name: "--dry-run", Type: "boolean", Description: "preview pruning (default without --yes)"}

// pruneConfirmed parses the flags of action, such as "cache prune", that previews unless --yes is given.
func (a *App) pruneConfirmed(action string, args []string) (bool, error) {
	cmd, _, _ := strings.Cut(action, " ")
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	yes := fs.Bool("yes", false, "confirm")
	fs.BoolVar(yes, "y", false, "short for --yes")
	dry := fs.Bool("dry-run", false, "preview")
	if _, err := a.parseFlagsErr(fs, args); err != nil {
		return false, err
	}
	if fs.NArg() != 0 {
		return false, usageErrf("%s takes no arguments", action)
	}
	return *yes && !*dry, nil
}

func (a *App) cache(ctx context.Context, args []string) error {
	action := first(args)
	remove := false
	switch {
	case action == "prune":
		var err error
		if remove, err = a.pruneConfirmed("cache prune", args[1:]); err != nil {
			return err
		}
	case action == "ls":
		operands, err := a.noFlags("cache", args[1:])
		if err != nil {
			return err
		}
		if len(operands) != 0 {
			return usageErrf("cache ls takes no arguments")
		}
	default:
		return usageErrf("expected cache ls or cache prune [--dry-run | --yes] (see sortie cache --help)")
	}
	dir, err := cacheDir()
	if err != nil {
		return err
	}
	result := struct {
		Action  string   `json:"action"`
		DryRun  bool     `json:"dry_run"`
		Entries []string `json:"entries"`
		Removed []string `json:"removed"`
	}{action, action == "prune" && !remove, []string{}, []string{}}
	err = scanReleaseCache(ctx, dir, func(tagDir *os.Root, binary, path string) error {
		result.Entries = append(result.Entries, path)
		if !remove {
			return nil
		}
		if err := tagDir.Remove(binary); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		result.Removed = append(result.Removed, path)
		return nil
	})
	if a.json {
		return errors.Join(err, a.emit(result))
	}
	if result.DryRun && len(result.Entries) > 0 {
		fmt.Fprintln(a.Out, "Dry run. Use sortie cache prune --yes to remove these files.")
	}
	if len(result.Entries) == 0 && err == nil {
		a.note("no cached releases")
	}
	paths := result.Entries
	if remove {
		paths = result.Removed
	}
	for _, path := range paths {
		fmt.Fprintln(a.Out, path)
	}
	return err
}

func scanReleaseCache(ctx context.Context, dir string, visit func(*os.Root, string, string) error) error {
	return withCacheDir(nil, dir, func(root *os.Root) error {
		return withCacheDir(root, "releases", func(releases *os.Root) error {
			for _, asset := range []github.Asset{github.Gauntlet, github.Microagent, github.Self} {
				owner, repo, _ := strings.Cut(asset.Repo, "/")
				err := withCacheDir(releases, owner, func(ownerDir *os.Root) error {
					return withCacheDir(ownerDir, repo, func(repoDir *os.Root) error {
						return scanCachedRepo(ctx, repoDir, asset, visit)
					})
				})
				if err != nil {
					return err
				}
			}
			return nil
		})
	})
}

func scanCachedRepo(ctx context.Context, repoDir *os.Root, asset github.Asset, visit func(*os.Root, string, string) error) error {
	entries, err := fs.ReadDir(repoDir.FS(), ".")
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		tag := entry.Name()
		if !entry.IsDir() || !cacheReleaseTag(tag) {
			continue
		}
		err := withCacheDir(repoDir, tag, func(tagDir *os.Root) error {
			binary := asset.Binary(tag)
			info, err := tagDir.Lstat(binary)
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			if !info.Mode().IsRegular() {
				return nil
			}
			path := strings.Join([]string{"releases", asset.Repo, tag, binary}, "/")
			return visit(tagDir, binary, path)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// Pin each directory after checking its identity so a link cannot redirect deletion.
func withCacheDir(parent *os.Root, name string, visit func(*os.Root) error) error {
	lstat, open := os.Lstat, os.OpenRoot
	if parent != nil {
		lstat, open = parent.Lstat, parent.OpenRoot
	}
	if parent == nil && !filepath.IsAbs(name) {
		return errors.New("cache directory must be absolute")
	}
	info, err := lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("cache path is not a directory: %s", textbound.DisplayPath(name))
	}
	root, err := open(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	opened, err := root.Stat(".")
	if err != nil {
		return err
	}
	if !os.SameFile(info, opened) {
		return errors.New("cache directory changed during inspection")
	}
	return visit(root)
}

func cacheReleaseTag(tag string) bool {
	return len(tag) > 0 && len(tag) <= 64 && tag[0] != '.' && tag[0] != '-' && !strings.Contains(tag, "..") &&
		strings.Trim(tag, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789._-") == ""
}

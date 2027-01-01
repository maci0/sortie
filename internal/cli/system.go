package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"

	"github.com/maci0/sortie/internal/backend"
	"github.com/maci0/sortie/internal/gitrepo"
	"github.com/maci0/sortie/internal/session"
)

func init() {
	addCommand((*App).system, "system df | system orphans | system prune|prune-boot [--dry-run | --yes]",
		"Measure local Sortie storage, find artifacts without a session, or preview and remove (with --yes) cached release binaries. Prune-boot previews or removes (with --yes) the boot rendezvous of the current repo from its Grok environment, for all your keys and computers.",
		"system prune", "idempotent", []schemaArg{
			{Name: "ACTION", Type: "string", Required: true, Enum: []string{"df", "orphans", "prune", "prune-boot"}, Description: "show disk usage, find local orphans, prune disposable cache, or remove the boot rendezvous"},
			previewArg, applyArg,
		}, str("action"), boolean("dry_run"),
		schemaField{Name: "usage", Type: "array", Items: &schemaItems{Type: "object", Fields: []schemaField{str("category"), integer("files"), integer("bytes"), integer("reclaimable_bytes")}}},
		stringsField("orphans"), stringsField("entries"), stringsField("removed"))
}

type systemUsage struct {
	Category    string `json:"category"`
	Files       int    `json:"files"`
	Bytes       int64  `json:"bytes"`
	Reclaimable int64  `json:"reclaimable_bytes"`
}

type systemResult struct {
	Action  string        `json:"action"`
	DryRun  bool          `json:"dry_run"`
	Usage   []systemUsage `json:"usage"`
	Orphans []string      `json:"orphans"`
	Entries []string      `json:"entries"`
	Removed []string      `json:"removed"`
}

func (a *App) system(ctx context.Context, args []string) error {
	action := first(args)
	confirmed := false
	switch {
	case action == "prune" || action == "prune-boot":
		var help bool
		var err error
		if confirmed, help, err = a.pruneConfirmed("system "+action, args[1:]); help || err != nil {
			return err
		}
	case action == "df" || action == "orphans":
		operands, help, err := a.noFlags("system", args[1:])
		if help || err != nil {
			return err
		}
		if len(operands) != 0 {
			return usageErrf("system %s takes no arguments", action)
		}
	default:
		return a.badAction("system", "df, orphans, prune or prune-boot", args)
	}
	var cache string
	var err error
	if action != "prune-boot" {
		if cache, err = cacheDir(); err != nil {
			return err
		}
	}
	result := systemResult{action, strings.HasPrefix(action, "prune") && !confirmed, []systemUsage{}, []string{}, []string{}, []string{}}
	switch action {
	case "prune":
		err = result.pruneReleases(ctx, cache, confirmed)
	case "prune-boot":
		err = result.pruneBoot(ctx, confirmed)
	case "df", "orphans":
		err = result.inventory(ctx, a.Store.Dir, cache)
	}
	if err != nil && len(result.Removed) == 0 {
		return err
	}
	if a.json {
		return errors.Join(err, a.emit(result))
	}
	if action == "orphans" && len(result.Orphans) == 0 && err == nil {
		a.note("no orphaned artifacts")
	}
	if action == "prune" && len(result.Entries) == 0 && err == nil {
		a.note("no cached releases")
	}
	if action == "prune-boot" && len(result.Entries) == 0 && err == nil {
		a.note("no boot rendezvous in this repo's Grok environment")
	}
	return errors.Join(err, result.print(a.Out, a.styled()))
}

var pruneBootTerminals = backend.PruneBootTerminals

func (r *systemResult) pruneBoot(ctx context.Context, confirmed bool) error {
	// As run reads it, so both change the same environment.
	origin, gerr := gitrepo.GitCtx(ctx, "remote", "get-url", "origin")
	if ctx.Err() != nil {
		return ctx.Err()
	}
	repo, ok := gitrepo.ParseGitHubRemote(origin)
	if gerr != nil || !ok {
		return errors.New("system prune-boot needs a checkout with a GitHub origin")
	}
	names, err := pruneBootTerminals(ctx, repo, confirmed)
	if err != nil {
		return err
	}
	r.Entries = append(r.Entries, names...)
	if confirmed {
		r.Removed = append(r.Removed, names...)
	}
	return nil
}

func (r *systemResult) pruneReleases(ctx context.Context, cache string, confirmed bool) error {
	planned := map[string]fs.FileInfo{}
	err := scanReleaseCache(ctx, cache, func(dir *os.Root, name, relative string) error {
		info, err := dir.Lstat(name)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.Mode().IsRegular() {
			r.Entries = append(r.Entries, relative)
			planned[relative] = info
		}
		return nil
	})
	if err != nil || !confirmed {
		return err
	}
	return scanReleaseCache(ctx, cache, func(dir *os.Root, name, relative string) error {
		before, ok := planned[relative]
		if !ok {
			return nil
		}
		info, err := dir.Lstat(name)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || !os.SameFile(before, info) || before.Size() != info.Size() || !before.ModTime().Equal(info.ModTime()) {
			return nil
		}
		if err := dir.Remove(name); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		r.Removed = append(r.Removed, relative)
		return nil
	})
}

func (r *systemResult) inventory(ctx context.Context, state, cache string) error {
	const releases = "release_cache"
	categories := []string{"sessions", "logs", "events", "audit", "supervisor", "nomad", "agy_cache", releases}
	usage := make(map[string]systemUsage, len(categories))
	tracked := map[string]bool{}
	type artifact struct{ path, id string }
	var artifacts []artifact
	addUsage := func(category string, size int64) {
		u := usage[category]
		u.Category = category
		u.Files++
		u.Bytes += size
		if category == releases {
			u.Reclaimable += size
		}
		usage[category] = u
	}
	visit := func(category, filename string, info fs.FileInfo) {
		if r.Action == "df" {
			addUsage(category, info.Size())
			return
		}
		id := filename
		switch category {
		case "logs", "agy_cache":
			id = strings.TrimSuffix(filename, path.Ext(filename))
		}
		if session.ValidID(id) {
			artifacts = append(artifacts, artifact{category + "/" + filename, id})
		}
	}
	err := withCacheDir(nil, state, func(root *os.Root) error {
		entries, err := fs.ReadDir(root.FS(), ".")
		if err != nil {
			return err
		}
		for _, entry := range entries {
			id, ok := strings.CutSuffix(entry.Name(), ".json")
			if !ok || !session.ValidID(id) {
				continue
			}
			tracked[id] = true
			if r.Action == "df" && entry.Type().IsRegular() {
				info, err := entry.Info()
				if errors.Is(err, fs.ErrNotExist) {
					continue
				}
				if err != nil {
					return err
				}
				addUsage("sessions", info.Size())
			}
		}
		dirs := []string{"logs", "supervisor"}
		if r.Action == "df" {
			dirs = append(dirs, "events", "audit", "nomad")
		}
		for _, category := range dirs {
			err := scanSystemDir(ctx, root, category, r.Action == "df", func(filename string, info fs.FileInfo) {
				if r.Action == "orphans" && category == "logs" && path.Ext(filename) != ".log" && path.Ext(filename) != ".dropped" {
					return
				}
				visit(category, filename, info)
			})
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	err = withCacheDir(nil, cache, func(root *os.Root) error {
		return scanSystemDir(ctx, root, "agy", false, func(filename string, info fs.FileInfo) {
			if path.Ext(filename) == ".log" {
				visit("agy_cache", filename, info)
			}
		})
	})
	if err != nil {
		return err
	}
	if r.Action == "orphans" {
		for _, artifact := range artifacts {
			if !tracked[artifact.id] {
				r.Orphans = append(r.Orphans, artifact.path)
			}
		}
		return nil
	}
	if err := scanReleaseCache(ctx, cache, func(dir *os.Root, name, _ string) error {
		info, err := dir.Lstat(name)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err == nil && info.Mode().IsRegular() {
			addUsage(releases, info.Size())
		}
		return err
	}); err != nil {
		return err
	}
	for _, category := range categories {
		u := usage[category]
		u.Category = category
		r.Usage = append(r.Usage, u)
	}
	return nil
}

func scanSystemDir(ctx context.Context, root *os.Root, name string, recurse bool, visit func(string, fs.FileInfo)) error {
	return withCacheDir(root, name, func(dir *os.Root) error {
		return fs.WalkDir(dir.FS(), ".", func(file string, d fs.DirEntry, err error) error {
			if err != nil {
				if file != "." && errors.Is(err, fs.ErrNotExist) {
					return nil
				}
				return err
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if !recurse && file != "." && d.IsDir() {
				return fs.SkipDir
			}
			if !d.Type().IsRegular() {
				return nil
			}
			info, err := d.Info()
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err == nil && info.Mode().IsRegular() {
				visit(file, info)
			}
			return err
		})
	})
}

func (r *systemResult) print(out io.Writer, styled bool) error {
	switch r.Action {
	case "df":
		t := table{head: []string{"CATEGORY", "FILES", "SIZE", "RECLAIMABLE"}, right: []int{1, 2, 3}}
		for _, u := range r.Usage {
			t.add(strings.ReplaceAll(u.Category, "_", " "), groupDigits(uint64(u.Files)), byteSize(uint64(u.Bytes)), byteSize(uint64(u.Reclaimable)))
		}
		return t.write(out, styled, 0)
	case "orphans":
		_, err := fmt.Fprint(out, systemListing(r.Orphans))
		return err
	default:
		if r.DryRun && len(r.Entries) > 0 {
			what := "cached releases"
			if r.Action == "prune-boot" {
				what = "Grok environment terminals"
			}
			_, err := fmt.Fprintf(out, "Dry run. Use sortie system %s --yes to remove these %s.\n%s", r.Action, what, systemListing(r.Entries))
			return err
		}
		_, err := fmt.Fprint(out, systemListing(r.Removed))
		return err
	}
}

func systemListing(values []string) string {
	if len(values) == 0 {
		return ""
	}
	return strings.Join(values, "\n") + "\n"
}

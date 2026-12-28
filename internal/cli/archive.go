package cli

import (
	"archive/tar"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/textbound"
	"github.com/maci0/sortie/internal/vm"
)

const archiveMarker = ".sortie-archive-v1.json"

func init() {
	addCommand((*App).archive, "archive save ID | archive ls | archive prune --older-than DUR [--dry-run | --yes]",
		"Save local artifact snapshots, list them, or prune old snapshots.", "archive save worker", "non_idempotent",
		[]schemaArg{
			{Name: "ACTION", Type: "string", Required: true, Enum: []string{"save", "ls", "prune"}, Description: "archive operation"},
			{Name: "ID", Type: "string", Description: "session ID or name; required for save"},
			{Name: "--older-than", Type: "duration", Description: "positive age threshold for prune"},
			previewArg, applyArg,
		}, str("action"), boolean("dry_run"), schemaField{Name: "items", Type: "array", Items: &schemaItems{
			Type: "object", Fields: []schemaField{str("id"), str("path"), str("saved_at"), integer("bytes")},
		}})
}

type archiveManifest struct {
	File    string    `json:"file"`
	SavedAt time.Time `json:"saved_at"`
}

type archiveItem struct {
	ID      string    `json:"id"`
	Path    string    `json:"path"`
	SavedAt time.Time `json:"saved_at"`
	Bytes   int64     `json:"bytes"`
}

func (a *App) archive(ctx context.Context, args []string) error {
	action := first(args)
	var operands []string
	if action == "save" || action == "ls" {
		var help bool
		var err error
		if operands, help, err = a.noFlags("archive", args[1:]); help || err != nil {
			return err
		}
	}
	var olderThan time.Duration
	var confirmed bool
	switch action {
	case "save":
		if len(operands) != 1 {
			return usageErrf("archive save needs one session ID or name")
		}
		if operands[0] == "" {
			return errEmptyID
		}
	case "ls":
		if len(operands) != 0 {
			return usageErrf("archive ls takes no arguments")
		}
	case "prune":
		flags := flag.NewFlagSet("archive", flag.ContinueOnError)
		age := durationFlag(flags, "older-than", 0, "prune snapshots older than this duration")
		flags.BoolVar(&confirmed, "yes", false, "delete eligible snapshots")
		flags.BoolVar(&confirmed, "y", false, "short for --yes")
		dry := flags.Bool("dry-run", false, "preview")
		help, err := a.parseNoArgs(flags, args[1:], "archive prune takes no arguments")
		if help || err != nil {
			return err
		}
		if olderThan = *age; olderThan <= 0 {
			return usageErrf("archive prune needs a positive --older-than duration")
		}
		confirmed, err = previewChoice(flags, confirmed, *dry)
		if err != nil {
			return err
		}
	default:
		return a.badAction("archive", "save, ls or prune", args)
	}

	var s *session.Session
	if action == "save" {
		var err error
		s, err = a.resolve(ctx, operands[0])
		if err != nil {
			return err
		}
		if !s.Runs() {
			return errors.New("shell sessions have no artifacts")
		}
	}
	dir, err := filepath.Abs(a.Store.Dir)
	if err != nil {
		return err
	}
	root, err := openArchiveRoot(dir, action == "save")
	if err != nil && (action == "save" || !errors.Is(err, os.ErrNotExist)) {
		return err
	}
	items := []archiveItem{}
	var pruneErr error // follows the snapshots already removed
	if root != nil {
		defer root.Close()
		if action == "save" {
			item, err := a.saveArchive(ctx, root, s)
			if err != nil {
				return err
			}
			items = append(items, item)
		} else {
			var cutoff time.Time
			if action == "prune" {
				cutoff = a.now().Add(-olderThan)
			}
			items, err = scanArchives(ctx, root, cutoff, confirmed)
			if err != nil && (!confirmed || len(items) == 0) {
				return err
			}
			pruneErr = err
		}
	}

	dryRun := action == "prune" && !confirmed
	if a.json {
		return errors.Join(pruneErr, a.emit(struct {
			Action string        `json:"action"`
			DryRun bool          `json:"dry_run"`
			Items  []archiveItem `json:"items"`
		}{action, dryRun, items}))
	}
	if len(items) == 0 {
		if action == "ls" {
			a.note("no archives")
		} else {
			a.note("no matching archives")
		}
	}
	if len(items) == 0 {
		return pruneErr
	}
	what := "Archives in"
	switch {
	case action == "save":
		what = "Saved in"
	case dryRun:
		what = "Dry run. Add --yes to remove these archives.\n" + what
	case action == "prune":
		what = "Removed from"
	}
	where := textbound.SingleLine(textbound.RedactHome(filepath.Dir(items[0].Path)))
	if _, err := fmt.Fprintf(a.Out, "%s %s\n\n", what, where); err != nil {
		return errors.Join(pruneErr, err)
	}
	t := table{head: []string{"FILE", "SAVED", "SIZE"}, right: []int{2}} // the file name starts with the session ID
	for _, item := range items {
		t.add(textbound.SingleLine(filepath.Base(item.Path)), item.SavedAt.Format(time.RFC3339), byteSize(uint64(item.Bytes)))
	}
	return errors.Join(pruneErr, a.printTable(&t))
}

func openArchiveRoot(stateDir string, create bool) (*os.Root, error) {
	state, err := os.OpenRoot(stateDir)
	if err != nil {
		return nil, err
	}
	defer state.Close()
	if create {
		if err := state.Mkdir("archive", 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
	}
	info, err := state.Lstat("archive")
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, errors.New("state/archive must be a directory, without a symlink")
	}
	root, err := state.OpenRoot("archive")
	if err != nil {
		return nil, err
	}
	opened, err := root.Stat(".")
	if err != nil || !os.SameFile(info, opened) {
		root.Close()
		return nil, errors.New("state/archive changed while opening it")
	}
	return root, nil
}

// copyArtifacts downloads the session's artifacts directory to dest. A failed copy is explained when the run
// wrote no such directory.
func copyArtifacts(ctx context.Context, v *vm.VM, s *session.Session, dest string) error {
	err := copyPath(ctx, v, transfer{local: dest, remote: sessionDirPath(s) + "/artifacts"}, true, true)
	if err == nil || ctx.Err() != nil {
		return err
	}
	if out, probeErr := v.OutputCtx(ctx, "[ -d "+qSessionDir(s)+"/artifacts ] || echo none"); probeErr == nil && strings.TrimSpace(out) == "none" {
		return errors.New("session " + s.ID + " has no artifacts")
	}
	return err
}

func (a *App) saveArchive(ctx context.Context, root *os.Root, s *session.Session) (archiveItem, error) {
	v, err := a.dialVM(ctx, s)
	if err != nil {
		return archiveItem{}, err
	}
	defer v.Close()
	stage, err := os.MkdirTemp("", "sortie-artifacts-")
	if err != nil {
		return archiveItem{}, err
	}
	defer os.RemoveAll(stage)
	if err := copyArtifacts(ctx, v, s, filepath.Join(stage, "artifacts")); err != nil {
		return archiveItem{}, err
	}
	name := s.ID + "-" + rand.Text() + ".tar"
	savedAt := a.now().UTC()
	marker, err := json.Marshal(archiveManifest{File: name, SavedAt: savedAt})
	if err != nil {
		return archiveItem{}, err
	}
	if err := os.WriteFile(filepath.Join(stage, archiveMarker), marker, 0600); err != nil {
		return archiveItem{}, err
	}
	temp := "." + name + ".tmp"
	f, err := root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return archiveItem{}, err
	}
	defer root.Remove(temp)
	err = packTree(ctx, f, stage, true, true)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return archiveItem{}, err
	}
	if err := ctx.Err(); err != nil {
		return archiveItem{}, err
	}
	// Link publishes a complete file without replacing an existing entry.
	if err := root.Link(temp, name); err != nil {
		return archiveItem{}, err
	}
	info, err := root.Stat(name)
	if err != nil {
		return archiveItem{}, err
	}
	if err := textbound.SyncDir(root.Name()); err != nil {
		return archiveItem{}, fmt.Errorf("archive published at %s: %w", name, err)
	}
	return archiveItem{s.ID, filepath.Join(root.Name(), name), savedAt, info.Size()}, nil
}

// scanArchives lists the snapshots saved before cutoff, or all without one, and removes them if
// confirmed. With an error it returns the snapshots handled until then.
func scanArchives(ctx context.Context, root *os.Root, cutoff time.Time, confirmed bool) ([]archiveItem, error) {
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil, err
	}
	items := []archiveItem{}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return items, err
		}
		name := entry.Name()
		id := archivedSessionID(name)
		if id == "" || !entry.Type().IsRegular() {
			continue
		}
		path := filepath.Join(root.Name(), name)
		info, savedAt, err := readArchive(root, name)
		if err != nil {
			return items, err
		}
		if savedAt.IsZero() || (!cutoff.IsZero() && !savedAt.Before(cutoff)) {
			continue
		}
		if confirmed {
			current, err := root.Lstat(name)
			if errors.Is(err, os.ErrNotExist) || (err == nil && !os.SameFile(info, current)) {
				continue
			}
			if err != nil {
				return items, err
			}
			if err := root.Remove(name); errors.Is(err, os.ErrNotExist) {
				continue
			} else if err != nil {
				return items, err
			}
		}
		items = append(items, archiveItem{id, path, savedAt, info.Size()})
	}
	if confirmed && len(items) != 0 {
		if err := textbound.SyncDir(root.Name()); err != nil {
			return items, err
		}
	}
	return items, nil
}

func archivedSessionID(name string) string {
	stem, ok := strings.CutSuffix(name, ".tar")
	if !ok {
		return ""
	}
	i := strings.LastIndexByte(stem, '-')
	if i < 0 || len(stem[i+1:]) < 26 || !session.ValidID(stem[:i]) {
		return ""
	}
	for _, c := range stem[i+1:] {
		if (c < 'A' || c > 'Z') && (c < '2' || c > '7') {
			return ""
		}
	}
	return stem[:i]
}

func readArchive(root *os.Root, name string) (os.FileInfo, time.Time, error) {
	f, err := textbound.OpenNoFollowRegular(filepath.Join(root.Name(), name))
	if errors.Is(err, os.ErrNotExist) {
		return nil, time.Time{}, nil
	}
	if err != nil {
		return nil, time.Time{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, time.Time{}, err
	}
	scoped, err := root.Lstat(name)
	if errors.Is(err, os.ErrNotExist) || (err == nil && !os.SameFile(info, scoped)) {
		return nil, time.Time{}, nil
	}
	if err != nil {
		return nil, time.Time{}, err
	}
	reader := tar.NewReader(io.LimitReader(f, 8<<10))
	header, err := reader.Next()
	if err != nil || strings.TrimSuffix(header.Name, "/") != "data" || header.Typeflag != tar.TypeDir {
		return nil, time.Time{}, nil
	}
	header, err = reader.Next()
	if err != nil || header.Name != "data/"+archiveMarker || header.Typeflag != tar.TypeReg || header.Size > 1024 {
		return nil, time.Time{}, nil
	}
	data, err := io.ReadAll(reader)
	var marker archiveManifest
	if err != nil || json.Unmarshal(data, &marker) != nil || marker.File != name {
		return nil, time.Time{}, nil
	}
	header, err = reader.Next()
	if err != nil || strings.TrimSuffix(header.Name, "/") != "data/artifacts" || header.Typeflag != tar.TypeDir {
		return nil, time.Time{}, nil
	}
	return info, marker.SavedAt, nil
}

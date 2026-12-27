package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/maci0/sortie/internal/textbound"
	"github.com/maci0/sortie/skills/sortie"
)

func init() {
	addCommand((*App).installSkill, "skill install [--force] [DIRECTORY]", "Install the bundled guide under DIRECTORY/sortie/SKILL.md (default ~/.agents/skills). Preserve local edits unless --force is given.", "skill install .agents/skills", "idempotent", []schemaArg{
		{Name: "ACTION", Type: "string", Required: true, Enum: []string{"install"}, Description: "skill operation"},
		{Name: "--force", Short: "-f", Type: "boolean", Description: "overwrite an existing modified or outdated SKILL.md"},
		{Name: "DIRECTORY", Type: "path", Description: "parent directory for installed skills"},
	}, str("path"), boolean("changed"))
}

func (a *App) installSkill(_ context.Context, args []string) error {
	if first(args) != "install" {
		return usageErrf("expected skill install [--force] [DIRECTORY]%s", didYouMean(first(args), []string{"install"}))
	}
	fs := flag.NewFlagSet("skill", flag.ContinueOnError)
	force := fs.Bool("force", false, "overwrite existing SKILL.md")
	fs.BoolVar(force, "f", false, "short for --force")
	rest, help, err := a.parseMixed(fs, args[1:])
	if help || err != nil {
		return err
	}
	if len(rest) > 1 {
		return usageErrf("skill install takes at most one DIRECTORY")
	}
	root := first(rest)
	if len(rest) == 1 && strings.TrimSpace(root) == "" {
		return usageErrf("skill install: empty DIRECTORY; omit it to use ~/.agents/skills")
	}
	if root == "" {
		home, err := textbound.HomeDir()
		if err != nil {
			return err
		}
		root = filepath.Join(home, ".agents", "skills")
	}
	dir := filepath.Join(root, "sortie")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	path := filepath.Join(dir, "SKILL.md")
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	changed := err == nil
	if errors.Is(err, os.ErrExist) {
		data, rerr := readRegularFileCapped(path, int64(len(sortie.Guide)), false)
		same := rerr == nil && string(data) == sortie.Guide
		if !same {
			if !*force {
				if errors.Is(rerr, errFileTooLarge) || rerr == nil {
					return fmt.Errorf("preserving modified skill at %s (pass --force to overwrite)", textbound.DisplayPath(path))
				}
				return rerr
			}
			// Refuse symlinks or non-regular files even under --force.
			info, lerr := os.Lstat(path)
			if lerr != nil {
				return lerr
			}
			if !info.Mode().IsRegular() {
				return fmt.Errorf("refusing to overwrite non-regular file at %s", textbound.DisplayPath(path))
			}
			if werr := textbound.WriteFileAtomic(path, []byte(sortie.Guide), textbound.AtomicWriteOptions{
				Pattern: ".SKILL-*.tmp",
				Perm:    0644,
			}); werr != nil {
				return werr
			}
			changed = true
		}
	} else if err != nil {
		return err
	} else {
		_, err = f.WriteString(sortie.Guide)
		if err = errors.Join(err, f.Close()); err != nil {
			_ = os.Remove(path)
			return err
		}
	}
	if a.json {
		return a.emit(map[string]any{"path": path, "changed": changed})
	}
	fmt.Fprintln(a.Out, path)
	return nil
}

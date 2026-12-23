package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/maci0/sortie/internal/textbound"
	"github.com/maci0/sortie/skills/sortie"
)

func init() {
	addCommand((*App).installSkill, "skill install [DIRECTORY]", "Install the bundled guide under DIRECTORY/sortie/SKILL.md (default ~/.agents/skills). Preserve local edits.", "skill install .agents/skills", "idempotent", []schemaArg{{Name: "ACTION", Type: "string", Required: true, Enum: []string{"install"}, Description: "skill operation"}, {Name: "DIRECTORY", Type: "path", Description: "parent directory for installed skills"}}, str("path"), boolean("changed"))
}

func (a *App) installSkill(_ context.Context, args []string) error {
	if first(args) != "install" {
		return usageErrf("expected skill install [DIRECTORY]")
	}
	if len(args) > 2 {
		return usageErrf("skill install takes at most one DIRECTORY")
	}
	root := first(args[1:])
	if len(args) == 2 && strings.TrimSpace(root) == "" {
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
		existing, err := textbound.OpenNoFollowRegular(path)
		if err != nil {
			return err
		}
		defer existing.Close()
		data, err := io.ReadAll(io.LimitReader(existing, int64(len(sortie.Guide)+1)))
		if err != nil {
			return err
		}
		if string(data) != sortie.Guide {
			return fmt.Errorf("preserving modified skill at %s", textbound.DisplayPath(path))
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

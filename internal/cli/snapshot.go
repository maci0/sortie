package cli

import (
	"context"
	"fmt"

	"github.com/maci0/sortie/internal/session"
)

func init() {
	addCommand((*App).snapshot, "snapshot [ID]", "Show recorded runtime versions and the base revision without connecting or reading environment variables.", "-o json snapshot worker", "read_only", []schemaArg{idArg}, str("id"), str("backend"), str("profile"), str("base"), str("sortie"), str("gauntlet"), str("microagent"))
}

func (a *App) snapshot(ctx context.Context, args []string) error {
	return a.withTarget(ctx, args, func(s *session.Session) error {
		data := map[string]string{"id": s.ID, "backend": s.Backend, "profile": s.ProfileName(), "base": s.Base, "sortie": s.SortieVersion, "gauntlet": s.GauntletVersion, "microagent": s.MicroagentVersion}
		if a.json {
			return a.emit(data)
		}
		for _, key := range []string{"id", "backend", "profile", "base", "sortie", "gauntlet", "microagent"} {
			if data[key] != "" {
				fmt.Fprintln(a.Out, key, data[key])
			}
		}
		return nil
	})
}

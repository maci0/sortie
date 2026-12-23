package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/maci0/sortie/internal/backend"
	"github.com/maci0/sortie/internal/session"
)

func init() {
	for _, c := range schemaCommands {
		if c.Name == "status" {
			fields := append(slices.Clone(c.OutputFields), schemaField{Name: "inventory", Type: "object", Fields: inventoryFields})
			addCommand((*App).inspect, "inspect [--format TEMPLATE] [ID]",
				"Show machine and workload state and resource inventory.",
				"inspect --format '{{.ID}} {{.Machine}}' worker", "read_only",
				[]schemaArg{idArg, {Name: "--format", Short: "-f", Type: "string", Description: "render a Go text template instead of default output"}}, fields...)
			break
		}
	}
}

type handler func(*App, context.Context, []string) error

var extraHandlers = map[string]handler{}

func addCommand(fn handler, usage, summary, example, effects string, args []schemaArg, fields ...schemaField) {
	name, _, _ := strings.Cut(usage, " ")
	extraHandlers[name] = fn
	if !slices.Contains(commandNames, name) {
		commandNames = append(commandNames, name)
	}
	var help strings.Builder
	help.WriteString("Usage: sortie " + usage + "\n\n" + summary + "\n")
	for _, arg := range args {
		if strings.HasPrefix(arg.Name, "-") {
			name := arg.Name
			if arg.Short != "" {
				name = arg.Short + ", " + name
			}
			fmt.Fprintf(&help, "\n  %-20s %s", name, arg.Description)
		}
	}
	cmdUsage[name] = help.String() + "\n  -h, --help           show this help\n\nExample: sortie " + example + "\n"
	c := schemaCommand{Name: name, Description: summary, Effects: effects, Args: args, Errors: sessionErrors, OutputFields: fields, OutputKind: "data", Cardinality: "single"}
	if len(fields) == 0 {
		c.OutputKind = "opaque"
		c.Cardinality = ""
		c.MediaType = "text/plain"
	}
	if effects == "non_idempotent" {
		c.Extensions = map[string]any{"x-idempotency": summary}
	}
	if name == "events" || name == "stats" {
		c.OutputKind = "stream"
		c.Cardinality = ""
	}
	schemaCommands = append(schemaCommands, c)
}

func init() {
	addCommand((*App).rename, "rename ID NAME", "Change a local session name without changing the machine ID.", "rename worker renderer", "idempotent", []schemaArg{idArg, {Name: "NAME", Type: "string", Description: "new unique name"}}, str("id"), str("name"))
	const read = "read_only"
	const write = "non_idempotent"
	id := []schemaArg{idArg}
	ids := []schemaArg{idsArg}
	for _, action := range []struct{ name, description string }{
		{"start", "Rerun a stopped or completed script on its existing machine."},
		{"stop", "Stop a workload, preserving its machine and files."},
		{"restart", "Stop then rerun a script on its existing machine."},
		{"resume", "Ask a supported cloud agent to resume its turn."},
	} {
		op := action.name
		addCommand(func(a *App, ctx context.Context, args []string) error {
			if len(args) > 1 {
				return a.controlAll(ctx, args, op)
			}
			return a.withTarget(ctx, args, func(s *session.Session) error {
				if err := a.control(ctx, s, op); err != nil {
					return err
				}
				if a.json {
					return a.emit(map[string]string{"id": s.ID, "action": op})
				}
				fmt.Fprintln(a.Out, s.ID)
				return nil
			})
		}, op+" [ID...]", action.description, op+" worker", write, ids, str("id"), str("action"))
		schemaCommands[len(schemaCommands)-1].Extensions["x-multiple-output"] = []schemaField{{Name: "results", Type: "array", Items: &schemaItems{Type: "object", Fields: []schemaField{str("id"), str("action")}}}}
	}
	addCommand((*App).keepalive, "keepalive [--interval DUR] ID...", "Poll cloud agents and resume ended turns until interrupted.", "keepalive worker", "idempotent", []schemaArg{{Name: "--interval", Type: "duration", Description: "poll interval (default 10m)"}, {Name: "ID", Type: "string[]", Description: "session IDs or names"}})
	addCommand((*App).info, "info", "Show the local version, backends, profiles and session count.", "-o json info", read, nil, str("version"), integer("sessions"), stringsField("backends"), stringsField("profiles"))
	work := func(op string) handler {
		return func(a *App, ctx context.Context, args []string) error { return a.workFiles(ctx, op, args) }
	}
	addCommand(work("top"), "top [ID]", "Show processes by CPU use without command arguments.", "top worker", read, id)
	addCommand(work("diff"), "diff [ID]", "Show tracked changes in the Gauntlet checkout since launch.", "diff review", read, id)
	dest := schemaArg{Name: "DEST", Type: "path", Description: "new local directory"}
	addCommand(work("artifacts"), "artifacts ls ID | artifacts pull ID DEST", "List or copy the script's artifacts/ directory.", "artifacts ls worker", write, []schemaArg{
		{Name: "ACTION", Type: "string", Enum: []string{"ls", "pull"}, Description: "list or retrieve"}, idArg, dest,
	})
	addCommand(work("export"), "export ID DEST", "Copy the script's artifacts/ directory to a new local directory.", "export worker ./results", write, []schemaArg{idArg, dest}, str("id"))
}

func stringsField(name string) schemaField {
	return schemaField{Name: name, Type: "array", Items: &schemaItems{Type: "string"}}
}

func (a *App) withTarget(ctx context.Context, args []string, fn func(*session.Session) error) error {
	if len(args) > 1 {
		return usageErrf("expected at most one ID or name")
	}
	return a.withSession(ctx, args, fn)
}

// resolveAll resolves explicit IDs or names once each. A malformed one is a usage error before any
// work. One that names no session goes to missing, and the rest still resolve, like docker rm.
func (a *App) resolveAll(ctx context.Context, ids []string) (targets []*session.Session, missing []error, err error) {
	seen := map[string]bool{}
	for _, id := range ids {
		if id == "" {
			return nil, nil, usageErrf("empty session ID or name")
		}
		s, err := a.resolve(ctx, id)
		if errors.As(err, new(usageError)) {
			return nil, nil, err
		}
		if err != nil {
			if len(ids) > 1 {
				err = fmt.Errorf("%s: %w", id, err) // id passed ValidID or ValidName
			}
			missing = append(missing, err)
			continue
		}
		if !seen[s.ID] {
			seen[s.ID] = true
			targets = append(targets, s)
		}
	}
	return targets, missing, nil
}

// controlAll runs op on several sessions at once and prints the ones that succeeded, in argument order.
func (a *App) controlAll(ctx context.Context, ids []string, op string) error {
	targets, failed, err := a.resolveAll(ctx, ids)
	if err != nil {
		return err
	}
	errs := make([]error, len(targets))
	slots := make(chan struct{}, listProbes)
	var wg sync.WaitGroup
	for i, s := range targets {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			errs[i] = a.control(ctx, s, op)
		})
	}
	wg.Wait()
	results := []map[string]string{}
	for i, s := range targets {
		if errs[i] != nil {
			failed = append(failed, fmt.Errorf("session %s: %w", s.ID, errs[i]))
			continue
		}
		results = append(results, map[string]string{"id": s.ID, "action": op})
		if !a.json {
			fmt.Fprintln(a.Out, s.ID)
		}
	}
	if a.json {
		failed = append(failed, a.emit(map[string]any{"results": results}))
	}
	return errors.Join(failed...)
}

func (a *App) info(_ context.Context, args []string) error {
	if len(args) > 0 {
		return usageErrf("info takes no arguments")
	}
	all, err := a.Store.List()
	if err != nil {
		return err
	}
	if a.json {
		return a.emit(map[string]any{"version": a.Version, "sessions": len(all), "backends": backend.Names(), "profiles": launchProfiles()})
	}
	fmt.Fprintf(a.Out, "Sortie %s\nSessions: %d\nBackends: %s\nProfiles: %s\n", a.Version, len(all), strings.Join(backend.Names(), ", "), strings.Join(launchProfiles(), ", "))
	return nil
}

func (a *App) rename(ctx context.Context, args []string) error {
	if len(args) != 2 || args[0] == "" || !session.ValidName(args[1]) {
		return usageErrf("rename expects ID and a valid NAME")
	}
	s, err := a.resolve(ctx, args[0])
	if err != nil {
		return err
	}
	if err = a.Store.Rename(s.ID, args[1]); err != nil {
		return err
	}
	if a.json {
		return a.emit(map[string]string{"id": s.ID, "name": args[1]})
	}
	fmt.Fprintln(a.Out, s.ID, args[1])
	return nil
}

func (a *App) removalPlan(ids []string) error {
	if a.json {
		return a.emit(map[string]any{"targets": ids})
	}
	for _, id := range ids {
		fmt.Fprintln(a.Out, id)
	}
	return nil
}

func (a *App) topicHelp(kind, name string) error {
	switch kind {
	case "profile":
		if !slices.Contains(launchProfiles(), name) {
			return usageErrf("unknown profile (see sortie profiles)")
		}
		if name == "docker" {
			fmt.Fprintln(a.Out, "Usage: sortie run -d --keep docker\n\nInstall and start Docker Engine on the worker. Use --keep to retain a cloud VM after readiness.\nSee docs/profiles/docker.md")
			return nil
		}
		args := " [ARGS...]"
		help := profileHelp[name]
		if help.description != "" {
			args = ""
			if help.args != "" {
				args = " " + help.args
			}
		}
		fmt.Fprintf(a.Out, "Usage: sortie run [OPTIONS] %s%s\n", name, args)
		if help.description != "" {
			fmt.Fprintf(a.Out, "\n%s\n", help.description)
		}
		env := profileEnvs[name]
		if len(env.required) > 0 {
			fmt.Fprintln(a.Out, "Required keys:", strings.Join(env.required, ", "))
		}
		if len(env.paired) > 0 {
			fmt.Fprintln(a.Out, "Optional together:", strings.Join(env.paired, ", "))
		}
		fmt.Fprintf(a.Out, "Check prerequisites with sortie doctor --profile=%s\nSee docs/profiles/%s.md\n", name, name)
	case "backend":
		if !slices.Contains(backend.Names(), name) {
			return usageErrf("unknown backend (see sortie run --help)")
		}
		opts := map[string]string{"ssh": " --host=user@server", "provider": " --provider=NAME"}[name]
		fmt.Fprintf(a.Out, "Usage: sortie run --backend=%s%s PROFILE [ARGS...]\nCheck with sortie doctor --backend=%s%s\nSee docs/backend/%s.md\n", name, opts, name, opts, name)
	case "rendezvous":
		desc := map[string]string{"ntfy": "post the address to a temporary topic", "gitref": "use a hidden ref in the private repository", "tailnet": "use a Grok TS_AUTHKEY secret and MagicDNS"}[name]
		if desc == "" {
			return usageErrf("unknown rendezvous (see sortie run --help)")
		}
		fmt.Fprintf(a.Out, "Usage: sortie run --rendezvous=%s PROFILE [ARGS...]\nCloud address discovery: %s\nSee docs/rendezvous/%s.md\n", name, desc, name)
	}
	return nil
}

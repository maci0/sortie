package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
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
				"Show machine and workload state and resource inventory without resuming an idle Grok agent.",
				"inspect --format '{{.ID}} {{.Machine}}' worker", "read_only",
				[]schemaArg{idArg, {Name: "--format", Short: "-f", Type: "string", Value: "TEMPLATE", Description: "print the session through a Go template, text mode"}}, fields...)
			break
		}
	}
}

// formatHelp describes --format of ls and inspect.
const formatHelp = "print each session through a Go template, text mode"

type handler func(*App, context.Context, []string) error

var extraHandlers = map[string]handler{}

// idDefaultHelp says which session a command uses when its optional ID is absent.
const idDefaultHelp = "ID defaults to the newest session for the current repo; outside a repo, to the only session if there is just one."

func addCommand(fn handler, usage, summary, example, effects string, args []schemaArg, fields ...schemaField) {
	name, _, _ := strings.Cut(usage, " ")
	extraHandlers[name] = fn
	if !slices.Contains(commandNames, name) {
		commandNames = append(commandNames, name)
	}
	var help strings.Builder
	help.WriteString("Usage: sortie " + usage + "\n\n" + wrapText(summary, 0) + "\n")
	if strings.Contains(usage, "[ID") && slices.ContainsFunc(args, func(arg schemaArg) bool {
		return strings.HasPrefix(arg.Description, idArg.Description) || arg.Description == idsArg.Description
	}) {
		help.WriteString("\n" + wrapText(idDefaultHelp, 0) + "\n")
	}
	for _, arg := range args {
		if strings.HasPrefix(arg.Name, "-") {
			name := arg.Name
			if arg.Short != "" {
				name = arg.Short + ", " + name
			}
			if arg.Type != "boolean" {
				name += "=" + flagValueName(arg)
			}
			desc := arg.Description
			if arg.Default != nil {
				desc += fmt.Sprintf(" (default %v)", arg.Default)
			}
			desc = wrapText(desc, flagDescCol)
			if name = "  " + name; len(name)+2 > flagDescCol {
				name += "\n"
				fmt.Fprintf(&help, "\n%s%*s%s", name, flagDescCol, "", desc)
			} else {
				fmt.Fprintf(&help, "\n%-*s%s", flagDescCol, name, desc)
			}
		}
	}
	cmdUsage[name] = help.String() + "\n  -h, --help           show this help\n\nExample: sortie " + example + "\n"
	errs := sessionErrors
	if slices.Contains([]string{"info", "nomad", "job", "node", "cache", "system", "config", "skill", "manager", "supervisor", "lock", "budget", "mux", "completion", "libvirt", "gpus"}, name) {
		errs = baseErrors
	}
	c := schemaCommand{Name: name, Description: summary, Effects: effects, Args: args, Errors: errs, OutputFields: fields, OutputKind: "data", Cardinality: "single"}
	if len(fields) == 0 {
		c.OutputKind = "opaque"
		c.Cardinality = ""
		c.MediaType = "text/plain"
	} else if slices.Contains([]string{"history", "timeline", "audit", "journal", "archive", "gpus"}, name) {
		c.Cardinality = "bounded"
	}
	if effects == "non_idempotent" {
		c.Extensions = map[string]any{"x-idempotency": summary}
	}
	if name == "events" || name == "stats" || name == "usage" {
		c.OutputKind = "stream"
		c.Cardinality = ""
	}
	schemaCommands = append(schemaCommands, c)
}

func flagValueName(arg schemaArg) string {
	if arg.Value != "" {
		return arg.Value
	}
	switch arg.Type {
	case "duration":
		return "DUR"
	case "integer":
		return "N"
	case "path":
		return "PATH"
	}
	return "VALUE"
}

func init() {
	addCommand((*App).rename, "rename ID NAME", "Change a local session name without changing the machine ID.", "rename worker renderer", "idempotent", []schemaArg{requiredIDArg, {Name: "NAME", Type: "string", Required: true, Description: "new unique name"}}, str("id"), str("name"))
	const read = "read_only"
	const write = "non_idempotent"
	id := []schemaArg{idArg}
	ids := []schemaArg{idsArg}
	for _, action := range []struct{ name, description string }{
		{"start", "Rerun a stopped or completed script on its existing machine."},
		{"stop", "Stop a workload, preserving its machine and files."},
		{"restart", "Stop, then rerun a script on its existing machine."},
		{"resume", "Resume a cloud agent's turn or start a stopped RunPod pod."},
		{"pause", "Pause a Grok agent's turn (no-hold) or stop a RunPod pod to pause GPU billing."},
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
	addCommand((*App).keepalive, "keepalive [--interval DUR] [--no-turn] [--pause] [--git-login] ID...", "Resume ended turns of cloud agents until interrupted: Grok agents within seconds, others at each poll. Falls back to zero-token machine reads if an agent declines or stops holding. With --no-turn, poke Grok VMs via machine reads without starting agent turns (only works while this sortie process stays running on an online host); add --pause to end active turns first, and --git-login to renew the GitHub login of a VM whenever it has expired.", "keepalive worker", "idempotent", []schemaArg{
		{Name: "--interval", Type: "duration", Default: "10m", Description: "time between polls of every session; 5m with --no-turn"},
		{Name: "--no-turn", Type: "boolean", Description: "poke Grok VMs via machine reads without starting agent turns (only works while this sortie process stays running)"},
		{Name: "--pause", Type: "boolean", Description: "with --no-turn: pause active Grok agent turns and mark sessions no-hold first"},
		{Name: "--git-login", Type: "boolean", Description: "with --no-turn: renew a GitHub login that has expired, which starts a short agent turn, see git-login"},
		{Name: "ID", Type: "string[]", Required: true, Description: "session IDs or names"},
	})
	addCommand((*App).info, "info", "Show the local version, backends, profiles and session count.", "-o json info", read, nil, str("version"), integer("sessions"), stringsField("backends"), stringsField("profiles"))
	work := func(op string) handler {
		return func(a *App, ctx context.Context, args []string) error { return a.workFiles(ctx, op, args) }
	}
	addCommand(work("top"), "top [ID]", "Show processes by CPU use without command arguments.", "top worker", read, id)
	addCommand(work("diff"), "diff [ID]", "Show tracked changes in the Gauntlet checkout since launch.", "diff review", read, id)
	dest := schemaArg{Name: "DEST", Type: "path", Description: "new local directory, required for pull"}
	artifactsID := idArg
	artifactsID.Description += "; required for pull"
	addCommand(work("artifacts"), "artifacts ls [ID] | artifacts pull ID DEST", "List or copy the script's artifacts/ directory.", "artifacts ls worker", write, []schemaArg{
		{Name: "ACTION", Type: "string", Required: true, Enum: []string{"ls", "pull"}, Description: "list or retrieve"}, artifactsID, dest,
	})
	addCommand(work("export"), "export ID DEST", "Copy the script's artifacts/ directory to a new local directory.", "export worker ./results", write, []schemaArg{requiredIDArg, {Name: "DEST", Type: "path", Required: true, Description: "new local directory"}}, str("id"))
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

// localID turns a name into its session's ID for commands that read local records. An ID passes
// unchecked: its records outlive the session.
func (a *App) localID(ctx context.Context, id string) (string, error) {
	if id == "" {
		return "", errEmptyID
	}
	if session.ValidID(id) {
		a.audit.touch(id)
		return id, nil
	}
	s, err := a.resolve(ctx, id)
	if err != nil {
		if errors.As(err, new(session.NotFoundError)) {
			err = fmt.Errorf("%w; after removal, use the numeric ID", err)
		}
		return "", err
	}
	return s.ID, nil
}

// resolveAll resolves explicit IDs or names once each. A malformed one is a usage error before any
// work. One that names no session goes to missing, and the rest still resolve, like docker rm.
func (a *App) resolveAll(ctx context.Context, ids []string) (targets []*session.Session, missing []error, err error) {
	seen := map[string]bool{}
	for _, id := range ids {
		if id == "" {
			return nil, nil, errEmptyID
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

func runBounded(n, limit int, fn func(i int)) {
	runBoundedCtx(context.Background(), n, limit, fn)
}

func runBoundedCtx(ctx context.Context, n, limit int, fn func(i int)) {
	if n <= 0 {
		return
	}
	slots := make(chan struct{}, max(1, min(limit, n)))
	var wg sync.WaitGroup
	for i := range n {
		if ctx.Err() != nil {
			break
		}
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			wg.Wait()
			return
		}
		wg.Go(func() {
			defer func() { <-slots }()
			fn(i)
		})
	}
	wg.Wait()
}

// controlAll runs op on several sessions at once and prints the ones that succeeded, in argument order.
func (a *App) controlAll(ctx context.Context, ids []string, op string) error {
	targets, failed, err := a.resolveAll(ctx, ids)
	if err != nil {
		return err
	}
	errs := make([]error, len(targets))
	runBounded(len(targets), listProbes, func(i int) {
		errs[i] = a.control(ctx, targets[i], op)
	})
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

// note tells a person that a listing is empty. It goes to stderr, so scripts still read nothing.
func (a *App) note(text string) {
	if !a.json {
		a.writeErrLocked(text + "\n")
	}
}

// readableSessions lists the sessions and warns about records it cannot read, as ls does. It fails when
// it can read none.
func (a *App) readableSessions() ([]*session.Session, error) {
	all, err := a.Store.List()
	if len(all) > 0 && err != nil {
		a.writeErrLocked(unreadable(err) + "\n")
		err = nil
	}
	return all, err
}

func (a *App) info(_ context.Context, args []string) error {
	if len(args) > 0 {
		return usageErrf("info takes no arguments")
	}
	all, err := a.readableSessions()
	if err != nil {
		return err
	}
	if a.json {
		return a.emit(map[string]any{"version": a.Version, "sessions": len(all), "backends": backend.Names(), "profiles": launchProfiles()})
	}
	const valueCol = len("sessions  ")
	if err := a.printFields([]field{
		{"version", a.Version}, {"sessions", strconv.Itoa(len(all))}, {"backends", strings.Join(backend.Names(), ", ")},
		{"profiles", wrapText(strings.Join(launchProfiles(), ", "), valueCol)},
	}); err != nil {
		return err
	}
	return nil
}

func (a *App) rename(ctx context.Context, args []string) error {
	if len(args) != 2 {
		return usageErrf("rename needs ID NAME")
	}
	if args[0] == "" {
		return errEmptyID
	}
	if !session.ValidName(args[1]) {
		return usageErrf("invalid NAME (%s)", nameRules)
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
	fmt.Fprintf(a.Out, "%s  %s\n", s.ID, args[1])
	return nil
}

func (a *App) removalPlan(ids []string) error {
	if a.json {
		return a.emit(map[string]any{"targets": ids, "dry_run": true})
	}
	for _, id := range ids {
		fmt.Fprintln(a.Out, id)
	}
	return nil
}

// topicNames lists what help TYPE describes, or nil when kind is no topic type.
func topicNames(kind string) []string {
	switch kind {
	case "profile":
		return launchProfiles()
	case "backend":
		return backend.Names()
	case "rendezvous":
		return []string{backend.RendezvousTailcat, backend.RendezvousNtfy, backend.RendezvousGitRef, backend.RendezvousTailnet, backend.RendezvousBoot}
	}
	return nil
}

func (a *App) topicHelp(kind, name string) error {
	switch kind {
	case "profile":
		if !slices.Contains(launchProfiles(), name) {
			return usageErrf("unknown profile%s (see sortie profiles)", didYouMean(name, launchProfiles()))
		}
		usage, about := "[OPTIONS] "+name+" [ARGS...]", profileHelp[name]
		if rule, ok := profileArgs[name]; ok {
			usage = strings.TrimRight("[OPTIONS] "+name+" "+rule.usage, " ")
		}
		if name == "docker" {
			usage = "-d --keep docker"
		}
		env := profileEnvs[name]
		facts := []field{
			{"Required keys", strings.Join(env.required, ", ")}, {"Optional together", strings.Join(env.paired, ", ")},
			{"Check with", "sortie doctor --profile=" + name}, {"Documentation", "docs/profiles/" + name + ".md"},
		}
		return a.printTopic("sortie run "+usage, about, facts)
	case "backend":
		if !slices.Contains(backend.Names(), name) {
			return usageErrf("unknown backend%s (see sortie run --help)", didYouMean(name, backend.Names()))
		}
		about := map[string]string{
			"agy":      "Experimental backend. Antigravity enforces strict agent-environment quotas and declines SSH setup. Opt in with SORTIE_EXPERIMENTAL_AGY=1.",
			"grok":     "Default cloud VM backend (boot rendezvous starts SSH before the agent acts). Use --keep to retain a VM after a script exits, --no-hold for zero hold tokens (keep alive with sortie service, keepalive --no-turn or auto-wake on SSH), and pause/resume to switch modes.",
			"ssh":      "Direct TCP SSH to a server you own (requires host key in ~/.ssh/known_hosts; uses SORTIE_SSH_KEY or ssh-agent). Removal cleans session work and leaves the server running.",
			"provider": "External provider executable sortie-provider-<NAME> on PATH; pass --provider-opt=KEY=VALUE for provider-specific options.",
			"runpod":   "GPU cloud pods via RunPod API (requires RUNPOD_API_KEY and an SSH key). Select GPUs with --gpu (or auto for best value), --gpu-count, --runpod-cloud, --runpod-image, and --runpod-opt. Use pause and resume to stop and restart the pod.",
		}[name]
		opts := map[string]string{"ssh": " --host=user@server", "provider": " --provider=NAME", "runpod": " --gpu=auto"}[name]
		env := ""
		if name == "agy" {
			env = "SORTIE_EXPERIMENTAL_AGY=1 "
		}
		return a.printTopic(env+"sortie run --backend="+name+opts+" PROFILE [ARGS...]", about, []field{
			{"Check with", env + "sortie doctor --backend=" + name + opts}, {"Documentation", "docs/backend/" + name + ".md"},
		})
	case "rendezvous":
		desc := map[string]string{"tailcat": "report the address straight to this machine", "ntfy": "post the address to a temporary topic on ntfy.sh", "gitref": "use a hidden ref in the private repository", "tailnet": "use a Grok TS_AUTHKEY secret and MagicDNS", "boot": "start SSH from the Grok environment and report the address straight to this machine"}[name]
		if desc == "" {
			return usageErrf("unknown rendezvous%s (see sortie run --help)", didYouMean(name, topicNames("rendezvous")))
		}
		return a.printTopic("sortie run --rendezvous="+name+" PROFILE [ARGS...]", "Cloud address discovery: "+desc+".", []field{
			{"Documentation", "docs/rendezvous/" + name + ".md"},
		})
	}
	return nil
}

// printTopic prints the help of a profile, backend or rendezvous.
func (a *App) printTopic(usage, about string, facts []field) error {
	text := "Usage: " + usage + "\n\n"
	if about != "" {
		text += wrapText(about, 0) + "\n\n"
	}
	a.printHelp(text)
	return a.printFields(facts)
}

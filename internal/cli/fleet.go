package cli

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/maci0/sortie/internal/backend"
	"github.com/maci0/sortie/internal/remote"
	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/textbound"
	"github.com/maci0/sortie/internal/vm"
)

type job struct {
	id        string
	run       runFlags
	downloads []transfer
	reconcile bool
	service   string
	index     int
	single    bool // run without --replicas: messages carry no target
}
type outcome struct {
	Target string `json:"target"`
	ID     string `json:"id"`
	Code   int    `json:"exit_code"`
	Output string `json:"output"`
	text   string // Output as a terminal shows it
	dry    bool
	bare   bool // the text preview omits the target
	stream bool // one of a stream of rows, printed without a header
}

var resultsField = schemaField{Name: "results", Type: "array", Items: &schemaItems{Type: "object", Fields: []schemaField{str("target"), str("id"), integer("exit_code"), str("output")}}}

const previewHelp = "preview targets without changing them"

// fleetFields is what fleetResults prints.
var fleetFields = []schemaField{resultsField, boolean("dry_run")}
var parallelArg = schemaArg{Name: "--parallel", Type: "integer", Default: 4, Description: "concurrent workers, 1-32"}
var dryArg = schemaArg{Name: "--dry-run", Type: "boolean", Description: previewHelp}

// previewArg and applyArg belong to actions that preview unless --yes is given.
var previewArg = schemaArg{Name: "--dry-run", Type: "boolean", Description: previewHelp + "; the default without --yes"}
var applyArg = schemaArg{Name: "--yes", Short: "-y", Type: "boolean", Description: "apply; without it, preview"}

var batchActions = []string{"exec", "stats", "wait", "logs", "stop", "start", "restart", "rm"}

func init() {
	addCommand((*App).configCommand, "config validate | config view | config [--file PATH]",
		"Validate or view saved backend configuration. With no action, preview a Compose manifest.",
		"config view", "read_only", []schemaArg{
			{Name: "ACTION", Type: "string", Enum: []string{"validate", "view"}, Description: "saved backend configuration action"},
			{Name: "--file", Short: "-f", Type: "path", Default: "sortie.yaml", Description: "Compose manifest path for the preview"},
		}, str("path"), boolean("exists"), boolean("valid"), schemaField{Name: "config", Type: "object", Nullable: true})
	schemaCommands[len(schemaCommands)-1].Extensions = map[string]any{"x-compose-output": fleetFields}
	addCommand((*App).batch, "batch --label KEY=VALUE [OPTIONS] ACTION [COMMAND...]", "Run exec, stats, wait, logs, stop, start, restart or rm on matching sessions. Logs and stats are snapshots. Put options before exec: everything after it is the command. Removal requires --yes.", "batch --label role=worker --parallel 4 exec -- uptime", "non_idempotent", []schemaArg{
		{Name: "--label", Short: "-l", Type: "string[]", Value: "KEY=VALUE", Required: true, Description: "select sessions with this label, repeatable (all must match)"},
		parallelArg, dryArg,
		{Name: "--yes", Short: "-y", Type: "boolean", Description: "apply rm, which needs it unless --dry-run is given"},
		{Name: "ACTION", Type: "string", Required: true, Enum: batchActions, Description: "operation"},
		{Name: "COMMAND", Type: "string[]", Description: "exec arguments"},
	}, fleetFields...)
	addCommand((*App).compose, "compose [OPTIONS] ACTION [ARGUMENT...]", "Manage Compose services. Use init to create a manifest or config to preview it. Up detaches. Wait downloads results. Other actions include ps, logs, down, scale, restart, events and template. Use watch SERVICE LOCAL REMOTE to sync changes. Use rolling-update SERVICE to preview replacements. Options may precede or follow the action, except those marked after init or after watch.", "compose --yes scale worker=3", "non_idempotent", []schemaArg{
		{Name: "--file", Short: "-f", Type: "path", Default: "sortie.yaml", Description: "manifest path"},
		templateArg, parallelArg, dryArg,
		{Name: "--yes", Short: "-y", Type: "boolean", Description: "apply down, scale or restart, which need it unless --dry-run is given, or rolling-update, which previews without it"},
		{Name: "--follow", Type: "boolean", Default: false, Description: "with events: follow new Compose events instead of exiting after the recorded ones"},
		{Name: "--detach", Short: "-d", Type: "boolean", Description: "with up: accepted for docker compose compatibility; up always detaches"},
		{Name: "--non-interactive", Type: "boolean", Description: "after init: create the manifest without prompts"},
		{Name: "--service", Type: "string", Value: "NAME", Default: "worker", Description: "after init: service name"},
		{Name: "--backend", Type: "string", Value: "NAME", Default: defaultBackend, Description: "after init: backend"},
		{Name: "--profile", Type: "string", Value: "NAME", Default: remote.ProfileShell, Description: "after init: profile"},
		{Name: "--host", Type: "string", Value: "[USER@]HOST[:PORT]", Description: "after init: server for the ssh backend"},
		{Name: "--once", Type: "boolean", Description: "after watch: run one sync pass and exit"},
		{Name: "--interval", Type: "duration", Default: "2s", Description: "after watch: time between passes"},
		{Name: "ACTION", Type: "string", Required: true, Enum: composeActions, Description: "operation"},
		{Name: "ARGUMENT", Type: "string[]", Description: "scale SERVICE=N, restart [SERVICE], rolling-update SERVICE, watch SERVICE LOCAL REMOTE, template save NAME or template ls"},
	}, fleetFields...)
	schemaCommands[len(schemaCommands)-1].Extensions["x-watch-format"] = "ndjson"
}

func (a *App) replicate(ctx context.Context, f runFlags) error {
	if f.replicas > 1 && !f.detach {
		return usageErrf("--replicas needs --detach")
	}
	var jobs []job
	for i := 1; i <= max(1, f.replicas); i++ {
		j := job{run: f, single: f.replicas == 0}
		if f.replicas > 1 && f.name != "" {
			j.run.name = fmt.Sprintf("%s-%d", f.name, i)
			if !session.ValidName(j.run.name) {
				return usageErrf("replica name too long")
			}
		}
		jobs = append(jobs, j)
	}
	limit := cmp.Or(f.parallel, 4)
	if f.dry {
		if err := a.preflightFleet(ctx, jobs, false); err != nil {
			return err
		}
		if err := (&launch{flags: f}).checkLocal(ctx); err != nil {
			return err
		}
		return a.fleetResults(ctx, a.runFleet(ctx, jobs, "run", nil, limit, true, nil), true, "")
	}
	return a.fleet(ctx, jobs, "run", nil, limit, false)
}

func (a *App) batch(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("batch", flag.ContinueOnError)
	var labels []string
	add := func(v string) error {
		labels = append(labels, v)
		return nil
	}
	fs.Func("label", "selector", add)
	fs.Func("l", "short for --label", add)
	limit := fs.Int("parallel", 4, "concurrency")
	yes := fs.Bool("yes", false, "confirm")
	fs.BoolVar(yes, "y", false, "short for --yes")
	dry := fs.Bool("dry-run", false, "preview")
	help, ended, err := a.parseFlagsErrStop(fs, args)
	if help || err != nil {
		return err
	}
	if fs.NArg() == 0 {
		if err := checkParallel(*limit); err != nil {
			return err
		}
		if len(labels) == 0 {
			return usageErrf("batch needs --label KEY=VALUE and an action: %s", orList(batchActions))
		}
		return usageErrf("batch needs an action: %s", orList(batchActions))
	}
	op := fs.Arg(0)
	rest := fs.Args()[1:]
	if !slices.Contains(batchActions, op) {
		if err := checkParallel(*limit); err != nil {
			return err
		}
		return usageErrf("unknown batch action; use %s%s", orList(batchActions), didYouMean(op, batchActions))
	}
	if op == "exec" && !ended && len(rest) > 0 && isFlagArg(rest[0]) && rest[0] != "--" {
		if isHelpToken(rest[0]) {
			a.cmdHelp("batch")
			return nil
		}
		expanded := splitShortFlags(fs, rest[:1])
		name, _, _ := strings.Cut(strings.TrimLeft(expanded[0], "-"), "=")
		if fs.Lookup(name) != nil {
			return usageErrf("put batch options before exec; everything after exec is the command")
		}
	}
	if op != "exec" && !ended { // exec's operands are a command with its own flags
		var help bool
		var err error
		if rest, help, err = a.parseMixed(fs, rest); help || err != nil {
			return err
		}
	}
	if err := checkParallel(*limit); err != nil {
		return err
	}
	var misplaced string
	fs.Visit(func(f *flag.Flag) {
		misplaced = cmp.Or(misplaced, misplacedOption("batch "+op, f.Name, args))
	})
	if misplaced != "" {
		return usageErrf("%s", misplaced)
	}
	var jobs []job
	if len(labels) == 0 {
		return usageErrf("batch needs --label KEY=VALUE")
	}
	if slices.ContainsFunc(labels, func(l string) bool { return !session.ValidLabel(l) }) {
		return usageErrf("--label expects KEY=VALUE")
	}
	if op == "exec" {
		rest = stripDoubleDash(rest)
		if len(rest) == 0 || strings.TrimSpace(strings.Join(rest, " ")) == "" {
			return usageErrf("batch exec needs a command")
		}
	} else if len(rest) > 0 {
		return usageErrf("batch %s takes no arguments; only exec takes a command", op)
	}
	sessions, err := a.Store.List()
	if err != nil {
		return err
	}
	for _, s := range sessions {
		if !slices.ContainsFunc(labels, func(l string) bool { return !slices.Contains(s.Labels, l) }) {
			jobs = append(jobs, job{id: s.ID})
		}
	}
	if op == "rm" && !*yes && !*dry {
		return usageErrf("preview with --dry-run, then use --yes to remove")
	}
	return a.fleet(ctx, jobs, op, rest, *limit, *dry)
}

type service struct {
	GauntletAgent                           string `yaml:"gauntlet_agent"`
	ServiceExtras                           `yaml:",inline"`
	Backend, Host, Provider, Profile, Image string
	GPU                                     string   `yaml:"gpu"`
	GPUCount                                int      `yaml:"gpu_count"`
	RunPodCloud                             string   `yaml:"runpod_cloud"`
	RunPodImage                             string   `yaml:"runpod_image"`
	RunPodOpt                               []string `yaml:"runpod_opt"`
	Args, Upload, Download                  []string
	Labels                                  map[string]string
	Replicas                                *int
	Timeout                                 manifestDuration
	EnvFile                                 string            `yaml:"env_file"`
	ProviderOpts                            map[string]string `yaml:"provider_opts"`
	Reconcile                               bool
}

func (s service) replicas() int {
	if s.Replicas != nil {
		return *s.Replicas
	}
	return 1
}

// jobs plans every known slot for a launch.
func (cfg composeSpec) jobs(state fleetState) ([]job, error) { return cfg.plan(state, true) }

// plan lists every known slot. Without launch it leaves out the local files only a launch needs, so
// running services can still be read, collected and removed after those change.
func (cfg composeSpec) plan(state fleetState, launch bool) ([]job, error) {
	var jobs []job
	total := 0
	seen := map[string]bool{}
	names := slices.Sorted(maps.Keys(cfg.Services))
	if cfg.Relay != nil { // first, so no launch limit starts workers without it
		names = slices.DeleteFunc(names, func(name string) bool { return name == relayService })
		names = append([]string{relayService}, names...)
	}
	for _, name := range names {
		s := cfg.Services[name]
		total += cfg.count(state, name)
		count := max(1, cfg.count(state, name), state.High[name])
		switch {
		case !session.ValidName(name):
			return nil, usageErrf("invalid service name (%s)", nameRules)
		case s.Timeout < 0:
			return nil, usageErrf("%s: timeout expects a nonnegative duration", name)
		case s.replicas() < 0 || s.replicas() > 256:
			return nil, usageErrf("%s: replicas expects 0-256", name)
		case total > 256: // emptied slots do not count
			return nil, usageErrf("the services have more than 256 replicas in total")
		}
		args := []string{"-d", "--name", name, "--label", cfg.project}
		if s.TTL > 0 {
			if len(s.Download) > 0 {
				return nil, usageErrf("ttl cannot remove a service with pending downloads")
			}
			args = append(args, "--ttl="+time.Duration(s.TTL).String())
		} else {
			args = append(args, "--keep")
		}
		if s.Restart != "" {
			args = append(args, "--restart="+s.Restart)
		}
		if s.Workdir != "" {
			args = append(args, "--workdir="+s.Workdir)
		}
		if s.NoHold {
			args = append(args, "--no-hold")
		}
		if s.Profile == "" {
			return nil, usageErrf("%s: profile is required", name)
		}
		for _, kv := range []struct{ k, v string }{
			{"backend", s.Backend}, {"host", s.Host}, {"provider", s.Provider},
			{"gpu", s.GPU}, {"runpod-cloud", s.RunPodCloud}, {"runpod-image", s.RunPodImage},
			{"gauntlet-agent", s.GauntletAgent}, {"image", s.Image}, {"env-file", s.EnvFile},
		} {
			if kv.v != "" {
				args = append(args, "--"+kv.k+"="+kv.v)
			}
		}
		if s.GPUCount != 0 {
			args = append(args, "--gpu-count="+strconv.Itoa(s.GPUCount))
		}
		for _, v := range s.RunPodOpt {
			args = append(args, "--runpod-opt="+v)
		}
		for _, k := range slices.Sorted(maps.Keys(s.ProviderOpts)) {
			args = append(args, "--provider-opt", k+"="+s.ProviderOpts[k])
		}
		for _, k := range slices.Sorted(maps.Keys(s.Labels)) {
			if slices.Contains([]string{"compose", "compose-slot", "compose-replaces"}, k) {
				return nil, usageErrf("%s label is reserved", k)
			}
			args = append(args, "--label", k+"="+s.Labels[k])
		}
		for _, v := range s.Upload {
			args = append(args, "--upload", v)
		}
		// Only a launch checks s.Args (prepareFleet), so down and logs still work.
		f, err := parseRunOptions(append(append(args, "--", s.Profile), s.Args...))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if launch && f.gauntletAgent == "agy" && (count > 1 || s.Versions["microagent"] != "") {
			return nil, usageErrf("%s: agy needs one replica and no microagent version", name)
		}
		if err = s.prepareEnvironment(&f, launch); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if launch {
			if err := checkExperimentalBackend(f.backend); err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
		}
		if _, err = backend.New(f.backend, f.options()); err != nil {
			if !session.KnownBackend(f.backend) {
				return nil, usageErrf("%s: %s%s", name, err, didYouMean(f.backend, backend.Names()))
			}
			return nil, usageErrf("%s: %s", name, err)
		}
		if s.Reconcile && (f.profile == "" || f.profile == remote.ProfileShell) {
			return nil, usageErrf("%s: reconcile requires a script profile", name)
		}
		if launch && cfg.Relay != nil && name == relayService {
			if err := checkRelayMode(s.EnvFile); err != nil {
				return nil, err
			}
		}
		for i := 1; i <= count; i++ {
			j := job{run: f, reconcile: s.Reconcile, service: name, index: i}
			if cfg.Relay != nil && name != relayService {
				j.run.relay = cfg.project
			}
			if s.replicas() > 1 || i > 1 {
				j.run.name = fmt.Sprintf("%s-%d", name, i)
			}
			if seen[j.run.name] || !session.ValidName(j.run.name) {
				return nil, usageErrf("invalid or duplicate service name")
			}
			seen[j.run.name] = true
			j.run.labels = append(slices.Clone(f.labels), "compose-slot="+j.run.name)
			j.run.timeout = time.Duration(s.Timeout)
			for _, v := range s.Download {
				t, err := transferSpec(v, true)
				if err != nil {
					return nil, err
				}
				if s.replicas() > 1 {
					t.local = filepath.Join(t.local, j.run.name)
				} else if i > 1 {
					t.local += "." + j.run.name
				}
				j.downloads = append(j.downloads, t)
			}
			jobs = append(jobs, j)
		}
	}
	return jobs, nil
}

func (a *App) fleet(ctx context.Context, jobs []job, op string, argv []string, limit int, dry bool) error {
	results, err := a.fleetOutcomes(ctx, jobs, op, argv, limit, dry)
	if err != nil {
		return err
	}
	return a.fleetResults(ctx, results, dry, "no matching sessions")
}

func (a *App) fleetOutcomes(ctx context.Context, jobs []job, op string, argv []string, limit int, dry bool) ([]outcome, error) {
	var launches []*launch
	if op == "run" {
		var err error
		if launches, err = a.prepareFleet(ctx, jobs, dry); err != nil {
			return nil, err
		}
	}
	return a.runFleet(ctx, jobs, op, argv, limit, dry, launches), nil
}

func (a *App) prepareFleet(ctx context.Context, jobs []job, dry bool) ([]*launch, error) {
	if len(jobs) == 0 {
		return nil, ctx.Err()
	}
	for _, j := range jobs {
		if j.run.gauntletAgent == "agy" && len(jobs) > 1 {
			return nil, usageErrf("launch an interactive agy review separately")
		}
	}
	if err := checkFleetArgs(jobs); err != nil {
		return nil, err
	}
	if err := a.preflightFleet(ctx, jobs, dry); err != nil {
		return nil, err
	}
	if err := a.checkRelay(ctx, jobs, dry); err != nil || dry {
		return nil, err
	}
	launches := make([]*launch, len(jobs))
	for i, j := range jobs {
		j.run.timeout = 0
		l, err := a.prepare(ctx, j.run)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", fleetTarget(j, i), err)
		}
		launches[i] = l
	}
	return launches, nil
}

func (a *App) runFleet(ctx context.Context, jobs []job, op string, argv []string, limit int, dry bool, launches []*launch) []outcome {
	results := make([]outcome, len(jobs))
	keys := &keySweep{}
	var wg sync.WaitGroup
	queue := make(chan int)
	for range min(limit, len(jobs)) {
		wg.Go(func() {
			for i := range queue {
				j := jobs[i]
				r := &results[i]
				r.ID = j.id
				r.Target = fleetTarget(j, i)
				if dry {
					r.dry = true
					r.bare = j.single && j.run.name == ""
					r.Output = op
					if op == "run" {
						r.Output = fmt.Sprintf("run %s %s", j.run.backend, cmp.Or(j.run.profileName, j.run.profile, "gauntlet"))
					}
					continue
				}
				var buf bytes.Buffer
				writer := textbound.NewBoundedWriter(&buf, 256<<10)
				sub := &App{Store: a.Store, Version: a.Version, Err: a.errWriter(), Out: writer, Now: a.Now, Sleep: a.Sleep, TopicReader: a.TopicReader, keys: keys, audit: a.audit}
				if len(jobs) > 1 {
					sub.target = r.Target
				}
				err := ctx.Err()
				if err == nil {
					if op == "run" {
						l := launches[i]
						launchCtx := ctx
						var cancel context.CancelFunc
						if l.flags.ttl > 0 {
							launchCtx, cancel = context.WithTimeout(ctx, l.flags.ttl)
							l.flags.keep = true
						}
						s, startErr := sub.start(launchCtx, l)
						if startErr == nil {
							r.ID = s.ID
							sub.record(s, "started", nil)
							if l.flags.ttl > 0 || l.flags.supervise {
								startErr = sub.schedule(launchCtx, s, l.flags)
								if startErr == nil {
									sub.registerGuestSupervision(launchCtx, s, l.flags)
								}
							}
						}
						if cancel != nil {
							cancel()
						}
						err = startErr
					} else {
						err = sub.executeJob(ctx, j, op, argv)
					}
				}
				if writer.Err() != nil {
					err = writer.Err()
				}
				if code, ok := errors.AsType[exitCode](err); ok {
					r.Code = int(code)
				} else if err != nil {
					r.Code = 1
					r.Output = textbound.SingleLine(textbound.RedactHome(err.Error()))
					r.text = textbound.Snippet(textbound.RedactHome(errorText(err)))
				}
				if r.Output == "" && op != "run" {
					r.Output = strings.TrimSpace(buf.String())
				}
				if op == "stats" && r.text == "" {
					r.text = statsText(strings.TrimPrefix(r.Output, r.ID))
				}
			}
		})
	}
	for i := range jobs {
		queue <- i
	}
	close(queue)
	wg.Wait()
	return results
}

func fleetTarget(j job, i int) string {
	if j.single {
		return cmp.Or(j.run.name, j.run.profileName, j.run.profile, "gauntlet")
	}
	return cmp.Or(j.run.name, j.id, fmt.Sprintf("replica-%d", i+1))
}

// printOutcomes prints a preview as one line per target, and results as a table. A result of several
// lines, such as a log, goes under its target instead.
func (a *App) printOutcomes(results []outcome) error {
	if len(results) == 0 {
		return nil
	}
	if slices.ContainsFunc(results, func(r outcome) bool { return r.dry }) {
		width := 0
		for _, r := range results {
			width = max(width, utf8.RuneCountInString(cmp.Or(r.Target, r.ID)))
		}
		for _, r := range results {
			text := textbound.SingleLine(r.Output)
			if r.dry {
				text = "would " + text
			}
			if !r.bare {
				text = fmt.Sprintf("%-*s  %s", width, cmp.Or(r.Target, r.ID), text)
			}
			if _, err := fmt.Fprintln(a.Out, text); err != nil {
				return err
			}
		}
		return nil
	}
	if text := outcomeBlocks(results, a.styled(), a.outWidth()); text != "" {
		_, err := io.WriteString(a.Out, text)
		return err
	}
	t := table{head: []string{"TARGET", "ID", "EXIT", "RESULT"}, right: []int{2}, optional: []int{0, 1, 3}, bare: results[0].stream}
	for _, r := range results {
		if r.Target == r.ID { // an unnamed session
			r.Target = ""
		}
		text := strings.TrimPrefix(r.Output, r.ID)
		if a.outWidth() > 0 {
			text = cmp.Or(r.text, text)
		}
		t.add(r.Target, r.ID, strconv.Itoa(r.Code), textbound.SingleLine(strings.TrimSpace(text)))
	}
	return a.printTable(&t)
}

// outcomeBlocks puts each result under its target, or returns "" when every result is one line. Off a
// terminal, where width is 0, an error stays one line.
func outcomeBlocks(results []outcome, styled bool, width int) string {
	text := func(r outcome) string {
		if width > 0 && r.text != "" {
			return r.text
		}
		return r.Output
	}
	if !slices.ContainsFunc(results, func(r outcome) bool { return strings.Contains(text(r), "\n") }) {
		return ""
	}
	var b strings.Builder
	for i, r := range results {
		if i > 0 {
			b.WriteByte('\n')
		}
		head := r.ID
		if r.Target != r.ID {
			head = strings.TrimSpace(r.Target + "  " + r.ID)
		}
		head += "  exit " + strconv.Itoa(r.Code)
		if styled {
			head = paint(styleBold, head)
		}
		b.WriteString(head + "\n")
		for line := range strings.SplitSeq(text(r), "\n") {
			line = strings.TrimRight("  "+textbound.SingleLine(line), " ")
			if r.text != "" {
				line = wrapLines(line, width)
			}
			b.WriteString(line + "\n")
		}
	}
	return b.String()
}

// fleetResults prints the outcome of each target, or the note empty when there are none.
func (a *App) fleetResults(ctx context.Context, results []outcome, dry bool, empty string) error {
	failed := 0
	if len(results) == 0 {
		a.note(empty)
	}
	for _, r := range results {
		if r.Code != 0 {
			failed++
		}
	}
	if !a.json {
		if err := a.printOutcomes(results); err != nil {
			return err
		}
	} else {
		if err := a.emit(map[string]any{"results": results, "dry_run": dry}); err != nil {
			return err
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d operations failed", failed, len(results))
	}
	return nil
}

func (a *App) executeJob(ctx context.Context, j job, op string, args []string) error {
	s, err := a.Store.Load(j.id)
	if err != nil {
		return err
	}
	switch op {
	case "ps":
		return a.status(ctx, s, false)
	case "state":
		st, err := a.readStatus(ctx, s, false)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(a.Out, "%s\t%s\n", st.Machine, st.Run)
		return err
	case "logs":
		return a.logs(ctx, []string{"--follow=false", s.ID})
	case "stats":
		return a.stats(ctx, []string{"--no-stream", s.ID})
	case "exec":
		cmd := strings.Join(args, " ")
		if s.Gauntlet() {
			cmd = "cd " + remote.Path(s.Workdir) + " && " + cmd
		}
		v, err := vm.Dial(ctx, connOf(s))
		if err != nil {
			return err
		}
		defer v.Close()
		return exitCodeForRemote(v.RunCtx(ctx, cmd, nil, a.Out, a.errWriter()))
	case "idle-rm", "rm":
		if op == "idle-rm" {
			if err := a.confirmIdle(ctx, s); err != nil {
				return err
			}
		}
		if len(j.downloads) > 0 {
			if err := a.checkCollection(ctx, s, j.downloads); err != nil {
				return err
			}
		}
		return a.remove(ctx, []string{s.ID})
	case "wait":
		if len(j.downloads) > 0 && a.checkCollection(ctx, s, j.downloads) == nil {
			j.downloads = nil // collected by an earlier wait
		}
		err := a.finishRun(ctx, s, runFlags{timeout: j.run.timeout, downloads: j.downloads})
		if _, ok := errors.AsType[exitCode](err); ok && len(j.downloads) > 0 {
			if saveErr := a.confirmCollection(ctx, s, j.downloads); saveErr != nil {
				return saveErr
			}
			// Checked after the receipt is saved, so a later restart finds it and invalidates it.
			if runErr := confirmSameRun(ctx, s); runErr != nil {
				return errors.Join(runErr, a.invalidateCollection(s))
			}
		}
		return err
	default:
		return a.control(ctx, s, op)
	}
}

// confirmIdle checks that s still reports success, or that an earlier removal already wiped it.
func (a *App) confirmIdle(ctx context.Context, s *session.Session) error {
	r, err := readOperation(filepath.Join(a.journalDir(), s.ID+".json"), s.ID)
	if err != nil {
		return err
	}
	pending := journalMatches(r, s)
	if pending && (r.Phase == opDrained || r.Phase == opReleased) {
		return nil
	}
	state, err := runState(ctx, s)
	if err != nil || state != "exited 0" && !(state == "gone" && pending && r.Phase == opCleaning) {
		return errors.New("idle worker no longer reports a successful exit")
	}
	return nil
}

func (a *App) collectionFile(s *session.Session) string {
	return filepath.Join(a.Store.Dir, s.ID+".collected")
}

// checkCollection reports an error unless the local results still match s's receipt.
func (a *App) checkCollection(ctx context.Context, s *session.Session, downloads []transfer) error {
	sum, err := collectionKey(ctx, downloads)
	if err != nil {
		return err
	}
	receipt, err := readLocalFile(a.collectionFile(s))
	if err != nil || string(receipt) != sum {
		return errors.New("run compose wait to collect all declared downloads before removal")
	}
	return nil
}

func (a *App) invalidateCollection(s *session.Session) error {
	err := os.Remove(a.collectionFile(s))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func collectionKey(ctx context.Context, transfers []transfer) (string, error) {
	h := sha256.New()
	io.WriteString(h, "compose-collection-v2\x00")
	for _, t := range transfers {
		p, err := filepath.Abs(t.local)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(h, "%s\x00%s\x00", p, t.remote)
		if err = pack(ctx, h, p, true); err != nil {
			return "", err
		}
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

// confirmSameRun checks that no restart replaced the run whose results finishRun copied.
func confirmSameRun(ctx context.Context, s *session.Session) error {
	v, err := vm.Dial(ctx, connOf(s))
	if err == nil {
		defer v.Close()
		err = v.RunCtx(ctx, "cd "+qSessionDir(s)+" && [ exit-code -ef .collecting ]", nil, nil, nil)
	}
	if err != nil {
		return fmt.Errorf("session %s may have restarted while its results were copied; run compose wait again: %w", s.ID, err)
	}
	return nil
}

func (a *App) confirmCollection(ctx context.Context, s *session.Session, transfers []transfer) error {
	sum, err := collectionKey(ctx, transfers)
	if err != nil {
		return err
	}
	return textbound.WriteFileAtomic(a.collectionFile(s), []byte(sum), textbound.AtomicWriteOptions{
		Pattern: ".collected-",
	})
}

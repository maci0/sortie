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
	"strings"
	"sync"
	"time"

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
}
type outcome struct {
	Target string `json:"target"`
	ID     string `json:"id"`
	Code   int    `json:"exit_code"`
	Output string `json:"output"`
	dry    bool
}

var resultsField = schemaField{Name: "results", Type: "array", Items: &schemaItems{Type: "object", Fields: []schemaField{str("target"), str("id"), integer("exit_code"), str("output")}}}

// fleetFields is what fleetResults prints.
var fleetFields = []schemaField{resultsField, boolean("dry_run")}
var parallelArg = schemaArg{Name: "--parallel", Type: "integer", Default: 4, Description: "concurrent workers, 1-32"}
var dryArg = schemaArg{Name: "--dry-run", Type: "boolean", Description: "preview targets without running"}

var batchActions = []string{"exec", "stats", "wait", "logs", "stop", "start", "restart", "rm"}

func init() {
	addCommand((*App).configCommand, "config validate | config view | config [--file PATH]",
		"Validate or view saved backend configuration. With no action, preview a Compose manifest.",
		"config view", "read_only", []schemaArg{
			{Name: "ACTION", Type: "string", Enum: []string{"validate", "view"}, Description: "saved backend configuration action"},
			{Name: "--file", Short: "-f", Type: "path", Description: "Compose manifest path for the preview"},
		}, str("path"), boolean("exists"), boolean("valid"), schemaField{Name: "config", Type: "object", Nullable: true})
	schemaCommands[len(schemaCommands)-1].Extensions = map[string]any{"x-compose-output": fleetFields}
	addCommand((*App).batch, "batch --label KEY=VALUE [OPTIONS] ACTION [COMMAND...]", "Run exec, stats, wait, logs, stop, start, restart or rm on matching sessions. Logs and stats are snapshots. Put options before exec: everything after it is the command. Removal requires --yes.", "batch --label role=worker --parallel 4 exec -- uptime", "non_idempotent", []schemaArg{{Name: "--label", Type: "string[]", Required: true, Description: "KEY=VALUE label, repeatable (all must match)"}, parallelArg, dryArg, {Name: "--yes", Short: "-y", Type: "boolean", Description: "confirm removal"}, {Name: "ACTION", Type: "string", Required: true, Enum: batchActions, Description: "operation"}, {Name: "COMMAND", Type: "string[]", Description: "exec arguments"}}, fleetFields...)
	addCommand((*App).compose, "compose [OPTIONS] ACTION [ARGUMENT...]", "Manage Compose services. Use init to create a manifest or config to preview it. Up detaches. Wait downloads results. Other actions include ps, logs, down, scale, restart, events and template. Use watch SERVICE LOCAL REMOTE to sync changes. Use rolling-update SERVICE to preview replacements. Options may precede or follow the action, except those marked after init or after watch.", "compose --yes scale worker=3", "non_idempotent", []schemaArg{{Name: "--file", Short: "-f", Type: "path", Description: "manifest path (default sortie.yaml)"}, templateArg, parallelArg, dryArg, {Name: "--yes", Short: "-y", Type: "boolean", Description: "confirm down, scale, restart or rolling-update"}, {Name: "--follow", Type: "boolean", Description: "with events: follow new Compose events (default false: print recorded events and exit)"},
		{Name: "--non-interactive", Type: "boolean", Description: "after init: create the manifest without prompts"},
		{Name: "--service", Type: "string", Description: "after init: service name (default worker)"},
		{Name: "--backend", Type: "string", Description: "after init: backend (default grok)"},
		{Name: "--profile", Type: "string", Description: "after init: profile (default shell)"},
		{Name: "--host", Type: "string", Description: "after init: SSH host"},
		{Name: "--once", Type: "boolean", Description: "after watch: run one sync pass and exit"},
		{Name: "--interval", Type: "duration", Description: "after watch: delay between passes (default 2s)"}, {Name: "ACTION", Type: "string", Required: true, Enum: composeActions, Description: "operation"}, {Name: "ARGUMENT", Type: "string[]", Description: "scale SERVICE=N, restart [SERVICE], template save NAME or template ls"}, {Name: "-d", Type: "boolean", Description: "detach on up (default)"}}, fleetFields...)
}

func (a *App) replicate(ctx context.Context, f runFlags) error {
	if (!f.dry || f.replicas > 1) && !f.detach {
		return usageErrf("replicas require -d and no foreground options")
	}
	var jobs []job
	for i := 1; i <= max(1, f.replicas); i++ {
		j := job{run: f}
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
	fs.Func("label", "selector", func(v string) error {
		labels = append(labels, v)
		return nil
	})
	limit := fs.Int("parallel", 4, "concurrency")
	yes := fs.Bool("yes", false, "confirm")
	fs.BoolVar(yes, "y", false, "short for --yes")
	dry := fs.Bool("dry-run", false, "preview")
	if help, err := a.parseFlagsErr(fs, args); help || err != nil {
		return err
	}
	if *limit < 1 || *limit > 32 || fs.NArg() == 0 {
		return usageErrf("batch needs --label KEY=VALUE, an action (exec, stats, wait, logs, stop, start, restart or rm) and --parallel 1-32")
	}
	op := fs.Arg(0)
	rest := fs.Args()[1:]
	if op == "exec" && len(rest) > 0 && isFlagArg(rest[0]) {
		name, _, _ := strings.Cut(strings.TrimLeft(rest[0], "-"), "=")
		if fs.Lookup(name) != nil {
			return usageErrf("put batch options before exec; everything after exec is the command")
		}
	}
	if op != "exec" { // exec's operands are a command with its own flags
		var help bool
		var err error
		if rest, help, err = a.parseMixed(fs, rest); help || err != nil {
			return err
		}
		if *limit < 1 || *limit > 32 {
			return usageErrf("--parallel expects 1-32")
		}
	}
	var jobs []job
	if len(labels) == 0 || slices.ContainsFunc(labels, func(l string) bool { return !session.ValidLabel(l) }) {
		return usageErrf("batch requires --label KEY=VALUE")
	}
	if !slices.Contains(batchActions, op) {
		return usageErrf("unknown batch action")
	}
	rest = stripDoubleDash(rest)
	if (op == "exec") != (len(rest) > 0) {
		return usageErrf("only exec takes and requires a command")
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
	ServiceExtras                           `yaml:",inline"`
	Backend, Host, Provider, Profile, Image string
	Args, Upload, Download                  []string
	Labels                                  map[string]string
	Replicas                                int
	Timeout                                 time.Duration
	EnvFile                                 string `yaml:"env_file"`
	Reconcile                               bool
}

func manifest(file string) ([]job, error) {
	cfg, err := readCompose(file)
	if err != nil {
		return nil, err
	}
	return cfg.jobs(fleetState{})
}

func (cfg composeSpec) jobs(state fleetState) ([]job, error) {
	var jobs []job
	seen := map[string]bool{}
	for _, name := range slices.Sorted(maps.Keys(cfg.Services)) {
		s := cfg.Services[name]
		count := max(1, cfg.count(state, name), state.High[name])
		if !session.ValidName(name) || s.Replicas < 0 || s.Replicas > 256 || s.Timeout < 0 || len(jobs)+count > 256 {
			return nil, usageErrf("invalid name, timeout or replica count (max 256 total)")
		}
		args := []string{"-d", "--name", name, "--label", cfg.project}
		if s.TTL > 0 {
			if len(s.Download) > 0 {
				return nil, usageErrf("ttl cannot remove a service with pending downloads")
			}
			args = append(args, "--ttl="+s.TTL.String())
		} else {
			args = append(args, "--keep")
		}
		if s.Restart != "" {
			args = append(args, "--restart="+s.Restart)
		}
		if s.Workdir != "" {
			args = append(args, "--workdir="+s.Workdir)
		}
		for k, v := range map[string]string{"backend": s.Backend, "host": s.Host, "provider": s.Provider, "image": s.Image, "env-file": s.EnvFile} {
			if v != "" {
				args = append(args, "--"+k+"="+v)
			}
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
		f, err := parseRunFlags(append(append(args, "--", s.Profile), s.Args...))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if err = s.prepareEnvironment(&f); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if _, err = backend.New(f.backend, f.options()); err != nil {
			return nil, usageErrf("%s: %s", name, err)
		}
		if s.Reconcile && (f.profile == "" || f.profile == remote.ProfileShell) {
			return nil, usageErrf("%s: reconcile requires a script profile", name)
		}
		for i := 1; i <= count; i++ {
			j := job{run: f, reconcile: s.Reconcile, service: name, index: i}
			if s.Replicas > 1 || i > 1 {
				j.run.name = fmt.Sprintf("%s-%d", name, i)
			}
			if seen[j.run.name] || !session.ValidName(j.run.name) {
				return nil, usageErrf("invalid or duplicate service name")
			}
			seen[j.run.name] = true
			j.run.labels = append(slices.Clone(f.labels), "compose-slot="+j.run.name)
			j.run.timeout = s.Timeout
			for _, v := range s.Download {
				t, err := transferSpec(v, true)
				if err != nil {
					return nil, err
				}
				if s.Replicas > 1 {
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
	if err := a.preflightFleet(ctx, jobs, dry); err != nil || dry {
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
					r.Output = op
					if op == "run" {
						r.Output = fmt.Sprintf("run %s %s", j.run.backend, cmp.Or(j.run.profile, "gauntlet"))
					}
					continue
				}
				var buf bytes.Buffer
				writer := textbound.NewBoundedWriter(&buf, 256<<10)
				sub := &App{Store: a.Store, Version: a.Version, Err: a.errWriter(), Out: writer, Now: a.Now, Sleep: a.Sleep, TopicReader: a.TopicReader}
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
				}
				if r.Output == "" && op != "run" {
					r.Output = strings.TrimSpace(buf.String())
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
	return cmp.Or(j.run.name, j.id, fmt.Sprintf("replica-%d", i+1))
}

// fleetResults prints one row per target, or the note empty when there are none.
func (a *App) fleetResults(ctx context.Context, results []outcome, dry bool, empty string) error {
	failed := 0
	if len(results) == 0 {
		a.note(empty)
	}
	for _, r := range results {
		if r.Code != 0 {
			failed++
		}
		if r.dry && !a.json {
			fmt.Fprintf(a.Out, "%s\twould %s\n", cmp.Or(r.Target, r.ID), r.Output)
		} else if !a.json {
			fmt.Fprintf(a.Out, "%s\t%s\texit=%d\t%s\n", r.Target, r.ID, r.Code, textbound.SingleLine(r.Output))
		}
	}
	if a.json {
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
			state, err := runState(ctx, s)
			if err != nil || state != "exited 0" {
				return errors.New("idle worker no longer reports a successful exit")
			}
		}
		if len(j.downloads) > 0 {
			sum, err := collectionKey(ctx, j.downloads)
			if err != nil {
				return err
			}
			receipt, err := readLocalFile(a.collectionFile(s))
			if err != nil || string(receipt) != sum {
				return errors.New("run compose wait to collect all declared downloads before removal")
			}
		}
		return a.remove(ctx, []string{s.ID})
	case "wait":
		err := a.finishRun(ctx, s, runFlags{timeout: j.run.timeout, downloads: j.downloads})
		if _, ok := errors.AsType[exitCode](err); ok && len(j.downloads) > 0 {
			if saveErr := a.confirmCollection(ctx, s, j.downloads); saveErr != nil {
				return saveErr
			}
		}
		return err
	default:
		return a.control(ctx, s, op)
	}
}

func (a *App) collectionFile(s *session.Session) string {
	return filepath.Join(a.Store.Dir, s.ID+".collected")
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

func (a *App) confirmCollection(ctx context.Context, s *session.Session, transfers []transfer) error {
	sum, err := collectionKey(ctx, transfers)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(a.Store.Dir, ".collected-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.WriteString(sum); err != nil {
		f.Close()
		return err
	}
	if err = errors.Join(f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), a.collectionFile(s))
}

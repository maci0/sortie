package cli

import (
	"context"
	"flag"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/maci0/sortie/internal/session"
)

var templateArg = schemaArg{Name: "--template", Type: "string", Description: "use a saved manifest instead of --file"}

const composeActions = "init, config, up, ps, logs, wait, events, scale, restart, rolling-update, watch, template, down"

func (a *App) compose(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("compose", flag.ContinueOnError)
	file := fs.String("file", "sortie.yaml", "manifest")
	template := fs.String("template", "", "saved manifest")
	parallel := fs.Int("parallel", 4, "concurrency")
	yes := fs.Bool("yes", false, "confirm")
	dry := fs.Bool("dry-run", false, "preview")
	follow := fs.Bool("follow", false, "follow events")
	if help, err := a.parseFlagsErr(fs, args); help || err != nil {
		return err
	}
	if fs.NArg() == 0 || *parallel < 1 || *parallel > 32 {
		return usageErrf("compose needs an action (%s) and --parallel 1-32", composeActions)
	}
	op, rest := fs.Arg(0), fs.Args()[1:]
	if *follow && op != "events" {
		return usageErrf("--follow requires compose events")
	}
	if op == "rolling-update" {
		if fs.NFlag() != 0 {
			return usageErrf("put rolling-update options after the action")
		}
		return a.composeRolling(ctx, rest)
	}
	fileSet, templateSet, otherFlags := false, false, false
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "file":
			fileSet = true
		case "template":
			templateSet = true
		default:
			otherFlags = true
		}
	})
	if op == "init" {
		if templateSet || otherFlags {
			return usageErrf("compose init takes --file and init options")
		}
		return a.composeInit(ctx, *file, rest)
	}
	if op == "template" {
		if *template != "" {
			return usageErrf("template management takes --file, without --template")
		}
		return a.composeTemplate(ctx, *file, rest, *dry)
	}
	if err := a.composeSource(file, *template, fileSet); err != nil {
		return err
	}
	if op == "watch" {
		if otherFlags {
			return usageErrf("compose watch takes --file or --template and watch options")
		}
		return a.composeWatch(ctx, *file, rest)
	}
	switch op {
	case "scale":
		if len(rest) != 1 {
			return usageErrf("scale expects SERVICE=N")
		}
	case "restart":
		if len(rest) > 1 {
			return usageErrf("restart expects at most one service")
		}
	case "up":
		if len(rest) > 0 && !slices.Equal(rest, []string{"-d"}) {
			return usageErrf("up accepts only -d")
		}
	case "config", "ps", "logs", "wait", "down", "events":
		if len(rest) > 0 {
			return usageErrf("unexpected Compose arguments")
		}
	default:
		return usageErrf("unknown Compose action; use one of %s", composeActions)
	}
	if slices.Contains([]string{"down", "scale", "restart"}, op) && !*yes && !*dry {
		return usageErrf("preview with --dry-run, then use --yes to apply")
	}
	cfg, err := readCompose(*file)
	if err != nil {
		return err
	}
	if op == "events" {
		return a.composeEvents(ctx, cfg, *follow)
	}
	st, err := a.readFleetState(cfg)
	if err != nil {
		return err
	}
	if !*dry && (op == "up" || op == "scale") {
		check := st
		service := ""
		if op == "scale" {
			var count int
			service, count, err = cfg.parseScale(rest[0])
			if err != nil {
				return err
			}
			check.Desired[service] = count
		}
		jobs, err := cfg.jobs(check)
		if err != nil {
			return err
		}
		jobs = slices.DeleteFunc(jobs, func(j job) bool { return !cfg.active(check, j) || service != "" && j.service != service })
		if err = a.preflightFleet(ctx, jobs, true); err != nil {
			return err
		}
	}
	if !*dry && slices.Contains([]string{"up", "scale", "restart", "down"}, op) {
		unlock, err := a.lockFleet(cfg)
		if err != nil {
			return err
		}
		defer unlock()
		st, err = a.readFleetState(cfg)
		if err != nil {
			return err
		}
	}
	if op == "scale" {
		return a.composeScale(ctx, cfg, st, rest[0], *parallel, *dry)
	}
	jobs, err := cfg.jobs(st)
	if err != nil {
		return err
	}
	if op == "up" || op == "config" {
		active := slices.DeleteFunc(jobs, func(j job) bool { return !cfg.active(st, j) })
		if op == "config" {
			return a.fleet(ctx, active, "run", nil, *parallel, true)
		}
		return a.composeApply(ctx, cfg, st, active, nil, *parallel, *dry, "")
	}
	sessions, err := a.Store.List()
	if err != nil {
		return err
	}
	selected := []job{}
	current := st.current(sessions)
	if op == "restart" && len(rest) > 0 {
		if _, ok := cfg.Services[rest[0]]; !ok {
			return usageErrf("unknown Compose service")
		}
	}
	for _, j := range jobs {
		if op == "restart" {
			if !cfg.active(st, j) || len(rest) > 0 && j.service != rest[0] {
				continue
			}
			head, ambiguous := reconcileHead(j, current)
			if ambiguous {
				return fmt.Errorf("%s: conflicting worker records", j.run.name)
			}
			if head != nil {
				if !head.Runs() || head.Gauntlet() {
					return usageErrf("%s: restart requires a script profile", j.run.name)
				}
				selected = append(selected, composeSessionJob(j, head))
			}
			continue
		}
		for _, s := range sessions {
			if composeMember(j, s) {
				selected = append(selected, composeSessionJob(j, s))
			}
		}
	}
	if op == "down" {
		if !*dry {
			rememberFleetSessions(cfg, &st, sessions)
			if err := a.saveFleetState(cfg, st); err != nil {
				return err
			}
		}
		op = "rm"
	}
	return a.fleet(ctx, selected, op, nil, *parallel, *dry)
}

func (a *App) composeScale(ctx context.Context, cfg composeSpec, st fleetState, spec string, parallel int, dry bool) error {
	name, n, err := cfg.parseScale(spec)
	if err != nil {
		return err
	}
	previous := cfg.count(st, name)
	st.High[name] = max(st.High[name], previous, n)
	st.Desired[name] = n
	delete(st.Idle, name)
	delete(st.AutoZero, name)
	jobs, err := cfg.jobs(st)
	if err != nil {
		return err
	}
	var active, surplus []job
	for _, j := range jobs {
		if j.service != name {
			continue
		}
		if cfg.active(st, j) {
			active = append(active, j)
			delete(st.Retire, j.run.name)
		} else if j.index <= previous || st.Retire[j.run.name] != "" {
			surplus = append(surplus, j)
		}
	}
	return a.composeApply(ctx, cfg, st, active, surplus, parallel, dry, name)
}

func (cfg composeSpec) parseScale(spec string) (string, int, error) {
	name, raw, _ := strings.Cut(spec, "=")
	n, err := strconv.Atoi(raw)
	p := cfg.Pools[name]
	if _, ok := cfg.Services[name]; !ok || err != nil || n < p.Min || n > p.max() {
		return "", 0, usageErrf("scale expects a known SERVICE=N within its pool bounds")
	}
	return name, n, nil
}

func (a *App) composeApply(ctx context.Context, cfg composeSpec, st fleetState, active, surplus []job, parallel int, dry bool, scaled string) error {
	if err := a.preflightFleet(ctx, active, true); err != nil {
		return err
	}
	all, err := a.Store.List()
	if err != nil {
		return err
	}
	var start, remove []job
	current := st.current(all)
	for _, j := range active {
		head, ambiguous := reconcileHead(j, current)
		if ambiguous {
			return fmt.Errorf("%s: conflicting worker records", j.run.name)
		}
		if head == nil {
			start = append(start, restoreSlot(j, all))
		}
	}
	for _, j := range surplus {
		if id := st.Retire[j.run.name]; id != "" {
			if i := slices.IndexFunc(all, func(s *session.Session) bool { return s.ID == id && composeMember(j, s) }); i >= 0 {
				remove = append(remove, composeSessionJob(j, all[i]))
			}
			continue
		}
		head, ambiguous := reconcileHead(j, current)
		if ambiguous {
			return fmt.Errorf("%s: conflicting worker records", j.run.name)
		}
		if head != nil {
			st.rememberRetirement(j, head, all)
			remove = append(remove, composeSessionJob(j, head))
		}
	}
	parallel = min(parallel, cfg.Provisioning.MaxParallel)
	n := cfg.launchBudget(all)
	results := make([]outcome, 0, len(start)+len(remove))
	if scaled != "" {
		results = append(results, outcome{Target: scaled, Output: fmt.Sprintf("desired replicas=%d", st.Desired[scaled])})
	}
	for _, j := range start[min(len(start), n):] {
		results = append(results, outcome{Target: j.run.name, Output: "held: provisioning limit"})
	}
	start = start[:min(len(start), n)]
	launches, err := a.prepareFleet(ctx, start, dry)
	if err != nil {
		return err
	}
	if !dry && (scaled != "" || len(start)+len(remove) != 0) {
		for _, j := range active {
			st.High[j.service] = max(st.High[j.service], j.index)
		}
		rememberFleetSessions(cfg, &st, all)
		if err := a.saveFleetState(cfg, st); err != nil {
			return err
		}
	}
	started := a.runFleet(ctx, start, "run", nil, parallel, dry, launches)
	results = append(results, started...)
	if !slices.ContainsFunc(started, func(r outcome) bool { return r.Code != 0 }) {
		stopped := a.runFleet(ctx, remove, "rm", nil, parallel, dry, nil)
		results = append(results, stopped...)
	}
	return a.fleetResults(ctx, results)
}

func restoreSlot(j job, all []*session.Session) job {
	for _, s := range all {
		if composeMember(j, s) {
			return replacement(j, s)
		}
	}
	return j
}

func (cfg composeSpec) launchBudget(all []*session.Session) int {
	owned := 0
	for _, s := range all {
		if slices.Contains(s.Labels, cfg.project) {
			owned++
		}
	}
	return min(cfg.Provisioning.MaxPerPass, max(0, cfg.Provisioning.MaxSessions-owned))
}

func rememberFleetSessions(cfg composeSpec, st *fleetState, all []*session.Session) {
	for _, s := range all {
		if slices.Contains(s.Labels, cfg.project) {
			st.Sessions[s.ID] = true
		}
	}
}

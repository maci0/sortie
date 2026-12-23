package cli

import (
	"context"
	"flag"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/maci0/sortie/internal/session"
)

var templateArg = schemaArg{Name: "--template", Type: "string", Description: "use a saved manifest instead of --file"}

var composeActions = []string{"init", "config", "up", "ps", "logs", "wait", "events", "scale", "restart", "rolling-update", "watch", "template", "down"}

const noActiveReplicas = "every service is scaled to zero"

func (a *App) compose(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("compose", flag.ContinueOnError)
	file := fs.String("file", "sortie.yaml", "manifest")
	template := fs.String("template", "", "saved manifest")
	parallel := fs.Int("parallel", 4, "concurrency")
	yes := fs.Bool("yes", false, "confirm")
	fs.BoolVar(yes, "y", false, "short for --yes")
	fs.StringVar(file, "f", "sortie.yaml", "short for --file")
	dry := fs.Bool("dry-run", false, "preview")
	follow := fs.Bool("follow", false, "follow events")
	detach := fs.Bool("d", false, "detach on up (default)")
	if help, err := a.parseFlagsErr(fs, args); help || err != nil {
		return err
	}
	if fs.NArg() == 0 || *parallel < 1 || *parallel > 32 {
		return usageErrf("compose needs an action (%s) and --parallel 1-32", strings.Join(composeActions, ", "))
	}
	op, rest := fs.Arg(0), fs.Args()[1:]
	const snapshot = "compose logs prints a snapshot; follow one session with sortie logs -f NAME"
	if i := slices.Index(rest, "-f"); i >= 0 && (i == len(rest)-1 || !manifestArg(rest[i+1])) { // -f is --file here
		switch op {
		case "logs":
			return usageErrf(snapshot)
		case "events":
			return usageErrf("compose reads -f as --file; follow events with sortie compose events --follow")
		}
	}
	own := map[string]func(*App, context.Context, []string) error{
		"init": (*App).composeInit, "watch": (*App).composeWatch, "rolling-update": (*App).composeRolling, "template": (*App).composeTemplate,
	}[op]
	if own == nil {
		var help bool
		var err error
		if rest, help, err = a.parseMixed(fs, rest); help || err != nil {
			return err
		}
		if *parallel < 1 || *parallel > 32 {
			return usageErrf("--parallel expects 1-32")
		}
	}
	if *detach && op != "up" {
		return usageErrf("only compose up accepts -d")
	}
	if *follow && op == "logs" {
		return usageErrf(snapshot)
	}
	if *follow && op != "events" {
		return usageErrf("--follow requires compose events")
	}
	if own != nil { // it parses its own options, after the ones given before the action
		var before []string
		fs.Visit(func(f *flag.Flag) { before = append(before, "--"+f.Name+"="+f.Value.String()) })
		return own(a, ctx, append(before, rest...))
	}
	fileSet := false
	fs.Visit(func(f *flag.Flag) { fileSet = fileSet || f.Name == "file" || f.Name == "f" })
	if err := a.composeSource(file, *template, fileSet); err != nil {
		return err
	}
	switch op {
	case "scale":
		if len(rest) != 1 || !strings.Contains(rest[0], "=") {
			return usageErrf("scale expects SERVICE=N")
		}
	case "restart":
		if len(rest) > 1 {
			return usageErrf("restart expects at most one service")
		}
	case "up":
		if len(rest) > 0 {
			return usageErrf("compose up takes no service names; it starts every service")
		}
	case "config", "ps", "logs", "wait", "down", "events":
		if len(rest) > 0 {
			return usageErrf("unexpected Compose arguments")
		}
	default:
		return usageErrf("unknown Compose action; use one of %s", strings.Join(composeActions, ", "))
	}
	cfg, err := readCompose(*file)
	if err != nil {
		return err
	}
	switch {
	case op == "scale":
		if _, _, err := cfg.parseScale(rest[0]); err != nil {
			return err
		}
	case op == "restart" && len(rest) > 0:
		if _, ok := cfg.Services[rest[0]]; !ok {
			return usageErrf("unknown Compose service")
		}
	}
	if slices.Contains([]string{"down", "scale", "restart"}, op) && !*yes && !*dry {
		return usageErrf("preview with --dry-run, then use --yes to apply")
	}
	if op == "events" {
		return a.composeEvents(ctx, cfg, *follow, *dry)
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
			results, err := a.fleetOutcomes(ctx, active, "run", nil, *parallel, true)
			if err != nil {
				return err
			}
			return a.fleetResults(ctx, results, true, noActiveReplicas)
		}
		return a.composeApply(ctx, cfg, st, active, nil, *parallel, *dry, "")
	}
	sessions, err := a.Store.List()
	if err != nil {
		return err
	}
	selected := []job{}
	current := st.current(sessions)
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

// manifestArg reports whether the word after -f is meant as a manifest: an existing file, a path that
// looks like one and so deserves a missing-file error, or an empty value, which --file refuses.
func manifestArg(word string) bool {
	info, err := os.Stat(word)
	return word == "" || err == nil && !info.IsDir() || strings.ContainsAny(word, "/"+string(os.PathSeparator)) || strings.HasSuffix(word, ".yaml") || strings.HasSuffix(word, ".yml")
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
	empty := "every service already has a session; check them with sortie compose ps"
	if len(active) == 0 {
		empty = noActiveReplicas
	}
	return a.fleetResults(ctx, results, dry, empty)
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

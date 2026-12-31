package cli

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/textbound"
)

var templateArg = schemaArg{Name: "--template", Type: "string", Value: "NAME", Description: "use a saved manifest instead of --file"}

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
	detach := fs.Bool("detach", false, "accepted with up")
	fs.BoolVar(detach, "d", false, "short for --detach")
	help, ended, err := a.parseFlagsErrStop(fs, args)
	if help || err != nil {
		return err
	}
	if fs.NArg() == 0 {
		if err := checkParallel(*parallel); err != nil {
			return err
		}
		return usageErrf("compose needs an action: %s", orList(composeActions))
	}
	op, rest := fs.Arg(0), fs.Args()[1:]
	if !slices.Contains(composeActions, op) {
		if err := checkParallel(*parallel); err != nil {
			return err
		}
		return usageErrf("unknown Compose action; use %s%s", orList(composeActions), didYouMean(op, composeActions))
	}
	const snapshot = "compose logs prints a snapshot; follow one session with sortie logs -f NAME"
	if !ended && !anyHelpArg(rest) && (op == "logs" || op == "events") {
		if badFollowShort(rest) {
			if op == "logs" {
				return usageErrf(snapshot)
			}
			return usageErrf("compose reads -f as --file; follow events with sortie compose events --follow")
		}
	}
	own := map[string]func(*App, context.Context, []string) error{
		"init": (*App).composeInit, "watch": (*App).composeWatch, "rolling-update": (*App).composeRolling, "template": (*App).composeTemplate,
	}[op]
	if own == nil && !ended {
		var help bool
		var err error
		if rest, help, err = a.parseMixed(fs, rest); help || err != nil {
			return err
		}
	}
	if own != nil { // it parses its own options, after the ones given before the action
		if !ended && slices.ContainsFunc(optionsOf("compose", rest), isHelpToken) {
			return own(a, ctx, []string{"--help"})
		}
		var before []string
		fs.Visit(func(f *flag.Flag) {
			dashes := "--"
			if len(f.Name) == 1 {
				dashes = "-"
			}
			before = append(before, dashes+f.Name+"="+f.Value.String())
		})
		if ended {
			rest = append([]string{"--"}, rest...)
		}
		return withHelpHint("compose "+op, own(a, ctx, append(before, rest...)))
	}
	if err := checkParallel(*parallel); err != nil {
		return err
	}
	if *follow && op == "logs" {
		return usageErrf(snapshot)
	}
	misplaced := ""
	fs.Visit(func(f *flag.Flag) {
		if op == "up" && (f.Name == "detach" || f.Name == "d") && !*detach {
			misplaced = "compose up always detaches; follow a service with sortie logs -f NAME"
		}
		misplaced = cmp.Or(misplaced, misplacedOption("compose "+op, f.Name, args))
	})
	if misplaced != "" {
		return usageErrf("%s", misplaced)
	}
	fileSet := flagWasSet(fs, "file", "f")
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
			return usageErrf("compose %s takes no arguments", op)
		}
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
			return usageErrf("unknown Compose service%s", didYouMean(rest[0], slices.Sorted(maps.Keys(cfg.Services))))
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
		var unlock func()
		st, unlock, err = a.lockAndReadFleetState(cfg)
		if err != nil {
			return err
		}
		defer unlock()
	}
	if op == "scale" {
		return a.composeScale(ctx, cfg, st, rest[0], *parallel, *dry)
	}
	launch := op == "up" || op == "config"
	jobs, err := cfg.plan(st, launch)
	if err != nil {
		return err
	}
	if launch {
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
			if !cfg.active(st, j) || len(rest) > 0 && j.service != rest[0] || len(rest) == 0 && cfg.isRelay(j) {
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
		if op == "wait" && cfg.isRelay(j) { // it runs until it is stopped
			continue
		}
		for _, s := range sessions {
			if composeMember(j, s) {
				selected = append(selected, composeSessionJob(j, s))
			}
		}
	}
	if op == "down" {
		if !*dry && len(selected) > 0 {
			rememberFleetSessions(cfg, &st, sessions)
			if err := a.saveFleetState(cfg, st); err != nil {
				return err
			}
		}
		// Workers left behind by a failed removal keep their network.
		relay, workers := cfg.splitRelay(selected)
		results := a.runFleet(ctx, workers, "rm", nil, *parallel, *dry, nil)
		if !anyFailed(results) {
			results = append(results, a.runFleet(ctx, relay, "rm", nil, 1, *dry, nil)...)
		} else if len(relay) > 0 {
			results = append(results, outcome{Target: relayService, ID: relay[0].id, Output: "held: other removals failed"})
		}
		return a.fleetResults(ctx, results, *dry, "no matching sessions")
	}
	if op == "ps" && !a.json && !*dry {
		return a.composeStates(ctx, selected, *parallel)
	}
	return a.fleet(ctx, selected, op, nil, *parallel, *dry)
}

// composeStates is the text form of compose ps: one row per session with its machine and run state.
func (a *App) composeStates(ctx context.Context, jobs []job, limit int) error {
	if len(jobs) == 0 {
		a.note("no matching sessions")
		return ctx.Err()
	}
	results := a.runFleet(ctx, jobs, "state", nil, limit, false, nil)
	t := table{head: []string{"TARGET", "ID", "MACHINE", "RUN"}, state: []int{2, 3}}
	failed := 0
	for _, r := range results {
		machine, run, _ := strings.Cut(r.Output, "\t")
		if r.Code != 0 {
			failed++
			machine, run = "unknown", r.Output
		}
		t.add(r.Target, r.ID, machine, textbound.SingleLine(run))
	}
	if err := errors.Join(a.printTable(&t), ctx.Err()); err != nil {
		return err
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d operations failed", failed, len(results))
	}
	return nil
}

// badFollowShort reports a -f in rest (before "--") that looks like --follow instead of --file.
func badFollowShort(rest []string) bool {
	for i := 0; i < len(rest); i++ {
		arg := rest[i]
		if arg == "--" {
			return false
		}
		if arg == "-f=true" || arg == "-f=false" {
			return true
		}
		if arg == "-f" {
			if i == len(rest)-1 || !manifestArg(rest[i+1]) {
				return true
			}
			i++
		}
	}
	return false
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
	st.High[name] = max(st.High[name], cfg.count(st, name), n)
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
		} else { // also slots above a pool maximum lowered since the last scale
			surplus = append(surplus, j)
		}
	}
	return a.composeApply(ctx, cfg, st, active, surplus, parallel, dry, name)
}

func (cfg composeSpec) parseScale(spec string) (string, int, error) {
	name, raw, _ := strings.Cut(spec, "=")
	if cfg.Relay != nil && name == relayService {
		return "", 0, usageErrf("the relay runs on one machine and cannot be scaled")
	}
	if _, ok := cfg.Services[name]; !ok {
		return "", 0, usageErrf("unknown Compose service%s", didYouMean(name, slices.Sorted(maps.Keys(cfg.Services))))
	}
	if strings.HasPrefix(raw, "+") {
		return "", 0, usageErrf("scale expects SERVICE=N with a whole number N")
	}
	n, err := strconv.Atoi(raw) // out of range, n is the nearest int
	if err != nil && !errors.Is(err, strconv.ErrRange) {
		return "", 0, usageErrf("scale expects SERVICE=N with a whole number N")
	}
	if p := cfg.Pools[name]; n < p.Min || n > p.max() {
		return "", 0, usageErrf("%s: scale expects N within %d-%d", name, p.Min, p.max())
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
		results = append(results, outcome{Target: scaled, Output: fmt.Sprintf("desired replicas: %d", st.Desired[scaled])})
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
	// The relay is first when it starts at all.
	relay, workers := cfg.splitRelay(start)
	n = min(len(relay), len(launches)) // a preview has no launches
	started := a.runFleet(ctx, relay, "run", nil, parallel, dry, launches[:n])
	if anyFailed(started) {
		for _, j := range workers {
			started = append(started, outcome{Target: j.run.name, Output: "held: the relay did not start"})
		}
	} else {
		started = append(started, a.runFleet(ctx, workers, "run", nil, parallel, dry, launches[n:])...)
	}
	results = append(results, started...)
	if !anyFailed(started) {
		stopped := a.runFleet(ctx, remove, "rm", nil, parallel, dry, nil)
		results = append(results, stopped...)
	}
	empty := "every service already has a session; check them with sortie compose ps"
	if len(active) == 0 {
		empty = noActiveReplicas
	}
	return a.fleetResults(ctx, results, dry, empty)
}

func anyFailed(results []outcome) bool {
	return slices.ContainsFunc(results, func(r outcome) bool { return r.Code != 0 })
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

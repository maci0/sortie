package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"slices"
	"strings"

	"github.com/maci0/sortie/internal/remote"
	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/textbound"
)

func (a *App) composeRolling(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("compose rolling-update", flag.ContinueOnError)
	file := fs.String("file", "sortie.yaml", "manifest `path`")
	template := fs.String("template", "", "use the saved manifest `NAME` instead of --file")
	yes := fs.Bool("yes", false, applyArg.Description)
	fs.BoolVar(yes, "y", false, "short for --yes")
	fs.StringVar(file, "f", "sortie.yaml", "short for --file")
	dry := fs.Bool("dry-run", false, previewArg.Description)
	a.setUsage(fs, "sortie compose rolling-update [OPTIONS] SERVICE", "Replace one replica at a time after its replacement passes the service healthcheck. Previews unless --yes is given.\n\nExample: sortie compose rolling-update --yes worker")
	services, help, err := a.parseMixed(fs, args)
	if help || err != nil {
		return err
	}
	if len(services) != 1 {
		return usageErrf("rolling-update expects one service")
	}
	if !session.ValidName(services[0]) {
		return usageErrf("invalid SERVICE (%s)", nameRules)
	}
	apply, err := previewChoice(fs, *yes, *dry)
	if err != nil {
		return err
	}
	fileSet := false
	fs.Visit(func(f *flag.Flag) { fileSet = fileSet || f.Name == "file" || f.Name == "f" })
	if err := a.composeSource(file, *template, fileSet); err != nil {
		return err
	}
	cfg, err := readCompose(*file)
	if err != nil {
		return err
	}
	name := services[0]
	s, ok := cfg.Services[name]
	if !ok {
		return usageErrf("unknown Compose service")
	}
	if s.Labels["rolling"] != "true" || s.Healthcheck == nil || s.Profile == "" || s.Profile == remote.ProfileShell {
		return usageErrf("rolling-update requires a script service with labels.rolling set to \"true\" and a healthcheck")
	}
	if s.TTL != 0 || cfg.Pools[name].IdleAfter != 0 {
		return usageErrf("rolling-update requires a service without ttl or idle_after")
	}

	preview := !apply
	var st fleetState
	if !preview {
		var unlock func()
		st, unlock, err = a.lockAndReadFleetState(cfg)
		if err == nil {
			defer unlock()
		}
	} else {
		st, err = a.readFleetState(cfg)
	}
	if err != nil {
		return err
	}
	jobs, err := cfg.jobs(st)
	if err != nil {
		return err
	}
	jobs = slices.DeleteFunc(jobs, func(j job) bool { return j.service != name || !cfg.active(st, j) })
	if len(jobs) == 0 || len(jobs) > cfg.Provisioning.MaxPerPass {
		return errors.New("rolling-update requires at least one active replica and room for all replacements in max_per_pass")
	}
	all, err := a.Store.List()
	if err != nil {
		return err
	}
	if cfg.launchBudget(all) == 0 {
		return errors.New("rolling-update requires one spare session in max_sessions")
	}
	current := st.current(all)
	var old []*session.Session
	var next []job
	results := make([]outcome, 0, len(jobs))
	for _, j := range jobs {
		head, ambiguous := reconcileHead(j, current)
		if ambiguous || head == nil || !head.Runs() || head.Gauntlet() || head.Addr == "" {
			return fmt.Errorf("%s: rolling-update requires one addressed script session and no ambiguous replacement", j.run.name)
		}
		for _, member := range all {
			if composeMember(j, member) && head.Name == rollingJob(j, member.ID).run.name && member.ID != head.ID {
				return fmt.Errorf("%s: resolve the retained predecessor %s before rolling again", j.run.name, member.ID)
			}
		}
		old = append(old, head)
		next = append(next, rollingJob(j, head.ID))
		results = append(results, outcome{Target: j.run.name, ID: head.ID, Output: "launch replacement, check readiness, remove predecessor"})
	}
	launches, err := a.prepareFleet(ctx, next, preview)
	if err != nil {
		return err
	}
	if preview {
		return a.fleetResults(ctx, results, true, "")
	}

	rememberFleetSessions(cfg, &st, all)
	for i, l := range launches {
		// Earlier rollouts can still reference removed IDs in compose-replaces.
		l.reservedIDs = st.Sessions
		r := &results[i]
		err := a.rollSlot(ctx, cfg, st, l, jobs[i], old[i], all, r)
		if err != nil {
			r.Code, r.Output = 1, textbound.RedactHome(err.Error())
			return a.fleetResults(ctx, results[:i+1], false, "")
		}
	}
	return a.fleetResults(ctx, results, false, "")
}

const rollingPrefix = "rolling-"

func rollingJob(j job, predecessor string) job {
	key := replacement(j, &session.Session{ID: predecessor}).run.name
	j.run.name = rollingPrefix + strings.TrimPrefix(key, "replacement-")
	return j
}

func (a *App) rollSlot(ctx context.Context, cfg composeSpec, st fleetState, l *launch, slot job, old *session.Session, all []*session.Session, result *outcome) error {
	// Keep both slot records unlinked until start has passed the configured readiness check.
	s, err := a.start(ctx, l)
	if err != nil {
		return fmt.Errorf("replacement launch or readiness failed: %w", err)
	}
	result.ID = s.ID
	a.record(s, "started", nil)
	if l.flags.supervise {
		if err := a.schedule(ctx, s, l.flags); err != nil {
			return fmt.Errorf("replacement %s launched but monitor failed: %w", s.ID, err)
		}
	}
	if old.Backend != "ssh" && (old.Addr == s.Addr || old.Agent != "" && old.Agent == s.Agent && old.Backend == s.Backend && old.Provider == s.Provider) {
		return fmt.Errorf("replacement and predecessor %s share a cloud machine identity", old.ID)
	}
	// Deleting the predecessor must not make earlier generations eligible again.
	st.retireOlder(slot, old, all)
	if err := a.saveFleetState(cfg, st); err != nil {
		return fmt.Errorf("save rolling-update state: %w", err)
	}
	// The launch no longer holds the session: saving s would bring back a record removed since.
	op, current, err := a.openCleanup(s)
	if err != nil {
		return fmt.Errorf("record ready replacement: %w", err)
	}
	if current == nil {
		return fmt.Errorf("replacement %s was removed, kept predecessor %s", s.ID, old.ID)
	}
	current.Labels = append(slices.Clone(current.Labels), "compose-replaces="+old.ID)
	err = a.Store.Save(current)
	op.unlock()
	if err != nil {
		return fmt.Errorf("record ready replacement: %w", err)
	}
	removed := a.runFleet(ctx, []job{composeSessionJob(slot, old)}, "rm", nil, 1, false, nil)[0]
	if removed.Code != 0 {
		return fmt.Errorf("replacement ready, predecessor %s removal failed: %s", old.ID, removed.Output)
	}
	result.Output = "replacement ready, removed predecessor " + old.ID
	return nil
}

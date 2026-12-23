package cli

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path"
	"time"

	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/textbound"
	"github.com/maci0/sortie/internal/vm"
)

func (a *App) composeWatch(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("compose watch", flag.ContinueOnError)
	file := fs.String("file", "sortie.yaml", "manifest `path`")
	fs.StringVar(file, "f", "sortie.yaml", "short for --file")
	template := fs.String("template", "", "use the saved manifest `NAME` instead of --file")
	interval := durationFlag(fs, "interval", 2*time.Second, "time between sync passes")
	once := fs.Bool("once", false, "run one sync pass and exit")
	a.setUsage(fs, "sortie compose watch [OPTIONS] SERVICE LOCAL REMOTE", "Sync changed files to existing replicas over SSH.\n\nExample: sortie compose watch worker ./src '~/src'")
	operands, help, err := a.parseMixed(fs, args)
	if help || err != nil {
		return err
	}
	if len(operands) != 3 {
		return usageErrf("watch expects SERVICE LOCAL REMOTE")
	}
	name, local, dst := operands[0], operands[1], operands[2]
	if err := checkInterval(*interval); err != nil {
		return err
	}
	intervalSet := false
	fileSet := false
	fs.Visit(func(f *flag.Flag) {
		fileSet = fileSet || f.Name == "file" || f.Name == "f"
		intervalSet = intervalSet || f.Name == "interval"
	})
	if *once && intervalSet {
		return usageErrf("--interval cannot be combined with --once")
	}
	if !session.ValidName(name) {
		return usageErrf("invalid SERVICE (%s)", nameRules)
	}
	if local == "" {
		return usageErrf("watch needs a nonempty LOCAL path")
	}
	if !validSyncPath(dst) {
		return usageErrf("REMOTE expects a remote file or subdirectory")
	}
	if err := a.composeSource(file, *template, fileSet); err != nil {
		return err
	}
	cfg, err := readCompose(*file)
	if err != nil {
		return err
	}
	if _, ok := cfg.Services[name]; !ok {
		return usageErrf("unknown Compose service")
	}
	if _, err := os.Lstat(local); err != nil {
		return textbound.RedactFSErr(err)
	}
	for {
		targets, err := a.composeWatchTargets(cfg, name)
		if err != nil {
			return err
		}
		if len(targets) == 0 {
			return fmt.Errorf("no active sessions for Compose service %s", name)
		}
		results := make([]outcome, 0, len(targets))
		for _, s := range targets {
			r := outcome{Target: s.Name, ID: s.ID}
			n, err := syncWatchSession(ctx, s, local, path.Clean(dst))
			if err != nil {
				r.Code = 1
				r.Output = textbound.SingleLine(textbound.RedactHome(err.Error()))
			} else if *once || n > 0 {
				r.Output = fmt.Sprintf("uploaded %d files", n)
			}
			if r.Output != "" {
				results = append(results, r)
			}
		}
		if len(results) > 0 {
			if err := a.fleetResults(ctx, results, false, ""); err != nil {
				return err
			}
		}
		if *once {
			return ctx.Err()
		}
		if err := a.sleep(ctx, *interval); err != nil {
			return err
		}
	}
}

func (a *App) composeWatchTargets(cfg composeSpec, name string) ([]*session.Session, error) {
	st, err := a.readFleetState(cfg)
	if err != nil {
		return nil, err
	}
	jobs, err := cfg.plan(st, false)
	if err != nil {
		return nil, err
	}
	all, err := a.Store.List()
	if err != nil {
		return nil, err
	}
	current := st.current(all)
	var targets []*session.Session
	for _, j := range jobs {
		if j.service != name || !cfg.active(st, j) || st.Retire[j.run.name] != "" {
			continue
		}
		head, ambiguous := reconcileHead(j, current)
		if ambiguous {
			return nil, fmt.Errorf("%s: conflicting worker records", j.run.name)
		}
		if head != nil && head.Addr != "" {
			targets = append(targets, head)
		}
	}
	return targets, nil
}

func syncWatchSession(ctx context.Context, s *session.Session, local, dst string) (int, error) {
	v, err := vm.Dial(ctx, connOf(s))
	if err != nil {
		return 0, err
	}
	defer v.Close()
	return syncTree(ctx, v, local, dst)
}

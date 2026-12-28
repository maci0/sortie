package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/textbound"
)

func (a *App) composeSource(file *string, template string, fileSet bool) error {
	if template == "" {
		return nil
	}
	if fileSet {
		return usageErrf("--file and --template cannot be combined")
	}
	if !session.ValidName(template) {
		return usageErrf("invalid --template (%s)", nameRules)
	}
	*file = filepath.Join(a.Store.Dir, "templates", template+".yaml")
	if _, err := os.Stat(*file); errors.Is(err, os.ErrNotExist) {
		return errors.New("no saved template with that name; list them with sortie compose template ls")
	}
	return nil
}

func (a *App) composeTemplate(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("compose template", flag.ContinueOnError)
	file := fs.String("file", "sortie.yaml", "manifest `path` to save")
	fs.StringVar(file, "f", "sortie.yaml", "short for --file")
	dry := fs.Bool("dry-run", false, "validate without saving")
	a.setUsage(fs, "sortie compose template [OPTIONS] save NAME | ls", "Save a manifest under a name for --template, or list saved names.\n\nExample: sortie compose template save workers")
	rawArgs := args
	args, help, err := a.parseMixed(fs, args)
	if help || err != nil {
		return err
	}
	dir := filepath.Join(a.Store.Dir, "templates")
	switch {
	case len(args) > 0 && args[0] == "ls":
		if len(args) != 1 {
			return usageErrf("template ls takes no arguments")
		}
		var bad string
		fs.Visit(func(f *flag.Flag) {
			if bad == "" {
				bad = typedFlag(f.Name, rawArgs) + " belongs to compose template save"
			}
		})
		if bad != "" {
			return usageErrf("%s", bad)
		}
		entries, err := os.ReadDir(dir)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		results := []outcome{}
		for _, entry := range entries {
			if name, ok := strings.CutSuffix(entry.Name(), ".yaml"); ok && session.ValidName(name) && entry.Type().IsRegular() {
				results = append(results, outcome{Target: name})
			}
		}
		if !a.json && len(results) > 0 {
			for _, r := range results {
				fmt.Fprintln(a.Out, r.Target)
			}
			return ctx.Err()
		}
		return a.fleetResults(ctx, results, false, "no saved templates")
	case len(args) == 2 && args[0] == "save":
		if !session.ValidName(args[1]) {
			return usageErrf("invalid template NAME (%s)", nameRules)
		}
		cfg, err := readCompose(*file)
		if err != nil {
			return err
		}
		jobs, err := cfg.jobs(newFleetState())
		if err != nil {
			return err
		}
		if err := checkFleetArgs(jobs); err != nil {
			return err
		}
		if err := a.preflightFleet(ctx, jobs, true); err != nil {
			return err
		}
		path := filepath.Join(dir, args[1]+".yaml")
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			if err == nil {
				return errors.New("template name already exists")
			}
			return err
		}
		action := "save template"
		if !*dry {
			if err := publishFleetFile(path, cfg.source, true); err != nil {
				if os.IsExist(err) {
					return errors.New("template name already exists")
				}
				return err
			}
			action = "saved template"
		}
		return a.fleetResults(ctx, []outcome{{Target: args[1], Output: action, dry: *dry}}, *dry, "")
	default:
		return usageErrf("template expects save NAME or ls%s", didYouMean(first(args), []string{"save", "ls"}))
	}
}

func (a *App) composeEvents(ctx context.Context, cfg composeSpec, follow, dry bool) error {
	watcher := eventsDirWatcher{dir: filepath.Join(a.Store.Dir, "events")}
	seen := map[string]bool{}
	headed := false
	for {
		if follow && !watcher.changed(a.now()) {
			if err := a.sleep(ctx, 2*time.Second); err != nil {
				return err
			}
			continue
		}
		st, err := a.readFleetState(cfg)
		if err != nil {
			return err
		}
		sessions, err := a.Store.List()
		if err != nil {
			return err
		}
		results, err := a.composeEventSnapshot(ctx, cfg, st, sessions, seen)
		if err != nil {
			return err
		}
		if !a.json && len(results) > 0 {
			t := table{head: []string{"TIME", "ID", "TARGET", "EVENT"}, bare: headed}
			if !follow {
				t.optional = []int{2}
			}
			headed = true
			for _, r := range results {
				at, action, _ := strings.Cut(r.Output, " ")
				if when, err := time.Parse(time.RFC3339Nano, at); err == nil {
					at = when.UTC().Format(time.RFC3339)
				}
				t.add(at, r.ID, r.Target, action)
			}
			if err := a.printTable(&t); err != nil || !follow {
				return errors.Join(err, ctx.Err())
			}
		} else if !follow || len(results) > 0 {
			if err := a.fleetResults(ctx, results, dry, "no recorded events"); err != nil || !follow {
				return err
			}
		}
		if err := a.sleep(ctx, 2*time.Second); err != nil {
			return err
		}
	}
}

func (a *App) composeEventSnapshot(ctx context.Context, cfg composeSpec, st fleetState, sessions []*session.Session, seen map[string]bool) ([]outcome, error) {
	target := map[string]string{}
	rememberFleetSessions(cfg, &st, sessions)
	for _, s := range sessions {
		target[s.ID] = s.Name
	}
	dir := filepath.Join(a.Store.Dir, "events")
	files, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	results := []outcome{}
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if seen[file.Name()] || !strings.HasSuffix(file.Name(), ".json") {
			continue
		}
		b, err := readLocalFile(filepath.Join(dir, file.Name()))
		if err != nil {
			return nil, err
		}
		var e event
		if err := json.Unmarshal(b, &e); err != nil {
			return nil, fmt.Errorf("invalid lifecycle record: %w", err)
		}
		if !st.Sessions[e.ID] {
			continue
		}
		if _, err := time.Parse(time.RFC3339Nano, e.Time); err != nil || !session.ValidID(e.ID) || textbound.HasControl(e.Action) {
			return nil, errors.New("invalid lifecycle record")
		}
		seen[file.Name()] = true
		r := outcome{Target: target[e.ID], ID: e.ID, Output: e.Time + " " + e.Action}
		if e.Code != nil {
			r.Output += fmt.Sprintf(" exit=%d", *e.Code)
		}
		results = append(results, r)
	}
	return results, nil
}

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/maci0/sortie/internal/backend"
	"github.com/maci0/sortie/internal/github"
	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/textbound"
	"github.com/maci0/sortie/internal/vm"
)

type event struct {
	Time    string         `json:"time"`
	ID      string         `json:"id"`
	Action  string         `json:"action"`
	Backend string         `json:"backend"`
	Profile string         `json:"profile"`
	Code    *int           `json:"exit_code"`
	Usage   *backend.Usage `json:"usage"`
}

func init() {
	for _, cmd := range []string{"events", "history"} {
		f := integer("exit_code")
		f.Nullable = true
		usageFields := []schemaField{
			integer("cache_read_tokens"), integer("cache_write_tokens"), integer("input_tokens"), integer("output_tokens"), integer("total_tokens"),
			optStr("source"), integer("model_steps"), integer("followups"), integer("launch_tokens"), integer("followup_tokens"),
			{Name: "cost_usd", Type: "number"},
			{Name: "cost_per_hour", Type: "number"},
			integer("billed_seconds"),
			{Name: "gpu_cost_usd", Type: "number"},
			{Name: "disk_cost_usd", Type: "number"},
			optStr("gpu"),
			integer("gpu_count"),
			{Name: "account_balance_usd", Type: "number", Nullable: true},
		}
		fields := []schemaField{str("time"), str("id"), str("action"), str("backend"), str("profile"), f,
			{Name: "usage", Type: "object", Nullable: true, Fields: usageFields}}
		if cmd == "history" {
			fields = []schemaField{{Name: "items", Type: "array", Items: &schemaItems{Type: "object", Fields: fields}}}
		}
		args := []schemaArg{{Name: "--since", Type: "duration", Description: "include records from the last DUR"}, {Name: "ID", Type: "string", Description: "optional session ID or name; after removal, only the numeric ID"}}
		usage, summary := cmd+" [--since DUR] [ID]", "Read local lifecycle records, optionally for one session ID or name. After removal, use the numeric ID."
		if cmd == "events" {
			usage = "events [--follow=false] [--since DUR] [ID]"
			summary = "Print lifecycle records and follow new ones. Use --follow=false for one pass. With -o json, print JSON Lines."
			args = append(args, schemaArg{Name: "--follow", Short: "-f", Type: "boolean", Default: true, Description: "keep reading new events"})
		}
		addCommand(func(a *App, ctx context.Context, args []string) error { return a.history(ctx, args, cmd == "events") }, usage, summary, cmd+" --since 1h", "read_only", args, fields...)
	}
	addCommand((*App).recoverRun, "recover --scan | recover ID", "Find untracked Grok agents, connect to the VM of an interrupted cloud launch, or save a reachable workload log without removing the session.", "recover --scan", "idempotent", []schemaArg{{Name: "--scan", Type: "boolean", Description: "list untracked Grok agent IDs"}, {Name: "ID", Type: "string", Description: "session ID or name; required without --scan"}}, stringsField("agents"), optStr("saved"), optStr("connected"))
}

func (a *App) record(s *session.Session, action string, code *int) {
	a.auditAction(s, action, code)
	a.writeEvent(event{ID: s.ID, Action: action, Backend: s.Backend, Profile: s.ProfileName(), Code: code})
}

// recordUsage keeps a usage reading with the lifecycle records, so it outlives the session.
func (a *App) recordUsage(s *session.Session, u backend.Usage) {
	a.writeEvent(event{ID: s.ID, Action: "usage", Backend: s.Backend, Profile: s.ProfileName(), Usage: &u})
}

func (a *App) writeEvent(e event) {
	if a.Store.Dir == "" {
		return
	}
	dir := filepath.Join(a.Store.Dir, "events")
	if err := os.MkdirAll(dir, 0700); err != nil {
		a.writeErrLocked("warning: cannot create event directory\n")
		return
	}
	t := a.now().UTC()
	e.Time = t.Format(time.RFC3339Nano)
	f, err := os.CreateTemp(dir, t.Format("20060102T150405.000000000-")+"*")
	if err == nil {
		defer os.Remove(f.Name())
		err = errors.Join(json.NewEncoder(f).Encode(e), f.Sync(), f.Close())
		if err == nil {
			err = os.Rename(f.Name(), f.Name()+".json")
		}
	}
	if err != nil {
		a.writeErrLocked("warning: could not save lifecycle event\n")
	}
}

const maxEventBytes = 4096

// findEvent walks recorded events from newest to oldest, stopping when match reports done for id.
func (a *App) findEvent(id string, match func(event) bool) {
	dir := filepath.Join(a.Store.Dir, "events")
	files, _ := os.ReadDir(dir) // named by time
	var needle []byte
	if session.ValidID(id) {
		needle = []byte(id)
	}
	var buf [maxEventBytes + 1]byte
	for _, entry := range slices.Backward(files) {
		if !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		f, err := textbound.OpenNoFollowRegular(filepath.Join(dir, entry.Name()))
		if err != nil {
			continue
		}
		n, err := io.ReadFull(f, buf[:])
		f.Close()
		if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
			continue
		}
		if n > maxEventBytes {
			continue
		}
		b := buf[:n]
		if len(needle) > 0 && !bytes.Contains(b, needle) {
			continue
		}
		var e event
		if json.Unmarshal(b, &e) != nil || e.ID != id {
			continue
		}
		if match(e) {
			return
		}
	}
}

// lastUsage returns the newest recorded usage reading for id.
func (a *App) lastUsage(id string) (backend.Usage, bool) {
	var out backend.Usage
	found := false
	a.findEvent(id, func(e event) bool {
		if e.Usage == nil {
			return false
		}
		out, found = *e.Usage, true
		return true
	})
	return out, found
}

// lastExit returns the exit status recorded for the latest run of session id. A later start has none yet.
func (a *App) lastExit(id string) (code int, ok bool) {
	a.findEvent(id, func(e event) bool {
		switch e.Action {
		case "exited":
			if e.Code != nil {
				code, ok = *e.Code, true
				return true
			}
		case "started", "start", "restart":
			return true
		}
		return false
	})
	return code, ok
}

// eventsDirWatcher skips ReadDir calls when dir's ModTime is unchanged within 30s.
type eventsDirWatcher struct {
	dir      string
	lastMod  time.Time
	lastScan time.Time
}

func (w *eventsDirWatcher) changed(now time.Time) bool {
	const fallback = 30 * time.Second
	cur := w.lastMod
	if !w.lastScan.IsZero() && now.Sub(w.lastScan) < fallback {
		if fi, err := os.Stat(w.dir); err == nil {
			cur = fi.ModTime()
		}
		if cur.Equal(w.lastMod) {
			return false
		}
	} else if fi, err := os.Stat(w.dir); err == nil {
		cur = fi.ModTime()
	}
	w.lastMod, w.lastScan = cur, now
	return true
}

// readEvent reads one event record and its time. ok is false for a file that is gone or, after a warning, invalid.
func (a *App) readEvent(path string) (e event, t time.Time, ok bool, err error) {
	f, err := textbound.OpenNoFollowRegular(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			err = nil
		}
		return e, t, false, err
	}
	err = json.NewDecoder(io.LimitReader(f, maxEventBytes)).Decode(&e)
	f.Close()
	t, parseErr := time.Parse(time.RFC3339Nano, e.Time)
	if err != nil || parseErr != nil || !session.ValidID(e.ID) || textbound.HasControl(e.Action+e.Backend+e.Profile) || (e.Usage != nil && (textbound.HasControl(e.Usage.Source) || textbound.HasControl(e.Usage.GPU))) {
		a.writeErrLocked(fmt.Sprintf("warning: skipped invalid event record %s\n", textbound.SingleLine(filepath.Base(path))))
		return e, t, false, nil
	}
	return e, t, true, nil
}

func (a *App) history(ctx context.Context, args []string, follow bool) error {
	name := "history"
	if follow {
		name = "events"
	}
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	stream := follow
	if stream {
		fs.BoolVar(&follow, "follow", true, "continue reading events")
		fs.BoolVar(&follow, "f", true, "short for --follow")
	}
	since := durationFlag(fs, "since", 0, "lookback")
	ids, help, err := a.parseMixed(fs, args)
	if help || err != nil {
		return err
	}
	if *since < 0 {
		return usageErrf("--since expects a nonnegative duration")
	}
	sinceSet := flagWasSet(fs, "since")
	if len(ids) > 1 {
		return usageErrf("%s takes at most one ID or name", name)
	}
	id := ""
	if len(ids) == 1 {
		if id, err = a.localID(ctx, ids[0]); err != nil {
			return err
		}
	}
	dir := filepath.Join(a.Store.Dir, "events")
	cutoff := time.Time{}
	if sinceSet {
		cutoff = a.now().Add(-*since)
	}
	watcher := eventsDirWatcher{dir: dir}
	seen := map[string]bool{}
	items := []event{}
	shown := 0
	rows := table{head: []string{"TIME", "ID", "BACKEND", "PROFILE", "EVENT"}, spare: []int{2, 3}, min: []int{20, 15, 8, 12, len("journal_provision_requested")}}
	for {
		if follow && !watcher.changed(a.now()) {
			if err := a.sleep(ctx, 2*time.Second); err != nil {
				return err
			}
			continue
		}
		files, err := os.ReadDir(dir)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		for _, entry := range files {
			if seen[entry.Name()] || !strings.HasSuffix(entry.Name(), ".json") {
				continue
			}
			seen[entry.Name()] = true
			e, t, ok, err := a.readEvent(filepath.Join(dir, entry.Name()))
			if err != nil {
				return err
			}
			if !ok {
				continue
			}
			if t.Before(cutoff) || id != "" && id != e.ID {
				continue
			}
			shown++
			if a.json {
				if stream {
					if err = a.emit(e); err != nil {
						return err
					}
				} else {
					items = append(items, e)
				}
			} else {
				action := e.Action
				if e.Code != nil {
					action += fmt.Sprintf("  exit=%d", *e.Code)
				}
				if e.Usage != nil {
					reading := formatUsage(*e.Usage)
					if a.outWidth() > 0 { // usage ID shows the rest
						reading = usageSummary(*e.Usage)
					}
					action += "  " + reading
				}
				if err = a.printRow(&rows, t.UTC().Format(time.RFC3339), e.ID, e.Backend, e.Profile, action); err != nil {
					return err
				}
			}
		}
		if !follow {
			if a.json && !stream {
				return a.emit(map[string]any{"items": items})
			}
			if shown == 0 {
				a.note("no recorded events")
			}
			return nil
		}
		if err = a.sleep(ctx, 2*time.Second); err != nil {
			return err
		}
	}
}

func (a *App) recoverRun(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("recover", flag.ContinueOnError)
	scan := fs.Bool("scan", false, "list untracked Grok agents")
	ids, help, err := a.parseMixed(fs, args)
	if help || err != nil {
		return err
	}
	if !*scan && len(ids) == 1 && ids[0] == "" {
		return errEmptyID
	}
	if *scan != (len(ids) == 0) || len(ids) > 1 {
		return usageErrf("recover needs --scan or ID")
	}
	agents := []string{}
	saved := ""
	if *scan {
		all, err := a.Store.List()
		if err != nil {
			return err
		}
		tracked := map[string]bool{}
		for _, s := range all {
			if s.Backend == "grok" {
				tracked[s.Agent] = true
			}
		}
		live, err := grokSortieAgents(ctx)
		if err != nil {
			return err
		}
		for _, ag := range live {
			if !tracked[ag.ID] {
				agents = append(agents, ag.ID)
				if !a.json {
					fmt.Fprintln(a.Out, ag.ID)
				}
			}
		}
		if len(agents) == 0 {
			a.note("no untracked Grok agents")
		}
	} else {
		s, err := a.resolve(ctx, ids[0])
		if err != nil {
			return err
		}
		cloud := false // an external provider could create a second machine
		if s.Agent != "" {
			b, err := recoverBackend(s)
			if err != nil {
				return err
			}
			cloud = b.Cloud()
		}
		interrupted := cloud && s.Addr == ""
		if cloud && !s.Runs() { // the launch or an earlier recover found the address and stopped then
			r, err := readOperation(filepath.Join(a.journalDir(), s.ID+".json"), s.ID)
			if err != nil {
				return err
			}
			interrupted = interrupted || r.Phase == opSetup
		}
		if interrupted {
			if err := a.recoverLaunch(ctx, s.ID); err != nil {
				return err
			}
			if a.json {
				return a.emit(map[string]any{"agents": agents, "saved": nil, "connected": s.ID})
			}
			fmt.Fprintln(a.Out, s.ID)
			return nil
		}
		if !s.Runs() {
			return usageErrf("no log for shell sessions")
		}
		v, err := vm.Dial(ctx, connOf(s))
		if err != nil {
			return err
		}
		defer v.Close()
		dir := filepath.Join(a.Store.Dir, "logs")
		if err = ensureLogDir(dir); err != nil {
			return err
		}
		path := filepath.Join(dir, s.ID+".log")
		if err = a.saveRunLog(ctx, v, dir, path, s); err != nil {
			return err
		}
		if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("the machine has no run log for session %s", s.ID)
		}
		saved = s.ID
		if !a.json {
			fmt.Fprintln(a.Out, "sortie logs --saved", saved)
		}
	}
	if a.json {
		return a.emit(map[string]any{"agents": agents, "saved": optional(saved), "connected": nil})
	}
	return nil
}

// recoverBackend is a var so tests can replace the provider.
var recoverBackend = backendFor

// findVM waits for the address of a VM whose agent runs, and records it.
func (a *App) findVM(ctx context.Context, s *session.Session) error {
	b, err := recoverBackend(s)
	if err != nil {
		return err
	}
	var gh *github.Client
	if s.Rendezvous == backend.RendezvousGitRef {
		token, err := github.TokenCtx(ctx)
		if err != nil {
			return err
		}
		gh = github.New(token).WithNow(a.Now).WithSleep(a.Sleep)
	}
	a.step("looking for the VM of session %s", s.ID)
	if err := b.Provision(ctx, s, backend.Env{Rendezvous: a.rendezvous(s, gh), Log: a.errWriter(), Persist: a.Store.Save, Now: a.Now}); err != nil {
		return err
	}
	return a.Store.Save(s)
}

// recoverLaunch connects to the VM of a cloud launch that ended before the VM's address arrived. The
// launch's options ended with it, so a workload that had yet to start does not.
func (a *App) recoverLaunch(ctx context.Context, id string) error {
	op, r, err := a.lockOperation(id)
	if errors.Is(err, errOperationBusy) {
		return fmt.Errorf("session %s is still launching or being removed", id)
	}
	if err != nil {
		return err
	}
	defer op.unlock()
	s, err := a.Store.Load(id)
	if err != nil {
		return err
	}
	if r.Phase != "" && (r.Phase != opRequested && r.Phase != opSetup || !journalMatches(r, s)) {
		return fmt.Errorf("session %s changed; inspect its state before retrying", id)
	}
	if s.Addr == "" {
		if err := a.findVM(ctx, s); err != nil {
			return launchError(err, s, &launch{})
		}
		if err := op.mark(s, opSetup); err != nil {
			return err
		}
	}
	a.step("connecting to the machine")
	v, err := vm.Dial(ctx, connOf(s))
	if err != nil {
		return err
	}
	defer v.Close()
	if err := v.RunCtx(ctx, cloudMarkerCmd(backend.ConnectedFile), nil, nil, nil); err != nil {
		return err
	}
	if s.Runs() {
		// The journal keeps the launch as unfinished.
		a.step("connected, but the launch ended before it started profile %s: copy out what you need (sortie ssh %[2]s), then sortie rm --force %[2]s and launch again", s.ProfileName(), s.ID)
		return nil
	}
	a.step("connected (sortie ssh %s)", s.ID)
	return op.clear()
}

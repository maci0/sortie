package cli

import (
	"context"
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/maci0/sortie/internal/agent"
	"github.com/maci0/sortie/internal/backend"
	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/textbound"
	"github.com/maci0/sortie/internal/vm"
)

func init() {
	addCommand((*App).reconcile, "reconcile [OPTIONS]", "Preview replacement of workers opted in through Compose. Use --yes to launch and --watch to repeat.", "reconcile --file sortie.yaml --yes --watch", "non_idempotent",
		[]schemaArg{
			{Name: "--file", Short: "-f", Type: "path", Default: "sortie.yaml", Description: "manifest path"},
			templateArg, parallelArg, previewArg, applyArg,
			{Name: "--watch", Type: "boolean", Description: "repeat until interrupted, requires --yes"},
			{Name: "--interval", Type: "duration", Default: "1m", Description: "with --watch: time between passes"},
		}, fleetFields...)
	schemaCommands[len(schemaCommands)-1].Extensions["x-watch-format"] = "ndjson"
}

func (a *App) reconcile(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("reconcile", flag.ContinueOnError)
	file := fs.String("file", "sortie.yaml", "manifest")
	template := fs.String("template", "", "saved manifest")
	limit := fs.Int("parallel", 4, "concurrency")
	yes := fs.Bool("yes", false, "confirm")
	fs.BoolVar(yes, "y", false, "short for --yes")
	fs.StringVar(file, "f", "sortie.yaml", "short for --file")
	dry := fs.Bool("dry-run", false, "preview")
	watch := fs.Bool("watch", false, "repeat")
	interval := durationFlag(fs, "interval", time.Minute, "time between passes")
	extra, help, err := a.parseMixed(fs, args)
	if help || err != nil {
		return err
	}
	if len(extra) != 0 {
		return usageErrf("reconcile takes no arguments; name the manifest with --file")
	}
	if err := checkParallel(*limit); err != nil {
		return err
	}
	if err := checkInterval(*interval); err != nil {
		return err
	}
	if *watch && *dry {
		return usageErrf("--watch cannot be combined with --dry-run")
	}
	if *watch && !*yes {
		return usageErrf("--watch needs --yes")
	}
	apply, err := previewChoice(fs, *yes, *dry)
	if err != nil {
		return err
	}
	preview := !apply
	fileSet := false
	intervalSet := false
	fs.Visit(func(f *flag.Flag) {
		fileSet = fileSet || f.Name == "file" || f.Name == "f"
		intervalSet = intervalSet || f.Name == "interval"
	})
	if intervalSet && !*watch {
		return usageErrf("--interval requires --watch")
	}
	if err := a.composeSource(file, *template, fileSet); err != nil {
		return err
	}
	cfg, err := readCompose(*file)
	if err != nil {
		return err
	}
	var pool *runStatePool
	if *watch {
		pool = newRunStatePool()
		pool.openAgent = a.openAgent
		defer pool.closeAll()
	}
	for {
		err := a.reconcileProjectWith(ctx, cfg, *limit, preview, pool)
		if *watch && errors.Is(err, errProjectLocked) {
			// Another Compose command is changing the project. Read its result on the next pass.
			a.writeErrLocked("warning: skipped a pass: " + textbound.SingleLine(textbound.RedactHome(err.Error())) + "\n")
			err = nil
		}
		if err != nil || !*watch {
			return err
		}
		if err := a.sleep(ctx, *interval); err != nil {
			return err
		}
	}
}

func composeMember(j job, s *session.Session) bool {
	if !slices.Contains(s.Labels, j.run.labels[0]) {
		return false
	}
	for _, label := range s.Labels {
		if slot, ok := strings.CutPrefix(label, "compose-slot="); ok {
			return slot == j.run.name
		}
	}
	return s.Name == j.run.name
}

func composeSessionJob(j job, s *session.Session) job {
	j.id = s.ID
	j.run.name = s.Name
	for _, label := range s.Labels {
		if strings.HasPrefix(label, "compose-replaces=") {
			j.downloads = slices.Clone(j.downloads)
			for i := range j.downloads {
				j.downloads[i].local += "." + s.ID
			}
			break
		}
	}
	return j
}

func reconcileHead(j job, all []*session.Session) (head *session.Session, ambiguous bool) {
	replaced := map[string]bool{}
	for _, s := range all {
		if composeMember(j, s) {
			for _, label := range s.Labels {
				if predecessor, ok := strings.CutPrefix(label, "compose-replaces="); ok {
					replaced[predecessor] = true
				}
			}
		}
	}
	haveMembers := false
	for _, s := range all {
		if !composeMember(j, s) {
			continue
		}
		haveMembers = true
		if replaced[s.ID] {
			continue
		}
		if head != nil {
			return nil, true
		}
		head = s
	}
	return head, haveMembers && head == nil
}

func replacement(j job, s *session.Session) job {
	// Competing passes choose the same name. SaveNew claims it before provisioning.
	key := sha256.Sum256([]byte(j.run.labels[0] + "\x00" + j.run.name + "\x00" + s.ID))
	j.run.name = fmt.Sprintf("replacement-%x", key[:20])
	j.run.labels = append(slices.Clone(j.run.labels), "compose-replaces="+s.ID)
	return j
}

type stateConn struct {
	conn vm.Conn
	v    *vm.VM
	st   *vm.Stream
	ag   *agent.Client
}

func (c *stateConn) close() {
	if c.ag != nil {
		c.ag.Close()
	}
	if c.st != nil {
		c.st.Close()
	}
	c.v.Close()
}

type runStatePool struct {
	mu        sync.Mutex
	conns     map[string]*stateConn
	openAgent func(context.Context, *vm.VM) (*agent.Client, error)
}

func newRunStatePool() *runStatePool {
	return &runStatePool{conns: make(map[string]*stateConn)}
}

func (p *runStatePool) prune(sessions []*session.Session) {
	keep := make(map[string]vm.Conn, len(sessions))
	for _, s := range sessions {
		keep[s.ID] = connOf(s)
	}
	var drop []*stateConn
	p.mu.Lock()
	for id, c := range p.conns {
		if conn, ok := keep[id]; !ok || conn != c.conn {
			drop = append(drop, c)
			delete(p.conns, id)
		}
	}
	p.mu.Unlock()
	for _, c := range drop {
		c.close()
	}
}

func (p *runStatePool) take(id string, conn vm.Conn) *stateConn {
	p.mu.Lock()
	c := p.conns[id]
	if c != nil {
		delete(p.conns, id)
	}
	p.mu.Unlock()
	if c != nil && c.conn != conn {
		c.close()
		return nil
	}
	return c
}

func (p *runStatePool) put(id string, c *stateConn) {
	p.mu.Lock()
	old := p.conns[id]
	p.conns[id] = c
	p.mu.Unlock()
	if old != nil {
		old.close()
	}
}

func (p *runStatePool) closeAll() {
	p.mu.Lock()
	drop := make([]*stateConn, 0, len(p.conns))
	for id, c := range p.conns {
		drop = append(drop, c)
		delete(p.conns, id)
	}
	p.mu.Unlock()
	for _, c := range drop {
		c.close()
	}
}

func (p *runStatePool) state(ctx context.Context, s *session.Session) (string, error) {
	if !s.Runs() {
		return "disabled", nil
	}
	pctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	conn := connOf(s)
	if c := p.take(s.ID, conn); c != nil {
		var state string
		var err error
		if c.ag != nil {
			var rs agent.RunStateResult
			err = c.ag.Call(pctx, "run_state", agent.RunStateParams{Dir: sessionDirPath(s), Target: "=sortie-" + s.ID + ":"}, &rs)
			state = rs.State
		} else {
			state, err = c.st.Call(pctx, "")
		}
		if err == nil {
			p.put(s.ID, c)
			return state, nil
		}
		c.close()
		if pctx.Err() != nil {
			return "", pctx.Err()
		}
	}
	v, err := vm.Probe(pctx, conn)
	if err != nil {
		return "", err
	}
	if p.openAgent != nil && agentEnabled() {
		ag, aerr := p.openAgent(pctx, v)
		if aerr != nil {
			v.Close()
			return "", aerr
		}
		if ag != nil {
			var rs agent.RunStateResult
			err := ag.Call(pctx, "run_state", agent.RunStateParams{Dir: sessionDirPath(s), Target: "=sortie-" + s.ID + ":"}, &rs)
			if err == nil {
				p.put(s.ID, &stateConn{conn: conn, v: v, ag: ag})
				return rs.State, nil
			}
			ag.Close()
			v.Close()
			return "", err
		}
	}
	st, err := v.OpenStream(pctx, runStateSetup(s), runStateBody)
	if err != nil {
		v.Close()
		return "", err
	}
	state, err := st.Call(pctx, "")
	if err == nil {
		p.put(s.ID, &stateConn{conn: conn, v: v, st: st})
		return state, nil
	}
	st.Close()
	v.Close()
	return "", err
}

func reconcileState(ctx context.Context, s *session.Session) (replace bool, reason string) {
	return reconcileStateWith(ctx, s, nil)
}

func reconcileStateWith(ctx context.Context, s *session.Session, pool *runStatePool) (replace bool, reason string) {
	if s.Addr != "" && s.Runs() {
		var st string
		var err error
		if pool != nil {
			st, err = pool.state(ctx, s)
		} else {
			st, err = runState(ctx, s)
		}
		if err == nil {
			if st == "running" {
				return false, "running"
			}
			if raw, ok := strings.CutPrefix(st, "exited "); ok {
				code, err := strconv.Atoi(raw)
				if err == nil && code >= 0 && code <= 255 {
					return true, st
				}
			}
		}
	}
	if s.Agent != "" && (s.Backend == "provider" || s.Backend == "grok") {
		b, err := backendFor(s)
		if err == nil {
			ctx, cancel := context.WithTimeout(ctx, probeTimeout)
			defer cancel()
			if g, ok := b.(interface {
				Prunable(context.Context, *session.Session) (bool, error)
			}); ok {
				if gone, err := g.Prunable(ctx, s); err == nil && gone {
					return true, "machine released"
				}
			} else if st, err := backend.StatusErrOf(ctx, b, s); err == nil && st == backend.Stopped {
				return true, "provider reports stopped"
			}
		}
	}
	return false, "held: worker state unconfirmed"
}

func (a *App) reconcileProject(ctx context.Context, cfg composeSpec, parallel int, preview bool) error {
	return a.reconcileProjectWith(ctx, cfg, parallel, preview, nil)
}

func (a *App) reconcileProjectWith(ctx context.Context, cfg composeSpec, parallel int, preview bool, pool *runStatePool) error {
	st, err := a.readFleetState(cfg)
	if err != nil {
		return err
	}
	jobs, err := cfg.reconcileJobs(st)
	if err != nil {
		return err
	}
	if !preview {
		active := slices.DeleteFunc(slices.Clone(jobs), func(j job) bool { return !cfg.active(st, j) })
		if err := a.preflightFleet(ctx, active, true); err != nil {
			return err
		}
		unlock, err := a.lockFleet(cfg)
		if err != nil {
			return err
		}
		defer unlock()
		st, err = a.readFleetState(cfg)
		if err != nil {
			return err
		}
		jobs, err = cfg.reconcileJobs(st)
		if err != nil {
			return err
		}
	}
	return a.reconcilePassWith(ctx, cfg, st, jobs, parallel, preview, pool)
}

func (cfg composeSpec) reconcileJobs(st fleetState) ([]job, error) {
	jobs, err := cfg.jobs(st)
	if err != nil {
		return nil, err
	}
	jobs = slices.DeleteFunc(jobs, func(j job) bool { return !j.reconcile })
	if len(jobs) == 0 {
		return nil, usageErrf("no services opt in with reconcile: true")
	}
	return jobs, nil
}

type workerState struct {
	replace bool
	reason  string
}

// reconcileStates probes the head of every slot, listProbes at a time: one unreachable machine
// can take minutes.
func (a *App) reconcileStates(ctx context.Context, jobs []job, current []*session.Session) map[string]workerState {
	return a.reconcileStatesWith(ctx, jobs, current, nil)
}

func (a *App) reconcileStatesWith(ctx context.Context, jobs []job, current []*session.Session, pool *runStatePool) map[string]workerState {
	heads := make([]*session.Session, 0, len(jobs))
	for _, j := range jobs {
		if head, _ := reconcileHead(j, current); head != nil {
			heads = append(heads, head)
		}
	}
	if pool != nil {
		pool.prune(heads)
	}
	states := map[string]workerState{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	slots := make(chan struct{}, listProbes)
	for _, head := range heads {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			var w workerState
			if ctx.Err() == nil {
				w.replace, w.reason = reconcileStateWith(ctx, head, pool)
			}
			// A live monitor may still restart a failed worker: replacing it too would run the work twice.
			if w.replace && strings.HasPrefix(w.reason, "exited ") && w.reason != "exited 0" {
				if live, err := startMonitor(filepath.Join(a.Store.Dir, "supervisor", head.ID), false); err == nil && live {
					w = workerState{false, "held: restart monitor is active"}
				}
			}
			mu.Lock()
			states[head.ID] = w
			mu.Unlock()
		})
	}
	wg.Wait()
	return states
}

type workerObservation struct {
	job
	head      *session.Session
	replace   bool
	ambiguous bool
	reason    string
}

func (a *App) reconcilePass(ctx context.Context, cfg composeSpec, st fleetState, jobs []job, parallel int, preview bool) error {
	return a.reconcilePassWith(ctx, cfg, st, jobs, parallel, preview, nil)
}

func (a *App) reconcilePassWith(ctx context.Context, cfg composeSpec, st fleetState, jobs []job, parallel int, preview bool, pool *runStatePool) error {
	active := slices.DeleteFunc(slices.Clone(jobs), func(j job) bool { return !cfg.active(st, j) })
	if err := a.preflightFleet(ctx, active, true); err != nil {
		return err
	}
	all, err := a.Store.List()
	if err != nil {
		return err
	}
	names := make(map[string]bool, len(all))
	for _, s := range all {
		names[s.Name] = true
	}

	current := st.current(all)
	states := a.reconcileStatesWith(ctx, active, current, pool)
	observed := make([]workerObservation, 0, len(active))
	idle := map[string][]string{}
	startedChanged := false
	for _, j := range active {
		if err := ctx.Err(); err != nil {
			return err
		}
		head, ambiguous := reconcileHead(j, current)
		w := workerObservation{job: j, head: head, ambiguous: ambiguous}
		if head != nil {
			startedChanged = startedChanged || !st.Started[j.run.name]
			st.Started[j.run.name] = true
			w.replace, w.reason = states[head.ID].replace, states[head.ID].reason
		}
		if w.reason == "exited 0" {
			idle[j.service] = append(idle[j.service], head.ID)
		} else {
			idle[j.service] = append(idle[j.service], "")
		}
		observed = append(observed, w)
	}

	idleChanged := false
	idling := map[string]bool{}
	for _, name := range slices.Sorted(maps.Keys(idle)) {
		wait := time.Duration(cfg.Pools[name].IdleAfter)
		if wait <= 0 {
			continue
		}
		old := st.Idle[name]
		ids := idle[name]
		if slices.Contains(ids, "") {
			delete(st.Idle, name)
			idleChanged = idleChanged || !old.Since.IsZero()
			continue
		}
		idling[name] = true
		workers := strings.Join(ids, ",")
		now := a.now()
		if old.Workers != workers || old.Since.After(now) {
			st.Idle[name] = idleObservation{Since: now, Workers: workers}
			idleChanged = true
		} else if now.Sub(old.Since) >= wait {
			st.High[name] = max(st.High[name], cfg.count(st, name))
			st.Desired[name] = 0
			st.AutoZero[name] = true
			delete(st.Idle, name)
			idleChanged = true
		}
	}

	results := make([]outcome, len(observed))
	var pending, remove []job
	var indexes []int
	budget := cfg.launchBudget(all)
	for i, w := range observed {
		j := w.job
		r := &results[i]
		r.Target = j.run.name
		if w.head != nil {
			r.ID = w.head.ID
		}
		switch {
		case w.ambiguous:
			r.Output = "held: conflicting worker records"
			continue
		case idling[j.service]:
			r.Output = "held: waiting for idle interval"
			if st.AutoZero[j.service] {
				st.rememberRetirement(j, w.head, all)
				r.Output = "idle pool: scale to zero"
			}
			continue
		case cfg.Pools[j.service].IdleAfter > 0 && w.reason == "exited 0":
			r.Output = "held: idle worker"
			continue
		case w.head == nil:
			r.Output = "create missing worker"
			j = restoreSlot(j, all)
		default:
			r.Output = w.reason
			if !w.replace {
				continue
			}
			j = replacement(j, w.head)
			r.Output = fmt.Sprintf("replace with %s (%s)", j.run.name, w.reason)
		}
		if names[j.run.name] {
			r.Output = "held: session name occupied"
			continue
		}
		slot := w.run.name
		replacing := w.head != nil || st.Started[slot]
		count := st.Attempts[slot]
		if replacing {
			historical := 0
			for _, s := range all {
				// A rolling update is not an automatic attempt.
				if composeMember(w.job, s) && !strings.HasPrefix(s.Name, rollingPrefix) && slices.ContainsFunc(s.Labels, func(l string) bool { return strings.HasPrefix(l, "compose-replaces=") }) {
					historical++
				}
			}
			count = max(count, historical)
			if count >= cfg.Pools[j.service].replacements() {
				r.Output = "held: replacement limit"
				continue
			}
		}
		if len(pending) >= budget {
			r.Output = "held: provisioning limit"
			continue
		}
		if replacing {
			st.Attempts[slot] = count + 1
		}
		if w.head != nil {
			// Removing the predecessor later must not make earlier generations eligible again.
			st.retireOlder(w.job, w.head, all)
		}
		st.Started[slot] = true
		pending = append(pending, j)
		indexes = append(indexes, i)
	}
	for _, j := range jobs {
		if !st.AutoZero[j.service] || cfg.active(st, j) {
			continue
		}
		id := st.Retire[j.run.name]
		for _, s := range all {
			if s.ID == id && composeMember(j, s) {
				remove = append(remove, composeSessionJob(j, s))
			}
		}
	}

	launches, err := a.prepareFleet(ctx, pending, preview)
	if err != nil {
		return err
	}
	if !preview && (idleChanged || startedChanged || len(pending)+len(remove) > 0) {
		for _, j := range active {
			st.High[j.service] = max(st.High[j.service], j.index)
		}
		rememberFleetSessions(cfg, &st, all)
		if err := a.saveFleetState(cfg, st); err != nil {
			return err
		}
	}
	parallel = min(parallel, cfg.Provisioning.MaxParallel)
	if !preview {
		for i, result := range a.runFleet(ctx, pending, "run", nil, parallel, false, launches) {
			r := &results[indexes[i]]
			if result.Code == 0 {
				r.ID = result.ID
				r.Output = "launched " + result.Target
			} else {
				r.Code, r.Output = result.Code, result.Output
			}
		}
	}
	results = append(results, a.runFleet(ctx, remove, "idle-rm", nil, parallel, preview, nil)...)
	return a.fleetResults(ctx, results, preview, "no active replicas to reconcile")
}

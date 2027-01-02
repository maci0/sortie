package cli

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/maci0/sortie/internal/backend"
	"github.com/maci0/sortie/internal/remote"
	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/textbound"
	"github.com/maci0/sortie/internal/vm"
	"golang.org/x/crypto/ssh"
)

// stopGrace is how long stop waits after SIGTERM: k0s drains its worker and resets first.
// A var so tests can shrink it.
var stopGrace = 2 * time.Minute

// opRetry is the restart monitor's start. It yields to a stop with errWorkloadStopped.
const opRetry = "retry"

var errWorkloadStopped = errors.New("workload was stopped")

// stoppedStatus is the exit status of a retry that found a stop.
const stoppedStatus = 75

type waker interface {
	Wake(context.Context, *session.Session) error
}

type pauser interface {
	Pause(context.Context, *session.Session) error
}

func canWake(s *session.Session) bool {
	b, err := wakeBackendFor(s)
	if err != nil {
		return false
	}
	_, ok := b.(waker)
	return ok && s.Agent != ""
}

var wakeBackendFor = backendFor

func (a *App) withWake(ctx context.Context, s *session.Session, raw bool) context.Context {
	b, err := wakeBackendFor(s)
	if err != nil || s.Agent == "" {
		return ctx
	}
	w, ok := b.(waker)
	if !ok {
		return ctx
	}
	lead, nl := "", "\n"
	if raw {
		lead, nl = "\r\n", "\r\n"
	}
	var mu sync.Mutex
	var last time.Time
	return vm.WithWake(ctx, func(wctx context.Context) error {
		now := a.now()
		mu.Lock()
		if !last.IsZero() && now.Sub(last) < 30*time.Second {
			mu.Unlock()
			return errors.New("wake cooldown active")
		}
		last = now
		mu.Unlock()
		pctx, cancel := context.WithTimeout(wctx, probeTimeout)
		defer cancel()
		if err := w.Wake(pctx, s); err != nil {
			return err
		}
		a.auditAction(s, "wake", nil)
		a.writeErrLocked(fmt.Sprintf("%s==> woke Grok VM %s without starting an agent turn; retrying SSH%s", lead, s.ID, nl))
		return nil
	})
}

func (a *App) dialVM(ctx context.Context, s *session.Session) (*vm.VM, error) {
	return vm.Dial(a.withWake(ctx, s, false), connOf(s))
}

func (a *App) control(ctx context.Context, s *session.Session, op string) error {
	if op == "resume" {
		b, err := wakeBackendFor(s)
		if err != nil {
			return err
		}
		r, ok := b.(resumer)
		if !ok {
			return fmt.Errorf("the %s backend cannot resume a session", s.Backend)
		}
		resumed, err := r.Resume(ctx, s)
		if err == nil && resumed {
			if s.Backend == "runpod" {
				if cur, lerr := a.Store.Load(s.ID); lerr == nil {
					cur.Transport = s.Transport
					cur.Addr = s.Addr
					cur.User = s.User
					cur.HostKey = s.HostKey
					if s.CostPerHour > 0 {
						cur.CostPerHour = s.CostPerHour
					}
					if serr := a.Store.Save(cur); serr != nil {
						return serr
					}
				} else if a.Store.Dir != "" {
					if serr := a.Store.Save(s); serr != nil {
						return serr
					}
				}
				if berr := a.reopenBudget(ctx, s); berr != nil {
					a.writeErrLocked(fmt.Sprintf("warning: could not reopen budget for session %s: %s\n", s.ID, textbound.SingleLine(textbound.RedactHome(berr.Error()))))
				}
				a.record(s, "resume", nil)
			} else {
				a.auditAction(s, "resume", nil)
				if s.NoHold {
					if cur, lerr := a.Store.Load(s.ID); lerr == nil && cur.NoHold {
						cur.NoHold = false
						_ = a.Store.Save(cur)
					}
				}
			}
		}
		return err
	}
	if op == "pause" {
		b, err := wakeBackendFor(s)
		if err != nil {
			return err
		}
		p, ok := b.(pauser)
		if !ok {
			return fmt.Errorf("the %s backend cannot pause a session", s.Backend)
		}
		if err := p.Pause(ctx, s); err != nil {
			return err
		}
		if s.Backend == "runpod" {
			if cerr := a.closeBudget(ctx, s); cerr != nil {
				a.writeErrLocked(fmt.Sprintf("warning: could not close budget for session %s: %s\n", s.ID, textbound.SingleLine(textbound.RedactHome(cerr.Error()))))
			}
		} else if cur, lerr := a.Store.Load(s.ID); lerr == nil && !cur.NoHold && cur.Backend == "grok" {
			cur.NoHold = true
			if serr := a.Store.Save(cur); serr != nil {
				return serr
			}
		}
		a.record(s, "pause", nil)
		return nil
	}
	if op == "wake" {
		b, err := wakeBackendFor(s)
		if err != nil {
			return err
		}
		w, ok := b.(waker)
		if !ok {
			return errors.New("this backend cannot wake a VM without an agent turn")
		}
		return w.Wake(ctx, s)
	}
	if !s.Runs() {
		return usageErrf("shell sessions have no workload")
	}
	if s.Gauntlet() && op != "stop" {
		return usageErrf("Gauntlet may have already pushed commits, use a new run")
	}
	if s.Profile == remote.ProfileNomad && s.NomadIP != "" && op != "stop" {
		ip, err := nomadIP("")
		if err != nil {
			return err
		}
		if s.NomadIP != ip {
			return errors.New("managed Nomad address changed; restore the original SORTIE_NOMAD_IP before restarting")
		}
		if err = a.ensureNomad(ctx, ip); err != nil {
			return err
		}
	}
	retry := op == opRetry
	if retry {
		op = "start"
	}
	if op == "start" && !retry || op == "restart" {
		// A removal stops the workload before it wipes the directory: one started in between would be left
		// running on a server without a session. A retrying monitor already holds the lock.
		lock, _, err := a.lockOperation(s.ID)
		if err != nil {
			return err
		}
		defer lock.unlock()
		current, err := a.Store.Load(s.ID)
		if err != nil {
			return err
		}
		if !current.Created.Equal(s.Created) {
			return fmt.Errorf("session %s changed; inspect its state before retrying", s.ID)
		}
	}
	v, err := a.dialVM(ctx, s)
	if err != nil {
		return err
	}
	defer v.Close()
	d := qSessionDir(s)
	// The kernel drops the flock when its holder dies. Without flock, a reboot or SIGKILL leaves the directory.
	// After a lost connection the shell's own message raises SIGPIPE. Only bash runs an EXIT trap for that signal
	// and SIGHUP, so the second trap makes them an exit.
	const busy = "another stop, start or restart of this session is running"
	cmd := "cd " + d + " && command -v tmux >/dev/null && (if command -v flock >/dev/null; then exec 9>|.control.lock || exit 1; " +
		"flock -n 9 || { echo " + remote.Quote(busy) + " >&2; exit 1; }; " +
		"else mkdir .control || { echo " + remote.Quote(busy+"; if none is, remove "+sessionDirPath(s)+"/.control on the machine") + " >&2; exit 1; }; " +
		"trap 'rmdir .control' EXIT; trap 'exit 1' HUP PIPE TERM; fi; "
	if retry {
		cmd += "[ ! -e .stopped ] || exit " + strconv.Itoa(stoppedStatus) + "; "
	}
	if op == "start" {
		cmd += "if tmux has-session -t " + tmuxTarget(s) + " 2>/dev/null && [ ! -f exit-code ]; then echo 'workload still running' >&2; exit 1; fi; "
	}
	cmd += "{ " + stopRunCmd(s) + "; } || exit 1; "
	// After a reboot profile.pid can name an unrelated process. Without both boot IDs it counts as the profile.
	// In a container whose PID 1 reaps nothing, an ended profile stays a zombie.
	cmd += `rebooted() { was=$(cat profile.boot 2>/dev/null) && now=$(cat /proc/sys/kernel/random/boot_id 2>/dev/null) &&
 [ -n "$was" ] && [ -n "$now" ] && [ "$was" != "$now" ]; }
 if [ -s profile.pid ] && [ ! -e exit-code ] && ! rebooted; then
 p=$(cat profile.pid); case "$p" in ""|*[!0-9]*) exit 1;; esac
 alive() { kill -0 "$p" 2>/dev/null && ! ps -o stat= -p "$p" 2>/dev/null | grep -q Z; }
 i=0; while alive && [ "$i" -lt ` + strconv.Itoa(int(stopGrace/time.Second)) + ` ]; do sleep 1; i=$((i+1)); done
 if alive; then echo "profile still running" >&2; exit 1; fi
 fi; `
	if op != "stop" {
		if err := a.invalidateCollection(s); err != nil {
			return err
		}
		cmd += "test -x ./launch.sh && rm -f running exit-code profile.pid .stopped && bash ./launch.sh 9>&-" // or the tmux server would keep the lock
	} else {
		// A workload that already failed keeps its exit code, so the marker tells a waiting monitor of the stop.
		cmd += ": >| .stopped && if [ ! -f exit-code ]; then echo 143 >| .exit-code.stop && mv -f .exit-code.stop exit-code; fi"
	}
	cmd += ")"
	if _, err = v.LongOutputCtx(ctx, cmd); err != nil {
		if exit, ok := errors.AsType[*ssh.ExitError](err); retry && ok && exit.ExitStatus() == stoppedStatus {
			return errWorkloadStopped
		}
		return fmt.Errorf("%s workload: %w", op, err)
	}
	a.record(s, op, nil)
	return nil
}

func (a *App) keepalive(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("keepalive", flag.ContinueOnError)
	every := durationFlag(fs, "interval", 10*time.Minute, "poll interval (default 5m with --no-turn)")
	noTurn := fs.Bool("no-turn", false, "keep Grok VMs awake via machine reads without starting agent turns (only while this sortie process stays running)")
	pause := fs.Bool("pause", false, "with --no-turn: pause active Grok agent turns and mark sessions no-hold first")
	gitLogin := fs.Bool("git-login", false, "with --no-turn: renew a GitHub login that has expired, which starts a short agent turn")
	ids, help, err := a.parseMixed(fs, args)
	if help || err != nil {
		return err
	}
	if *pause && !*noTurn {
		return usageErrf("--pause requires --no-turn")
	}
	if *gitLogin && !*noTurn {
		return usageErrf("--git-login requires --no-turn")
	}
	intervalSet := flagWasSet(fs, "interval")
	if *noTurn && !intervalSet {
		*every = 5 * time.Minute
	}
	if err := checkInterval(*every); err != nil {
		return err
	}
	if len(ids) == 0 {
		return usageErrf("keepalive needs at least one session ID or name")
	}
	for _, id := range ids {
		if id == "" {
			return errEmptyID
		}
		if !session.ValidID(id) && !session.ValidName(id) {
			return usageErrf("invalid session id or name")
		}
	}
	var targets []*session.Session
	seen := make(map[string]bool)
	wakeOnly := make(map[string]bool)
	allWake := true
	for _, id := range ids {
		s, err := a.resolve(ctx, id)
		if err != nil {
			return err
		}
		if *noTurn || s.NoHold {
			if !canWake(s) {
				return fmt.Errorf("session %s does not support keepalive --no-turn", s.ID)
			}
			wakeOnly[s.ID] = true
		} else {
			allWake = false
			if !canResume(s) {
				return fmt.Errorf("session %s does not support keepalive", s.ID)
			}
		}
		if !seen[s.ID] {
			targets = append(targets, s)
			seen[s.ID] = true
		}
	}
	if allWake && !intervalSet {
		*every = 5 * time.Minute
	}
	if *noTurn || len(wakeOnly) > 0 {
		a.writeErrLocked("warning: --no-turn only keeps VMs awake while this sortie process stays running on an online host; if it stops, Grok suspends idle VMs after ~10-15m\n")
	}
	if *pause {
		errs := a.pollKeepalive(ctx, targets, func(ctx context.Context, s *session.Session, _ string) error {
			return a.control(ctx, s, "pause")
		})
		if err := ctx.Err(); err != nil {
			return err
		}
		for i, target := range targets {
			if errs[i] != nil {
				a.writeErrLocked(fmt.Sprintf("warning: %s: pause failed: %s\n", target.ID, textbound.SingleLine(textbound.RedactHome(errs[i].Error()))))
			}
		}
	}
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	var ended *endedTurns
	if !allWake {
		ended = followEndedTurns(ctx, targets)
	}
	switchToWake := func(target *session.Session, reason string) {
		wakeOnly[target.ID] = true
		if ended != nil {
			ended.ignore(target.Agent)
		}
		if !intervalSet && *every > 5*time.Minute {
			*every = 5 * time.Minute
		}
		a.writeErrLocked(fmt.Sprintf("warning: %s: %s; switching keepalive to zero-token machine reads (host must stay online)\n", target.ID, reason))
		a.wakeOnce(ctx, target)
	}
	due := slices.Clone(targets)
	next := time.Time{}
	loginTurns := map[string]time.Time{}
	for {
		errs := a.pollKeepalive(ctx, due, func(ctx context.Context, s *session.Session, _ string) error {
			op := "resume"
			if *noTurn || s.NoHold || wakeOnly[s.ID] {
				op = "wake"
			}
			return a.control(ctx, s, op)
		})
		if err := ctx.Err(); err != nil {
			return err
		}
		var awake []*session.Session
		for i, target := range due {
			err := errs[i]
			if err == nil {
				awake = append(awake, target)
			} else if _, removed := errors.AsType[session.NotFoundError](err); removed {
				a.writeErrLocked(fmt.Sprintf("warning: %s: session removed, stopping its keepalive\n", target.ID))
				targets = slices.DeleteFunc(targets, func(s *session.Session) bool { return s.ID == target.ID })
				delete(wakeOnly, target.ID)
			} else if errors.Is(err, backend.ErrDeclined) && !wakeOnly[target.ID] && canWake(target) {
				switchToWake(target, "agent declined to hold")
			} else if err != nil {
				a.writeErrLocked(fmt.Sprintf("warning: %s: keepalive failed: %s\n", target.ID, textbound.SingleLine(textbound.RedactHome(err.Error()))))
			}
		}
		if len(targets) == 0 {
			return nil
		}
		allWake = !slices.ContainsFunc(targets, func(s *session.Session) bool { return !wakeOnly[s.ID] })
		if next.IsZero() {
			next = a.now().Add(*every)
		}
		if *gitLogin {
			for i, err := range a.renewGitLogins(ctx, *every, awake, loginTurns) {
				if err != nil && ctx.Err() == nil {
					a.writeErrLocked(fmt.Sprintf("warning: %s: %s\n", awake[i].ID, textbound.SingleLine(textbound.RedactHome(err.Error()))))
				}
			}
		}
		if allWake {
			if err := a.sleep(ctx, next.Sub(a.now())); err != nil {
				return err
			}
			due, next = slices.Clone(targets), time.Time{}
			continue
		}
		for due = nil; len(due) == 0; {
			woken, err := a.sleepOr(ctx, next.Sub(a.now()), ended.wake)
			if err == nil && woken {
				err = a.sleep(ctx, endedGrace)
			}
			if err != nil {
				return err
			}
			if woken {
				var exhausted []*session.Session
				due, exhausted = ended.take(targets, a.now())
				for _, s := range exhausted {
					if !wakeOnly[s.ID] && canWake(s) {
						switchToWake(s, "agent ended its turn repeatedly without holding")
					}
				}
			} else {
				due, next = slices.Clone(targets), time.Time{}
			}
		}
	}
}

const (
	// endedGrace is how long keepalive waits after a turn ended: rm ends it too, just before it deletes the
	// agent.
	endedGrace = 5 * time.Second
	// endedAgain is the base cooldown keeping keepalive from reopening one agent's turn over and over.
	endedAgain = time.Minute
	// rapidTurnWindow treats a turn ending again within this window as failing to hold, triggering
	// exponential backoff and (after rapidTurnLimit) automatic fallback to zero-token Wake reads.
	rapidTurnWindow = 5 * time.Minute
	rapidTurnLimit  = 3
)

// endedTurns collects the followed agents whose turn ended.
type endedTurns struct {
	wake chan struct{} // receives when an agent was added

	mu      sync.Mutex
	agents  map[string]bool
	ignored map[string]bool
	taken   map[string]time.Time
	streaks map[string]int
}

// followEndedTurns learns from Grok's update stream when a turn of targets ends, so keepalive need not wait
// for its next poll. The polls go on, since the stream may be down.
func followEndedTurns(ctx context.Context, targets []*session.Session) *endedTurns {
	e := &endedTurns{
		wake:    make(chan struct{}, 1),
		agents:  map[string]bool{},
		ignored: map[string]bool{},
		taken:   map[string]time.Time{},
		streaks: map[string]int{},
	}
	followed := map[string]bool{}
	for _, s := range targets {
		if s.Backend == "grok" && s.Agent != "" && !s.NoHold {
			followed[s.Agent] = true
		}
	}
	if len(followed) > 0 {
		followGrok(ctx, nil, func(agent string, st backend.Status) {
			if st == backend.Finished && followed[agent] {
				e.mu.Lock()
				if !e.ignored[agent] {
					e.agents[agent] = true
					e.mu.Unlock()
					nudge(e.wake)
					return
				}
				e.mu.Unlock()
			}
		})
	}
	return e
}

func (e *endedTurns) ignore(agent string) {
	e.mu.Lock()
	e.ignored[agent] = true
	delete(e.agents, agent)
	e.mu.Unlock()
}

// take returns the targets whose turn ended since the last call, applying exponential backoff on
// rapid consecutive turn-ends and reporting targets that hit rapidTurnLimit so keepalive can fall
// back to zero-token machine reads instead of burning tokens.
func (e *endedTurns) take(targets []*session.Session, now time.Time) (due, exhausted []*session.Session) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, s := range targets {
		if !e.agents[s.Agent] || e.ignored[s.Agent] {
			continue
		}
		prev := e.taken[s.Agent]
		streak := e.streaks[s.Agent]
		cooldown := endedAgain
		if streak > 1 {
			cooldown = min(endedAgain<<(streak-1), 8*time.Minute)
		}
		if !prev.IsZero() && now.Sub(prev) < cooldown {
			continue
		}
		if !prev.IsZero() && now.Sub(prev) < rapidTurnWindow {
			streak++
		} else {
			streak = 1
		}
		e.streaks[s.Agent] = streak
		e.taken[s.Agent] = now
		if streak > rapidTurnLimit {
			e.ignored[s.Agent] = true
			exhausted = append(exhausted, s)
			continue
		}
		due = append(due, s)
	}
	clear(e.agents)
	return due, exhausted
}

// Probe independent sessions concurrently while keeping warnings in argument order.
func (a *App) pollKeepalive(ctx context.Context, targets []*session.Session, control func(context.Context, *session.Session, string) error) []error {
	errs := make([]error, len(targets))
	runBoundedCtx(ctx, len(targets), listProbes, func(i int) {
		target := targets[i]
		s, err := a.Store.Load(target.ID)
		if err == nil && (!s.Created.Equal(target.Created) || s.Backend != target.Backend || target.Agent != "" && target.Agent != s.Agent) {
			err = session.NotFoundError{Msg: "session replaced"}
		}
		if err == nil {
			probe, cancel := context.WithTimeout(ctx, probeTimeout)
			err = control(probe, s, "resume")
			cancel()
		}
		errs[i] = err
	})
	return errs
}

func (a *App) finishRun(ctx context.Context, s *session.Session, f runFlags) error {
	wait := ctx
	expires := time.Now().Add(f.ttl)
	expiry := f.ttl > 0 && (f.timeout == 0 || f.ttl <= f.timeout)
	if expiry {
		f.timeout = f.ttl
	}
	if f.timeout != 0 {
		var cancel context.CancelFunc
		wait, cancel = context.WithTimeout(ctx, f.timeout)
		defer cancel()
	}
	var forward chan error
	if len(f.publish) > 0 {
		var cancel context.CancelFunc
		wait, cancel = context.WithCancel(wait)
		forward = make(chan error, len(f.publish))
		var tunnels sync.WaitGroup
		defer tunnels.Wait()
		defer cancel()
		// The first tunnel to stop ends the others, so its error is the first one queued.
		for _, spec := range f.publish {
			tunnels.Go(func() { forward <- a.port(wait, []string{s.ID, spec}); cancel() })
		}
	}
	err := a.waitSession(wait, s, 2*time.Second, false)
	if forward != nil && wait.Err() == context.Canceled && ctx.Err() == nil {
		return fmt.Errorf("port forwarding stopped, kept session %s: %w", s.ID, <-forward)
	}
	if f.timeout != 0 && errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
		stopErr := a.control(ctx, s, "stop")
		kept := "retained for recovery"
		// Uncollected downloads exist only on the machine, so they outlive the TTL.
		if !expiry && f.ttl > 0 && len(f.downloads) == 0 && monitorSupported {
			if err := a.startPlan(s, monitorPlan{Created: s.Created, Deadline: time.Now(), Remove: true, Expires: expires}); err != nil {
				return errors.Join(stopErr, fmt.Errorf("session %s timed out, but the monitor for its TTL failed: %w", s.ID, err))
			}
			kept += " until its TTL"
		}
		if stopErr != nil {
			stopErr = fmt.Errorf("timeout, failed to stop %s: %w", s.ID, stopErr)
			if !expiry {
				return stopErr
			}
			// Removal stops the profile too, and an expired machine must not outlive its TTL.
			a.writeErrLocked("warning: " + textbound.SingleLine(textbound.RedactHome(stopErr.Error())) + "\n")
		}
		if !expiry {
			return fmt.Errorf("session %s timed out, %s", s.ID, kept)
		}
		err = exitCode(124)
	}
	var code exitCode
	if !errors.As(err, &code) {
		return err
	}
	if len(f.downloads) > 0 {
		v, err := a.dialVM(ctx, s)
		if err != nil {
			return err
		}
		defer v.Close()
		// Every run renames a new exit-code into place, so the link names this run's. confirmSameRun fails without it.
		_ = v.RunCtx(ctx, "cd "+qSessionDir(s)+" && ln -f exit-code .collecting", nil, nil, nil)
		for _, t := range f.downloads {
			if err = collect(ctx, v, t, f.downloads); err != nil {
				return fmt.Errorf("download failed, kept session %s: %w", s.ID, err)
			}
		}
	}
	if f.autoRemove {
		b := &App{Out: io.Discard, Err: a.errWriter(), Store: a.Store, Now: a.Now, audit: a.audit} // rm prints the ID, run's output does not include it
		if err = b.remove(ctx, []string{s.ID}); err != nil {
			return err
		}
	}
	if a.json {
		if err = a.emit(map[string]any{"id": s.ID, "backend": s.Backend, "profile": s.ProfileName(), "exit_code": int(code)}); err != nil {
			return err
		}
	}
	return code
}

// collect downloads t, one of all. A collection that failed or was interrupted leaves its finished copies
// behind, so an existing destination passes if its files equal those on the machine. It is never replaced.
func collect(ctx context.Context, v *vm.VM, t transfer, all []transfer) error {
	local := filepath.Clean(t.local)
	if _, err := os.Lstat(local); err != nil { // copyPath reports any error but a missing file
		return copyPath(ctx, v, t, true, true)
	}
	tmp, err := os.MkdirTemp(filepath.Dir(local), ".sortie-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	fresh := filepath.Join(tmp, "data")
	if err := copyPath(ctx, v, transfer{local: fresh, remote: t.remote}, true, true); err != nil {
		return err
	}
	want, err := fileSums(ctx, fresh, nil)
	if err != nil {
		return err
	}
	have, err := fileSums(ctx, local, all)
	if err != nil {
		return err
	}
	if !maps.Equal(have, want) {
		return fmt.Errorf("%s already exists and differs from the results on the machine; the destination must be new", textbound.DisplayPath(local))
	}
	return nil
}

// fileSums hashes every file under root by its relative path, except other downloads placed inside root.
func fileSums(ctx context.Context, root string, all []transfer) (map[string]string, error) {
	sums := map[string]string{}
	err := filepath.WalkDir(root, func(p string, e fs.DirEntry, err error) error {
		if err = cmp.Or(err, ctx.Err()); err != nil {
			return err
		}
		if p != root && slices.ContainsFunc(all, func(t transfer) bool { return filepath.Clean(t.local) == p }) {
			if e.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if e.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		if e.Type().IsRegular() { // the machine sends no other type, so one never matches
			f, err := textbound.OpenNoFollowRegular(p)
			if err != nil {
				return err
			}
			defer f.Close()
			sums[rel], _, err = copyHash(ctx, f)
			return err
		}
		sums[rel] = ""
		return nil
	})
	return sums, err
}

func (a *App) workFiles(ctx context.Context, op string, args []string) error {
	name := op
	if op == "artifacts" {
		switch first(args) {
		case "pull":
			op, name = "export", "artifacts pull"
		case "ls":
		default:
			return usageErrf("expected artifacts ls [ID] or artifacts pull ID DEST%s", didYouMean(first(args), []string{"ls", "pull"}))
		}
		args = args[1:]
	}
	if op == "export" {
		if len(args) != 2 {
			return usageErrf("%s needs ID DEST", name)
		}
		if args[0] == "" {
			return errEmptyID
		}
		if args[1] == "" {
			return usageErrf("%s needs ID DEST", name)
		}
		dest := filepath.Clean(args[1])
		if err := newCopyDestination(dest); err != nil {
			return err
		}
		s, err := a.resolve(ctx, args[0])
		if err != nil {
			return err
		}
		if !s.Runs() {
			return errors.New("shell sessions have no artifacts")
		}
		v, err := a.dialVM(ctx, s)
		if err != nil {
			return err
		}
		defer v.Close()
		if err := copyArtifacts(ctx, v, s, dest); err != nil {
			return err
		}
		if a.json {
			return a.emit(map[string]string{"id": s.ID})
		}
		return nil
	}
	return a.withTarget(ctx, args, func(s *session.Session) error {
		var cmd string
		switch op {
		case "top":
			// Only the Linux ps has --sort. The macOS and BSD ps sorts with -r, the BusyBox ps not at all,
			// and on Debian and Ubuntu it has no time either.
			cmd = "ps -Ao pid,user,pcpu,pmem,comm --sort=-pcpu 2>/dev/null || ps -Aro pid,user,pcpu,pmem,comm 2>/dev/null || ps -Ao pid,user,time,vsz,comm 2>/dev/null || ps -Ao pid,user,vsz,comm"
		case "artifacts":
			if !s.Runs() {
				return errors.New("shell sessions have no artifacts")
			}
			cmd = "cd " + qSessionDir(s) + " && { [ -d artifacts ] || { echo 'no artifacts' >&2; exit 0; }; } && cd artifacts && find . -type f -print"
		case "diff":
			if !s.Gauntlet() || !isObjectID(s.Base) {
				return usageErrf("diff needs a Gauntlet checkout with a base revision")
			}
			cmd = "cd " + remote.Path(s.Workdir) + " && git --no-pager diff --no-ext-diff --no-textconv " + remote.Quote(s.Base) + " --"
		}
		return a.streamCmd(ctx, s, cmd)
	})
}

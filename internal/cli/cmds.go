package cli

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"text/template"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/term"
	"golang.org/x/text/unicode/norm"

	"github.com/maci0/sortie/internal/agent"
	"github.com/maci0/sortie/internal/backend"
	"github.com/maci0/sortie/internal/github"
	"github.com/maci0/sortie/internal/gitrepo"
	"github.com/maci0/sortie/internal/remote"
	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/stall"
	"github.com/maci0/sortie/internal/textbound"
	"github.com/maci0/sortie/internal/vm"
)

const (
	// probeTimeout bounds one reachability or state check in ls, status, wait, prune, rm and doctor.
	probeTimeout = time.Minute
	// pullTimeout bounds pull's bundle stream without progress (git packs in silence first)
	// and the local fetch of the whole bundle.
	pullTimeout = 15 * time.Minute
	// waitInterval is wait's default poll period; each poll is one short SSH command.
	waitInterval = time.Minute
	// waitMisses is how many polls in a row must fail, over at least waitOutage, before wait
	// gives up on the machine.
	waitMisses = 5
	waitOutage = 5 * time.Minute
	// resumeEvery is how often interactive attach and ssh check that a cloud agent still holds its VM.
	resumeEvery = 2 * time.Minute
	// listProbes caps concurrent Status probes (and probe workers) in ls.
	listProbes = 8
	// versionProbeTimeout bounds ls's read of the versions installed on one running machine;
	// a machine that does not answer in time keeps the versions it last reported.
	versionProbeTimeout = 20 * time.Second
	// maxBundleBytes caps one pull bundle (work since the run's base commit)
	// streamed to a temp file, so a compromised or runaway machine cannot fill the
	// local disk. Raise only if a run's new commits could legitimately exceed it.
	maxBundleBytes = 2 << 30
	// Caps remote git-log lines buffered by rm's work check (over cap fails closed as "unchecked").
	maxDrainCheckLines = 4096
)

// maxLogBytes caps the run log rm and recover save, so a runaway remote cannot fill the local disk.
// A var for tests.
var maxLogBytes = 256 << 20

// connOf projects a session onto the dial fields vm needs. vm does not import
// session, so every cli dial goes through here.
func connOf(s *session.Session) vm.Conn {
	return vm.Conn{Transport: s.Transport, ID: s.ID, Addr: s.Addr, User: s.User, HostKey: s.HostKey}
}

// attach joins the run's tmux session, reconnecting while the connection drops. The machine may lack
// terminfo for this terminal (dumb, kitty, ghostty), so TERM falls back to xterm-256color there.
func (a *App) attach(ctx context.Context, s *session.Session) error {
	if !s.Runs() {
		return a.sshShell(ctx, s, "")
	}
	if !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stdout.Fd())) {
		return withKind(kindTTYRequired, fmt.Errorf("attach needs a terminal; use 'sortie logs %s' or 'sortie ssh %s COMMAND'", s.ID, s.ID))
	}
	cmd := `case $TERM in dumb|"") TERM=xterm-256color ;; esac; ` +
		`infocmp "$TERM" >/dev/null 2>&1 || TERM=xterm-256color; export TERM; ` +
		// -u: the SSH session has no locale (tailcat's server sets none), and tmux without UTF-8 draws
		// every non-ASCII character as _.
		"exec tmux -u attach -t " + tmuxTarget(s)
	// Show progress while the dial retries, possibly for minutes.
	fmt.Fprintf(a.Err, "==> connecting to %s (Ctrl-C to stop)\n", s.ID)
	defer a.resumeWhile(ctx, s)()
	return vm.Attach(a.withWake(ctx, s, true), connOf(s), cmd, a.reconnecting)
}

// reconnecting reports a dropped attach/ssh connection before Attach retries.
// It uses writeErrLocked, like resumeAgent: resumeWhile's goroutine may write Err
// concurrently.
func (a *App) reconnecting(err error) {
	a.writeErrLocked(fmt.Sprintf("\r\n==> %s; reconnecting\r\n", textbound.SingleLine(textbound.RedactHome(err.Error()))))
}

// streamCmd runs cmd without input: this process's stdin may be a list the caller still reads, or a
// terminal, which stops a background job that reads it.
func (a *App) streamCmd(ctx context.Context, s *session.Session, cmd string) error {
	return a.streamInput(ctx, s, cmd, nil)
}

// streamInput runs cmd until it ends or ctx is cancelled (Ctrl-C). On cancellation Close terminates
// the session, then the goroutine is joined: it must not write to a.Out/a.Err after returning.
func (a *App) streamInput(ctx context.Context, s *session.Session, cmd string, stdin io.Reader) error {
	v, err := a.dialVM(ctx, s)
	if err != nil {
		return err
	}
	done := make(chan error, 1)
	// A failed local write (broken pipe, full disk) fails the command instead of
	// truncating silently: OnceWriter records the first error, joined below even when
	// the ssh copy succeeds.
	outW := textbound.NewOnceWriter(a.Out)
	// errWriter (writeMu), not raw a.Err: ssh copies stderr on its own goroutine
	// while resumeWhile may write a.Err from its loop goroutine.
	errW := textbound.NewOnceWriter(a.errWriter())
	// Cancelling the caller's ctx closes the SSH connection (RunCtx's AfterFunc),
	// so the stream ends promptly; the cancel branch joins it.
	go func() { done <- v.RunCtx(ctx, cmd, stdin, outW, errW) }()
	select {
	case err = <-done:
	case <-ctx.Done():
		err = ctx.Err()
		v.Close()
		<-done // Run errors once the connection closes; join before touching callers' writers again
	}
	v.Close()
	if werr := outW.Err(); werr != nil {
		err = errors.Join(err, fmt.Errorf("write streamed output: %w", werr))
	}
	if werr := errW.Err(); werr != nil {
		err = errors.Join(err, fmt.Errorf("write streamed output: %w", werr))
	}
	return err
}

func (a *App) logs(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("logs", flag.ContinueOnError)
	a.setUsage(fs, "sortie logs [OPTIONS] [ID]", "Show or follow the run log (follows by default; pass --follow=false for a snapshot).\nPress Ctrl-C to stop following.\n\nExample: sortie logs --tail 1 --follow=false 20261207-150000")
	saved := fs.Bool("saved", false, "read the saved local log, also after removal by numeric ID (no following)")
	follow := fs.Bool("follow", true, "follow new lines (default true, --follow=false for a snapshot)")
	fs.BoolVar(follow, "f", true, "short for --follow")
	tail := fs.String("tail", "all", "show the last `N` lines")
	fs.StringVar(tail, "n", "all", "short for --tail")
	ids, help, err := a.parseMixed(fs, args)
	if help || err != nil {
		return err
	}
	if len(ids) > 1 {
		return usageErrf("logs: expected at most one session ID")
	}
	lines := "+1"
	if *tail != "all" {
		n, err := strconv.ParseUint(*tail, 10, 64)
		if err != nil {
			return usageErrf("--tail must be all or a nonnegative integer")
		}
		lines = strconv.FormatUint(n, 10)
	}
	if *saved {
		errFollow := false
		fs.Visit(func(f *flag.Flag) {
			if (f.Name == "f" || f.Name == "follow") && *follow {
				errFollow = true
			}
		})
		if errFollow {
			return usageErrf("--saved cannot follow a file")
		}
		if len(ids) == 0 {
			return usageErrf("logs --saved needs an ID or name")
		}
		id, err := a.localID(ctx, ids[0])
		if err != nil {
			return err
		}
		if err := a.savedLog(id, lines); !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return fmt.Errorf("no saved log for %s; use sortie logs %s", id, id)
	}
	return a.withSession(ctx, ids, func(s *session.Session) error {
		if !s.Runs() {
			return errors.New("this session runs no profile, so it has no log")
		}
		path := remote.Path(sessionDirPath(s) + "/run.log")
		if *follow {
			return a.streamCmd(ctx, s, "tail -n "+lines+" -F "+path+" 2>/dev/null")
		}
		return a.streamCmd(ctx, s, "tail -n "+lines+" "+path)
	})
}

// ssh opens a shell in the checkout, or runs COMMAND there. The first word names the
// session; a leading "--" selects the default one.
func (a *App) ssh(ctx context.Context, args []string, requireCommand bool) error {
	name := "ssh"
	if requireCommand {
		name = "exec"
	}
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	var tty, gitLogin bool
	if requireCommand {
		// docker exec's -i and -t: a terminal already gets a TTY and stdin is always forwarded.
		fs.Bool("interactive", false, "")
		fs.Bool("i", false, "")
		fs.BoolVar(&tty, "tty", false, "")
		fs.BoolVar(&tty, "t", false, "")
		fs.BoolVar(&gitLogin, "git-login", false, "")
	}
	if help, err := a.parseFlagsErr(fs, args); help || err != nil {
		return err
	}
	n := len(args) - fs.NArg()
	useDefault := n > 0 && args[n-1] == "--"
	args = fs.Args()
	var s *session.Session
	var err error
	if !useDefault && len(args) > 0 {
		token := args[0]
		switch {
		case token == "":
			return errEmptyID
		case a.Store.Exists(token):
			s, err = a.resolve(ctx, token)
		case session.ValidName(token):
			s, err = a.Store.Named(token)
		}
		if err != nil {
			return err
		}
		if s == nil {
			// The word is not echoed: it may be part of a command.
			return session.NotFoundError{Msg: "no such session; for the default session use sortie " + name + " -- COMMAND"}
		}
		a.audit.touch(s.ID)
		args = stripDoubleDash(args[1:])
	}
	if requireCommand && strings.TrimSpace(strings.Join(args, " ")) == "" {
		return usageErrf("exec needs a COMMAND")
	}
	if tty && (!term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stdout.Fd()))) {
		return withKind(kindTTYRequired, errors.New("exec -t needs a terminal"))
	}
	if s == nil {
		s, err = a.resolve(ctx, "")
		if err != nil {
			return err
		}
	}
	if gitLogin {
		if _, _, err := a.ensureGitLogin(ctx, s); err != nil {
			return err
		}
	}
	var cd string
	if s.Gauntlet() {
		cd = "cd " + remote.Path(s.Workdir) + " 2>/dev/null; "
	}
	if len(args) == 0 {
		return a.sshShell(ctx, s, cd)
	}
	cmd := cd + strings.Join(args, " ") // joined like ssh joins its command words
	if term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd())) {
		v, err := a.dialVM(ctx, s)
		if err != nil {
			return err
		}
		defer v.Close()
		defer a.resumeWhile(ctx, s)()
		// Interactive returns the remote status as *ssh.ExitError; exit with it
		// silently, as the piped path below does.
		err = v.Interactive(ctx, cmd)
		return exitCodeForRemote(err)
	}
	err = a.streamInput(ctx, s, cmd, os.Stdin)
	return exitCodeForRemote(err)
}

const loginShell = `exec "${SHELL:-bash}" -l`

func (a *App) sshShell(ctx context.Context, s *session.Session, cd string) error {
	if !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stdout.Fd())) {
		return withKind(kindTTYRequired, fmt.Errorf("ssh with no command needs a terminal; give a COMMAND (sortie ssh %s COMMAND)", s.ID))
	}
	defer a.resumeWhile(ctx, s)()
	return vm.Attach(a.withWake(ctx, s, true), connOf(s), cd+loginShell, a.reconnecting)
}

// exitCodeForRemote maps a remote command's *ssh.ExitError to this process's exit
// status (silent: output already shown), or returns err unchanged when it carries
// no in-range status or is joined with another error (such as a local write failure).
func exitCodeForRemote(err error) error {
	if _, joined := err.(interface{ Unwrap() []error }); joined {
		return err
	}
	if exitErr, ok := errors.AsType[*ssh.ExitError](err); ok {
		if code := exitErr.ExitStatus(); code >= 0 && code <= 255 {
			return exitCode(code)
		}
	}
	return err
}

// runState asks the machine whether gauntlet still runs: "running", "exited N", or "gone" when neither
// the tmux session nor an exit status exists.
func runState(ctx context.Context, s *session.Session) (string, error) {
	if !s.Runs() {
		return "disabled", nil
	}
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	v, err := vm.Probe(ctx, connOf(s))
	if err != nil {
		return "", err
	}
	defer v.Close()
	return runStateOn(ctx, s, v)
}

// runStateOn reports a workload that stop, start or restart is working on as running: neither its tmux
// session nor its exit status need exist until that operation ends. Its lock (see control) tells. A lock
// directory outlives a killed operation, so an old one counts for nothing.
func runStateSetup(s *session.Session) string {
	return fmt.Sprintf(`state() { if [ -f %[1]s/exit-code ]; then echo "exited $(cat %[1]s/exit-code)"; `+
		`elif tmux has-session -t %[2]s 2>/dev/null; then echo running; else return 1; fi; }
controlled() { if command -v flock >/dev/null; then [ -f %[1]s/.control.lock ] || return 1; flock -sn %[1]s/.control.lock true; [ $? = 1 ]; `+
		`else [ -n "$(find %[1]s/.control -prune -mmin -5 2>/dev/null)" ]; fi; }`,
		qSessionDir(s), tmuxTarget(s))
}

const runStateBody = `(state || if controlled; then echo running; else state || echo gone; fi)`

func runStateOn(ctx context.Context, s *session.Session, v *vm.VM) (string, error) {
	return v.OutputCtx(ctx, runStateSetup(s)+"\n"+runStateBody)
}

func (a *App) status(ctx context.Context, s *session.Session, allowResume bool) error {
	result, err := a.readStatus(ctx, s, allowResume)
	if err != nil {
		return err
	}
	return a.printStatus(s, result)
}

var statusBackendFor = backendFor

// displayMachineState maps a backend status to the machine state shown to users.
// For Grok, backend.Finished means only that the agent's chat turn ended (normal
// under --no-hold or after a hold turn); the VM stays available until archived or
// expired, so showing "finished" falsely suggests the VM is done.
func displayMachineState(s *session.Session, st backend.Status) backend.Status {
	if s.Backend == "grok" && st == backend.Finished {
		return backend.Running
	}
	return st
}

func (a *App) readStatus(ctx context.Context, s *session.Session, allowResume bool) (statusOutput, error) {
	b, err := statusBackendFor(s)
	if err != nil {
		return statusOutput{}, err
	}
	// An SSH dial establishes reachability. Other backends report their own state.
	var wg sync.WaitGroup
	var machine backend.Status
	var machineErr error
	var run string
	var runErr error
	var resources *inventory
	wantInventory := !allowResume
	probeRun := func(pctx context.Context, v *vm.VM, err error) {
		if err != nil {
			if s.Runs() {
				runErr = err
			} else {
				run = "disabled"
			}
			if wantInventory {
				resources = &inventory{}
			}
			return
		}
		run, runErr, resources = a.probeStatusOn(pctx, v, s, wantInventory)
		v.Close()
	}
	if s.Backend == "ssh" {
		pctx, cancel := context.WithTimeout(ctx, probeTimeout)
		defer cancel()
		dctx, stop := context.WithTimeout(pctx, versionProbeTimeout)
		v, err := vm.Probe(dctx, connOf(s))
		stop()
		if err != nil {
			machine = backend.Unknown
			machineErr = fmt.Errorf("probe %s: %w", s.Addr, err)
		} else {
			machine = backend.Running
		}
		probeRun(pctx, v, err)
	} else {
		wg.Go(func() {
			pctx, cancel := context.WithTimeout(ctx, probeTimeout)
			defer cancel()
			machine, machineErr = backend.StatusErrOf(pctx, b, s)
		})
		if !s.Runs() && !wantInventory {
			run = "disabled"
		} else {
			timeout := versionProbeTimeout
			if s.Runs() {
				timeout = probeTimeout
			}
			pctx, cancel := context.WithTimeout(ctx, timeout)
			v, err := vm.Probe(pctx, connOf(s))
			probeRun(pctx, v, err)
			cancel()
		}
	}
	if runErr != nil {
		run = "unknown (" + runErr.Error() + ")"
	}
	wg.Wait()
	// An unknown machine line names its cause (expired grok login, refused SSH),
	// as the run line does.
	var cause string
	if machine == backend.Unknown && machineErr != nil && ctx.Err() == nil {
		cause = textbound.SingleLine(textbound.RedactHome(machineErr.Error()))
	}
	resumed := allowResume && (run == "running" || runErr != nil || !s.Runs()) && machine == backend.Finished && a.resumeAgent(ctx, s, false)
	if allowResume && s.NoHold && runErr != nil && canWake(s) {
		a.wakeOnce(ctx, s)
	}
	return statusOutput{
		Name: optional(s.Name), Labels: append([]string{}, s.Labels...), ID: s.ID,
		Backend: s.Backend, Repo: optional(s.Repo), Branch: optional(s.Branch), Profile: s.ProfileName(),
		Machine: string(displayMachineState(s, machine)), MachineError: optional(cause), Run: textbound.SingleLine(textbound.RedactHome(run)),
		Resumed: resumed, GPU: optional(s.GPU), GPUCount: optionalInt(s.GPUCount), CostPerHour: optionalFloat(s.CostPerHour),
		Inventory: resources,
	}, nil
}

func optionalBounded(s string) *string {
	if s == "" {
		return nil
	}
	return optional(textbound.SingleLine(textbound.TruncateBytes([]byte(s), 64)))
}

func positivePtr(n uint64) *uint64 {
	if n == 0 {
		return nil
	}
	v := n
	return &v
}

func (a *App) probeStatusOn(ctx context.Context, v *vm.VM, s *session.Session, wantInventory bool) (run string, runErr error, resources *inventory) {
	if !s.Runs() {
		run = "disabled"
	}
	if wantInventory {
		resources = &inventory{}
	}
	ag, err := openAgentIfEnabled(ctx, a.openAgent, v)
	if err != nil {
		if s.Runs() {
			runErr = err
		}
		return run, runErr, resources
	}
	if ag != nil {
		defer ag.Close()
		if s.Runs() {
			run, runErr = callRunStateAgent(ctx, ag, s)
		}
		if wantInventory {
			var inv agent.InventoryResult
			if ag.Call(ctx, "inventory", nil, &inv) == nil {
				*resources = inventory{
					OS:             optionalBounded(inv.OS),
					Arch:           optionalBounded(inv.Arch),
					LogicalCPUs:    positivePtr(inv.LogicalCPUs),
					MemoryTotalKiB: positivePtr(inv.MemoryTotalKiB),
					DiskTotalKiB:   positivePtr(inv.DiskTotalKiB),
				}
			}
		}
		return run, runErr, resources
	}
	if s.Runs() {
		run, runErr = runStateOn(ctx, s, v)
	}
	if wantInventory {
		got := inspectInventoryOn(ctx, v)
		resources = &got
	}
	return run, runErr, resources
}

func (a *App) printStatus(s *session.Session, result statusOutput) error {
	if a.json {
		return a.emit(result)
	}
	shown := result.Machine
	if result.MachineError != nil {
		shown += " (" + *result.MachineError + ")"
	}
	if result.Resumed {
		shown += " (agent resumed)"
	}
	repo := ""
	if s.Repo != "" {
		repo = s.Repo + "@" + s.Branch
	}
	fields := []field{
		{"session", s.ID}, {"name", s.Name}, {"labels", strings.Join(s.Labels, ", ")}, {"profile", s.ProfileName()},
		{"backend", s.Backend}, {"repo", repo}, {"machine", shown}, {"run", result.Run},
	}
	if s.GPU != "" || s.CostPerHour > 0 {
		var meta []string
		if s.GPUCount > 0 {
			meta = append(meta, fmt.Sprintf("x%d", s.GPUCount))
		}
		if s.CostPerHour > 0 {
			meta = append(meta, fmt.Sprintf("$%.2f/hr", s.CostPerHour))
		}
		gpuLine := cmp.Or(s.GPU, "unknown")
		if len(meta) > 0 {
			gpuLine += " (" + strings.Join(meta, ", ") + ")"
		}
		fields = append(fields, field{"gpu", textbound.SingleLine(gpuLine)})
	}
	if result.Inventory != nil {
		fields = append(fields, result.Inventory.fields()...)
	}
	return a.printFields(fields)
}

// wait polls until the profile exits and returns its exit status as this process's.
func (a *App) wait(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("wait", flag.ContinueOnError)
	a.setUsage(fs, "sortie wait [OPTIONS] [ID]", "Block until the profile exits; exit with its status.\n\nExample: sortie wait --interval 5s 20261207-150000")
	every := durationFlag(fs, "interval", waitInterval, "poll period")
	timeout := durationFlag(fs, "timeout", 0, "give up waiting after this duration with exit status 124 (leaves the workload running)")
	ids, help, err := a.parseMixed(fs, args)
	if help || err != nil {
		return err
	}
	if *timeout < 0 {
		return usageErrf("--timeout expects a nonnegative duration")
	}
	parent := ctx
	if *timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, *timeout)
		defer cancel()
	}
	if err := checkInterval(*every); err != nil {
		return err
	}
	if len(ids) > 1 {
		return usageErrf("wait: expected at most one session ID")
	}
	if len(ids) == 1 && ids[0] == "" {
		return errEmptyID
	}

	s, err := a.resolve(ctx, first(ids))
	if err != nil {
		return err
	}
	if !s.Runs() {
		return errors.New("this session runs no profile to wait for")
	}
	err = a.waitSession(ctx, s, *every, true)
	// Without --timeout, or with an earlier deadline in parent, both deadlines are the same. The machine
	// may have been unreachable, so the message does not claim that the workload still runs.
	own, _ := ctx.Deadline()
	outer, _ := parent.Deadline()
	if errors.Is(err, context.DeadlineExceeded) && !own.Equal(outer) && parent.Err() == nil {
		return withKind(kindTimeout, fmt.Errorf("gave up waiting for session %s after %s; the workload was not stopped", s.ID, *timeout))
	}
	return err
}

// waitSession polls until the profile exits. A ctx with a deadline outlasts any outage: its
// caller still has a timeout to enforce. If the deadline passes while the computer sleeps, waitSession
// returns context.DeadlineExceeded before ctx ends.
func (a *App) waitSession(ctx context.Context, s *session.Session, every time.Duration, emit bool) error {
	misses := 0
	var lost time.Time
	deadline, bounded := ctx.Deadline()
	triedResume := false
	var lastResume time.Time
	if s.NoHold && canWake(s) {
		defer a.resumeWhile(ctx, s)()
	}
	cursor := runStateCursor{openAgent: a.openAgent}
	defer func() { cursor.close(false) }()
	for {
		state, err := cursor.read(ctx, s)
		recorded := false
		if err != nil || state == "gone" {
			code, known, removed := a.removedExit(s)
			if removed && !known {
				return fmt.Errorf("session %s was removed before wait read its exit status", s.ID)
			}
			if recorded = known; known {
				state, err = fmt.Sprintf("exited %d", code), nil
			}
		}
		switch {
		case err != nil:
			if !triedResume {
				triedResume = true
				if s.NoHold {
					a.wakeOnce(ctx, s)
				} else {
					a.resumeAgent(ctx, s, false)
					lastResume = a.now()
				}
			}
			if misses == 0 {
				lost = a.now()
			}
			if misses++; misses >= waitMisses && !bounded && a.now().Sub(lost) >= waitOutage {
				return fmt.Errorf("machine unreachable %d times in a row: %w", misses, err)
			}
		case state == "gone":
			return errors.New("no run on the machine: neither a tmux session nor an exit status")
		case strings.HasPrefix(state, "exited "):
			code, err := strconv.Atoi(strings.TrimPrefix(state, "exited "))
			if err != nil {
				return fmt.Errorf("bad exit status from the machine")
			}
			a.writeErrLocked(fmt.Sprintf("==> profile in session %s exited with %d\n", s.ID, code)) // port forwards also write
			if code < 0 || code > 255 {
				// A shell exit status is 0..255. Anything else is corrupt, and os.Exit
				// could truncate it to success (256 -> 0).
				return fmt.Errorf("profile exit status out of range: %d", code)
			}
			if !recorded {
				a.record(s, "exited", &code)
			}
			if emit && a.json {
				if err := a.emit(struct {
					ID       string `json:"id"`
					ExitCode int    `json:"exit_code"`
				}{s.ID, code}); err != nil {
					return err
				}
			}
			return exitCode(code)
		case state == "running":
			misses = 0
			triedResume = false
			if !s.NoHold && (lastResume.IsZero() || a.now().Sub(lastResume) >= resumeEvery) {
				lastResume = a.now()
				a.resumeAgent(ctx, s, false)
			}
		default:
			// Fail closed on unexpected runState output (must be running / exited N / gone).
			return fmt.Errorf("bad run state from the machine")
		}
		// Timers can stand still while the computer sleeps, so the wall clock counts, too: Round drops the
		// reading that stood still. After a sleep the connection is lost and the network can still be down,
		// so a few polls must fail before the run counts as unfinished.
		if bounded && (err == nil || misses >= waitMisses) && !a.now().Round(0).Before(deadline.Round(0)) {
			return context.DeadlineExceeded
		}
		if err := a.sleep(ctx, every); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
	}
}

// removedExit looks for the end of a run whose machine no longer shows it: a monitor with a TTL removes the
// session as soon as it recorded the exit status, which can fall between two polls. removed reports that s
// is no longer stored. code is known if s is removed, or being removed, and the local history has it.
func (a *App) removedExit(s *session.Session) (code int, known, removed bool) {
	_, err := a.Store.Load(s.ID)
	removed = errors.As(err, new(session.NotFoundError))
	if !removed {
		r, err := readOperation(filepath.Join(a.journalDir(), s.ID+".json"), s.ID)
		if err != nil || r.Phase != opCleaning && r.Phase != opDrained && r.Phase != opReleased {
			return 0, false, false
		}
	}
	code, known = a.lastExit(s.ID)
	return code, known, removed
}

// dropPulledRefs deletes s's refs/remotes/sortie-ID/* when the machine has nothing past the base:
// --prune cannot, since git refuses to write the empty bundle that would carry no refs. One
// `update-ref --stdin` transaction deletes them all: the namespace holds one ref per branch the
// machine has, and a process per ref costs a spawn and a refs write apiece.
func dropPulledRefs(ctx context.Context, s *session.Session) error {
	refs, err := gitrepo.GitCtx(ctx, "-C", s.Dir, "for-each-ref", "--format=%(refname)", "refs/remotes/sortie-"+s.ID)
	if err != nil {
		return err
	}
	var in strings.Builder
	for ref := range strings.SplitSeq(refs, "\n") {
		if ref != "" {
			in.WriteString("delete " + ref + "\n")
		}
	}
	if in.Len() == 0 {
		return nil
	}
	_, err = gitrepo.GitStdinCtx(ctx, strings.NewReader(in.String()), "-C", s.Dir, "update-ref", "--stdin")
	return err
}

// stashesCmd sets $stashes to the commit of every stash entry, one per line.
const stashesCmd = `{ stashes=$(git log -g --format=%H refs/stash -- 2>/dev/null); [ -n "$stashes" ] || stashes=$(git rev-parse -q --verify refs/stash); true; }`

// refsCmd sets $refs to every ref outside branches, remotes and stashes that can name a commit made on the
// machine, one per line: a landing Gauntlet parked for a checked-out branch, a tag, notes. A clone brings the
// server's tags, so those from before the launch do not count. It needs worktreeCmd before it in the same shell.
const refsCmd = `refs=$(git for-each-ref --format='%(refname) %(objecttype)%(*objecttype) %(creatordate:unix)') && ` +
	`refs=$(printf '%s\n' "$refs" | awk -v since="$since" '$1 != "" && $1 !~ "^refs/(heads|remotes|sortie)/" && $1 != "refs/stash" && $2 !~ "(blob|tree)$" && ($1 !~ "^refs/tags/" || $3 >= since) {print $1}')`

// linkedCmd runs body for every linked worktree, after worktreeCmd in the same shell, with $w its
// path, $g its git directory, $t the tree of everything in it and $h its HEAD commit ("" if unborn).
func linkedCmd(body string) string {
	return `top=$(git rev-parse --show-toplevel) && git worktree list --porcelain | sed -n 's/^worktree //p' | while IFS= read -r w; do ` +
		`if [ "$w" != "$top" ] && [ -e "$w/.git" ]; then rm -f "$WIP_IDX"; g=$(git -C "$w" rev-parse --absolute-git-dir) || exit 1; cp "$g/index" "$WIP_IDX" 2>/dev/null; ` +
		`GIT_INDEX_FILE="$WIP_IDX" git -C "$w" add -A && t=$(GIT_INDEX_FILE="$WIP_IDX" git -C "$w" write-tree) || exit 1; ` +
		`h=$(git -C "$w" rev-parse -q --verify HEAD); ` + body + `; fi; done`
}

// nestedCmd defines nested for rm's unpushed-work check: lists unpushed/uncommitted work in
// submodules and nested repos inside checkout $1 (tree $2), excluding commits recorded in parent
// commit $3 (empty for newly added repos) and shallow roots. $4 prefixes paths; requires worktreeCmd.
var nestedCmd = `nested() { l=$(git -C "$1" -c core.quotePath=false ls-tree -r "$2") || return 1; ` +
	`printf '%s\n' "$l" | sed -n 's/^160000 commit [0-9a-f]*[[:space:]]//p' | while IFS= read -r p; do if [ -e "$1/$p/.git" ]; then ( ` +
	`b=; [ -z "$3" ] || b=$(git -C "$1" rev-parse -q --verify "${3}:${p}" 2>/dev/null); cd "$1/$p" || exit 1; git cat-file -e "$b^{commit}" 2>/dev/null || b=; ` +
	`rm -f "$WIP_IDX"; cp "$(git rev-parse --git-dir)/index" "$WIP_IDX" 2>/dev/null; ` +
	`GIT_INDEX_FILE="$WIP_IDX" git add -A && t=$(GIT_INDEX_FILE="$WIP_IDX" git write-tree) || exit 1; ` +
	`o=$([ "$t" = "$(git rev-parse -q --verify 'HEAD^{tree}')" ] || echo "$t uncommitted changes"; ` + stashesCmd + ` && ` + refsCmd + ` && ` +
	`{ sed 's/^/^/' "$(git rev-parse --git-path shallow)" 2>/dev/null; printf '%s\n%s\n' "$refs" "$stashes" | sed '/^$/d'; } | ` +
	fmt.Sprintf(`git log -n %d --format='%%H %%s' --stdin HEAD --branches --not --remotes ${b:+"$b"}) || exit 1; `, maxDrainCheckLines+1) +
	`[ -z "$o" ] || printf '` + nestedPrefix + `%s: %s\n' "$4$p" "$o"; nested "$PWD" "$t" "$b" "$4$p/" ) || exit 1; fi; done; }`

// nestedPrefix starts the first line nestedCmd prints for a repository. It is no object ID, so
// notLocalCtx keeps the line.
const nestedPrefix = "submodule "

// lfsCmd defines lfs for rm's check: lists local Git LFS objects for pointers added by raw diff "$@",
// excluding pointers already present on any remote branch (counts if history is unreadable). Requires worktreeCmd.
const lfsCmd = `store=$(git rev-parse --git-common-dir)/lfs/objects && stored() { git cat-file --batch | ` +
	`LC_ALL=C sed -n 's,^oid sha256:\(..\)\(..\)\([0-9a-f]\{60\}\)$,\1/\2/\1\2\3,p' | sort -u | ` +
	`while IFS= read -r o; do [ ! -e "$store/$o" ] || printf '` + lfsPrefix + `%s\n' "${o##*/}"; done; } && ` +
	`lfs() { [ -d "$store" ] || return 0; l=$("$@") || return 1; ` +
	`l=$(printf '%s\n' "$l" | sed -n 's/^:.* \([0-9a-f]\{40,64\}\) [A-Z]*[0-9]*[[:space:]].*/\1/p' | sort -u); ` +
	`[ -n "$(printf '%s\n' "$l" | stored)" ] || return 0; ` +
	`l=$({ printf '%s\n\n' "$l"; git rev-list --objects --missing=allow-any --remotes; } | ` +
	`awk '$0 == "" {pushed = 1; next} pushed {delete added[$1]; next} {added[$1]} END {for (id in added) print id}') || return 1; ` +
	`printf '%s\n' "$l" | stored; }`

// lfsPrefix starts each line lfsCmd prints. Like nestedPrefix, it is no object ID.
const lfsPrefix = "Git LFS file "

// pull fetches remote commits, detached HEAD, stashes, uncommitted work, linked worktrees, and
// refsCmd refs (under refs/sortie/) into refs/remotes/sortie-ID/* via SSH git bundle (no GitHub push).
func (a *App) pull(ctx context.Context, s *session.Session) error {
	if !s.Gauntlet() {
		return usageErrf("pull needs a Gauntlet checkout")
	}
	gitDir, err := gitrepo.GitCtx(ctx, "-C", s.Dir, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return fmt.Errorf("local repo %s: %w", textbound.DisplayPath(s.Dir), err)
	}
	unlock, err := a.lockPull(ctx, s.ID)
	if err != nil {
		return err
	}
	defer unlock()
	// Sweep bundles (up to maxBundleBytes each, in .git) a killed pull never
	// removed. The age must exceed pullTimeout (a live temp's longest stream);
	// 2*pullTimeout spares a just-timed-out peer's temp one more round.
	textbound.PruneStaleTempsAt(gitDir, "sortie-*.bundle", 2*pullTimeout, a.now())
	f, err := os.CreateTemp(gitDir, "sortie-"+s.ID+"-*.bundle")
	if err != nil {
		return err
	}
	path := f.Name()
	defer os.Remove(path)
	v, err := vm.Dial(ctx, connOf(s))
	if err != nil {
		f.Close()
		return err
	}
	var errb bytes.Buffer
	errW := textbound.NewBoundedWriter(&errb, textbound.ErrorSnippetBytes)
	// Epoch dates make the same tree+parent produce the same wip commit, so an
	// unchanged rerun does not move the ref under the user.
	//
	// Fetch maps branches and snapshots into one namespace, so $p keeps the snapshots clear
	// of branches with their names.
	snapshot := func(args string) string {
		return `$(GIT_COMMITTER_DATE='1970-01-01T00:00:00Z' GIT_AUTHOR_DATE='1970-01-01T00:00:00Z' git -c user.name=sortie -c user.email=sortie@invalid commit-tree "$t" ` + args + ` -m 'uncommitted work on the machine')`
	}
	cmd := worktreeCmd(s) + ` && p= && while [ -n "$(git for-each-ref "refs/heads/${p}wip" "refs/heads/${p}detached" "refs/heads/${p}stash" "refs/heads/${p}worktree" "refs/heads/${p}ref")" ]; do p="sortie-$p"; done && ` +
		`git for-each-ref --format='delete %(refname)' refs/sortie/ | git update-ref --stdin && ` +
		stashesCmd + ` && printf '%s\n' "$stashes" | { n=0; while read -r c; do if [ -n "$c" ]; then git update-ref "refs/sortie/${p}stash/$n" "$c" || exit 1; n=$((n+1)); fi; done; } && ` +
		refsCmd + ` && printf '%s\n' "$refs" | { while IFS= read -r r; do if [ -n "$r" ]; then git update-ref "refs/sortie/${p}ref/${r#refs/}" "$r" || exit 1; fi; done; } && ` +
		`{ git symbolic-ref -q HEAD >/dev/null || git update-ref "refs/sortie/${p}detached" HEAD; } && ` +
		`if [ "$t" != "$(git rev-parse 'HEAD^{tree}')" ]; then ` +
		`git update-ref "refs/sortie/${p}wip" "` + snapshot("-p HEAD") + `"; fi && ` +
		linkedCmd(`if [ "$t" = "$(git -C "$w" rev-parse -q --verify 'HEAD^{tree}')" ]; then if git -C "$w" symbolic-ref -q HEAD >/dev/null; then c=; else c=$h; fi; elif [ -n "$h" ]; then c=`+snapshot(`-p "$h"`)+` || exit 1; else c=`+snapshot("")+` || exit 1; fi; `+
			`[ -z "$c" ] || git update-ref "refs/sortie/${p}worktree/${g##*/}" "$c" || exit 1`) + ` && git bundle create - --branches --glob='refs/sortie/*' ^` + remote.Quote(s.Base)
	// The bundle streams to the temp file, capped at maxBundleBytes; ErrOverflow fails pull.
	bundleW := textbound.NewBoundedWriter(f, maxBundleBytes)
	watch, pullCtx := stall.New(ctx, pullTimeout)
	err = watch.Err(v.RunCtx(pullCtx, cmd, nil, watch.Writer(bundleW), errW))
	watch.Stop()
	if err == nil {
		err = bundleW.Err()
	}
	v.Close()
	// Flush the bundle before fetching it: pull carries the only copy of
	// machine-only work, and rm/drain may wipe the machine right after it.
	// Unsynced, a power loss could lose the fetched refs too.
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	// Confirm empty bundle by size (header-only), not stderr alone (truncated packs can match).
	if err != nil && strings.Contains(errb.String(), "empty bundle") && isEmptyBundleFile(path) {
		if err := dropPulledRefs(ctx, s); err != nil {
			return err
		}
		fmt.Fprintln(a.Err, "==> no new commits on the machine")
		if a.json {
			return a.emit(pullResult{s.ID, []pullRef{}})
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("git bundle on the machine: %w: %s", err, textbound.RedactHome(textbound.SingleLine(errb.String())))
	}
	ns := "refs/remotes/sortie-" + s.ID
	commonDir, commonErr := commonGitDir(ctx, s.Dir)
	var preObjects map[string]objectStamp
	if commonErr == nil {
		preObjects = snapshotGitObjects(commonDir)
	}
	// By default git also creates every tag in the bundle, and a tag "main" wins over the branch main.
	if _, err := gitrepo.GitLimitCtx(ctx, pullTimeout, "-C", s.Dir, "fetch", "-q", "--no-tags", "--prune", path, "+refs/heads/*:"+ns+"/*", "+refs/sortie/*:"+ns+"/*"); err != nil {
		return err
	}
	// git fetch fsyncs nothing, and rm/drain may wipe the machine (the source)
	// right after pull returns: make the fetched objects, refs and their dirs
	// durable before acking, or a power loss loses the only copy.
	if commonErr != nil {
		commonDir, commonErr = commonGitDir(ctx, s.Dir)
		if commonErr != nil {
			return commonErr
		}
	}
	if err := syncFetchedRefsSince(commonDir, ns, preObjects); err != nil {
		return fmt.Errorf("pull is not durable on the local repo %s: %w (rerun pull before rm)", textbound.DisplayPath(s.Dir), err)
	}
	refs, err := gitrepo.GitCtx(ctx, "-C", s.Dir, "for-each-ref", "--format=%(refname:short) %(subject)", ns)
	if err != nil {
		return err
	}
	if a.json {
		res := pullResult{s.ID, []pullRef{}}
		for line := range strings.SplitSeq(refs, "\n") {
			if ref, subject, _ := strings.Cut(line, " "); ref != "" {
				res.Refs = append(res.Refs, pullRef{ref, textbound.SingleLine(subject)})
			}
		}
		return a.emit(res)
	}
	// Commit subjects are remote-controlled: strip controls/bidi.
	fmt.Fprintln(a.Out, textbound.Snippet(refs))
	return nil
}

// isEmptyBundleFile reports whether path holds only a v2 or v3 git bundle header
// (no prerequisite/ref lines and no pack data).
func isEmptyBundleFile(path string) bool {
	head, err := textbound.ReadCappedFile(path, 256)
	if err != nil {
		return false
	}
	s := string(head)
	if rest, ok := strings.CutPrefix(s, "# v2 git bundle\n"); ok {
		return rest == "" || rest == "\n"
	}
	rest, ok := strings.CutPrefix(s, "# v3 git bundle\n")
	if !ok {
		return false
	}
	for rest != "" {
		if rest == "\n" {
			return true
		}
		line, after, hasNL := strings.Cut(rest, "\n")
		if !hasNL || !strings.HasPrefix(line, "@") {
			return false
		}
		rest = after
	}
	return true
}

// lockPull waits for other pulls of session id. Each pull replaces the snapshot refs, on the machine and here,
// so two at once could drop the work the other had just saved.
func (a *App) lockPull(ctx context.Context, id string) (func(), error) {
	if err := ensureLogDir(a.journalDir()); err != nil {
		return nil, fmt.Errorf("journal directory: %w", textbound.RedactFSErr(err))
	}
	delay := 200 * time.Millisecond
	for told := false; ; told = true {
		unlock, err := lockJournalFile(filepath.Join(a.journalDir(), id+".pull.lock"))
		if err == nil {
			return unlock, nil
		}
		if !errors.Is(err, errOperationBusy) {
			return nil, fmt.Errorf("lock pull of %s: %w", id, textbound.RedactFSErr(err))
		}
		if !told {
			fmt.Fprintf(a.Err, "==> waiting for another pull of %s\n", id)
		}
		if err := a.sleep(ctx, delay); err != nil {
			return nil, err
		}
		delay = min(delay*2, time.Second)
	}
}

// commonGitDir returns the git dir that holds dir's objects and refs, which a linked worktree shares.
func commonGitDir(ctx context.Context, dir string) (string, error) {
	common, err := gitrepo.GitCtx(ctx, "-C", dir, "rev-parse", "--git-common-dir")
	if err == nil && !filepath.IsAbs(common) {
		common = filepath.Join(dir, common)
	}
	return common, err
}

type objectStamp struct {
	size  int64
	mtime time.Time
}

// walkGitObjects visits non-staging files in objects/pack and objects/??/.
func walkGitObjects(gitDir string, fn func(p string, e os.DirEntry, pack bool)) error {
	packDir := filepath.Join(gitDir, "objects", "pack")
	if ents, err := os.ReadDir(packDir); err == nil {
		for _, e := range ents {
			if !e.IsDir() && !strings.HasPrefix(e.Name(), "tmp_") {
				fn(filepath.Join(packDir, e.Name()), e, true)
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return textbound.RedactFSErr(err)
	}
	objDir := filepath.Join(gitDir, "objects")
	if ents, err := os.ReadDir(objDir); err == nil {
		for _, e := range ents {
			if !e.IsDir() || len(e.Name()) != 2 {
				continue
			}
			sub := filepath.Join(objDir, e.Name())
			if fents, ferr := os.ReadDir(sub); ferr == nil {
				for _, fe := range fents {
					if !fe.IsDir() && !strings.HasPrefix(fe.Name(), "tmp_") {
						fn(filepath.Join(sub, fe.Name()), fe, false)
					}
				}
			} else if !errors.Is(ferr, os.ErrNotExist) {
				return textbound.RedactFSErr(ferr)
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return textbound.RedactFSErr(err)
	}
	return nil
}

// snapshotGitObjects records size and modification time for existing pack and
// loose object files so a following pull syncs only newly written or changed objects.
func snapshotGitObjects(gitDir string) map[string]objectStamp {
	out := map[string]objectStamp{}
	_ = walkGitObjects(gitDir, func(p string, e os.DirEntry, _ bool) {
		if fi, err := e.Info(); err == nil {
			out[p] = objectStamp{size: fi.Size(), mtime: fi.ModTime()}
		}
	})
	return out
}

func objectUnchanged(pre map[string]objectStamp, p string, e os.DirEntry) bool {
	if pre == nil {
		return false
	}
	prev, ok := pre[p]
	if !ok {
		return false
	}
	fi, err := e.Info()
	if err != nil {
		return false
	}
	return fi.Size() == prev.size && fi.ModTime().Equal(prev.mtime)
}

// syncFetchedRefs fsyncs pulled pack/loose objects, refs/remotes/sortie-ID/*,
// packed-refs, and their containing directories deepest-first before pull acks.
// Missing paths (reused pack) are skipped.
func syncFetchedRefs(gitDir, ns string) error {
	return syncFetchedRefsSince(gitDir, ns, nil)
}

func syncFetchedRefsSince(gitDir, ns string, pre map[string]objectStamp) error {
	return syncFetchedRefsWith(gitDir, ns, pre, syncFile)
}

func syncFetchedRefsWith(gitDir, ns string, pre map[string]objectStamp, syncFn func(string) error) error {
	var files []string
	packDir := filepath.Join(gitDir, "objects", "pack")
	objDir := filepath.Join(gitDir, "objects")
	dirs := map[string]bool{
		packDir: true, objDir: true,
		filepath.Join(gitDir, "refs"): true, gitDir: true,
	}
	seen := map[string]bool{}
	// Loose objects: a bundle fetch normally writes a pack, but a small fetch can
	// land loose, so walk objects/??/*. Unchanged pre-existing objects are skipped
	// when a pre-fetch snapshot is provided.
	if err := walkGitObjects(gitDir, func(p string, e os.DirEntry, pack bool) {
		if pack {
			seen[p] = true
		}
		if !objectUnchanged(pre, p, e) {
			files = append(files, p)
		}
	}); err != nil {
		return err
	}
	refDir := filepath.Join(gitDir, filepath.FromSlash(ns))
	// The first pull creates refs/remotes/ and refs/remotes/sortie-ID/: sync every
	// dir from refDir up to gitDir, or a power loss can roll back the namespace.
	for d := refDir; ; {
		dirs[d] = true
		parent := filepath.Dir(d)
		if parent == filepath.Clean(gitDir) || parent == d {
			break
		}
		d = parent
	}
	if _, err := os.Stat(refDir); err == nil {
		if err := filepath.WalkDir(refDir, func(p string, de os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !de.IsDir() {
				files = append(files, p)
			}
			return nil
		}); err != nil {
			return textbound.RedactFSErr(err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return textbound.RedactFSErr(err)
	}
	packedRefs := filepath.Join(gitDir, "packed-refs")
	if _, err := os.Stat(packedRefs); err == nil {
		files = append(files, packedRefs)
	} else if !errors.Is(err, os.ErrNotExist) {
		return textbound.RedactFSErr(err)
	}
	for _, f := range files {
		if err := syncFn(f); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				// A sibling pull's staging temp (tmp_rev_* renamed to
				// pack-*.pack) vanished: not this fetch's to ack. The
				// sibling's sync covers its result, and the re-walk below
				// catches a pack renamed in meanwhile.
				continue
			}
			return fmt.Errorf("sync pulled file %s: %w", textbound.DisplayPath(f), err)
		}
		seen[f] = true
		dirs[filepath.Dir(f)] = true
	}
	// Re-walk packDir once so any pack renamed in by a concurrent pull is synced before ack.
	if ents, err := os.ReadDir(packDir); err == nil {
		for _, e := range ents {
			if e.IsDir() || strings.HasPrefix(e.Name(), "tmp_") {
				continue
			}
			p := filepath.Join(packDir, e.Name())
			if seen[p] {
				continue
			}
			if err := syncFn(p); err != nil {
				if errors.Is(err, os.ErrNotExist) {
					continue
				}
				return fmt.Errorf("sync pulled file %s: %w", textbound.DisplayPath(p), err)
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return textbound.RedactFSErr(err)
	}
	// Deepest first, the ancestor order session/store and logs use.
	ds := make([]string, 0, len(dirs))
	for d := range dirs {
		ds = append(ds, d)
	}
	slices.SortFunc(ds, func(a, b string) int { return len(b) - len(a) })
	for _, d := range ds {
		if _, err := os.Stat(d); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return textbound.RedactFSErr(err)
		}
		if err := textbound.SyncDir(d); err != nil {
			return fmt.Errorf("sync dir %s: %w", textbound.DisplayPath(d), textbound.RedactFSErr(err))
		}
	}
	return nil
}

// syncFile fsyncs one pulled file's bytes (SyncDir fsyncs only entries).
// ErrNotExist stays unredacted so the caller skips a vanished sibling
// temp; other errors are redacted.
func syncFile(path string) error {
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return err
		}
		return textbound.RedactFSErr(err)
	}
	serr := f.Sync()
	cerr := f.Close()
	if serr != nil {
		return textbound.RedactFSErr(serr)
	}
	return textbound.RedactFSErr(cerr)
}

// grokAgentStates reads every listed Grok agent's state in one call; tests swap it.
var grokAgentStates = backend.GrokAgentStates

// grokFeed is a running backend.GrokFeed. States reports false while it cannot vouch for them.
type grokFeed interface {
	States() (map[string]backend.Status, bool)
}

// followGrok follows the account's Grok agents in the background until ctx ends; tests swap it.
var followGrok = func(ctx context.Context, seed func(context.Context) (map[string]backend.Status, error), changed func(agent string, st backend.Status)) grokFeed {
	feed := &backend.GrokFeed{Seed: seed, Changed: changed}
	go feed.Follow(ctx)
	return feed
}

// nudge sends on a channel of size one, unless a value is already waiting there.
func nudge(wake chan<- struct{}) {
	select {
	case wake <- struct{}{}:
	default:
	}
}

// notTemplate reports whether format is one of docker's named --format values, not a Go template.
func notTemplate(format string) bool {
	return format == "json" || format == "table" || strings.HasPrefix(format, "table ")
}

// list runs ls. name is the spelling typed: ls, list or ps.
func (a *App) list(ctx context.Context, name string, args ...string) error {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	quiet := fs.Bool("quiet", false, "IDs only")
	fs.BoolVar(quiet, "q", false, "short for --quiet")
	format := fs.String("format", "", "Go template")
	watch := fs.Bool("watch", false, "repeat")
	sort := fs.String("sort", "created", "order")
	allFlag := fs.Bool("all", true, "all sessions")
	fs.BoolVar(allFlag, "a", true, "short for --all")
	var filters []string
	add := func(v string) error {
		k, val, _ := strings.Cut(v, "=")
		if val == "" {
			return errors.New("expected KEY=VALUE")
		}
		switch k {
		case "backend", "name", "profile", "label":
		case "status":
			if !backend.Status(val).Valid() {
				return errors.New("unknown status; use " + orList(backend.StatusNames()) + didYouMean(val, backend.StatusNames()))
			}
		default:
			return errors.New("unknown filter; use " + orList(listFilterKeys) + didYouMean(k, listFilterKeys))
		}
		filters = append(filters, v)
		return nil
	}
	fs.Func("filter", "filter", add)
	fs.Func("f", "filter", add)
	extra, help, err := a.parseMixed(fs, args)
	if help || err != nil {
		return err
	}
	if len(extra) != 0 {
		return usageErrf("%s takes no arguments; select one with --filter name=NAME", name)
	}
	if *quiet && a.json {
		return usageErrf("--quiet and -o json cannot be combined")
	}
	var tmpl *template.Template
	if *format != "" {
		if *quiet || a.json {
			return usageErrf("--format cannot be combined with --quiet or -o json")
		}
		if notTemplate(*format) {
			if *format == "json" {
				return usageErrf("--format takes a Go template; for JSON use sortie -o json %s", name)
			}
			return usageErrf("--format takes a Go template")
		}
		var err error
		if tmpl, err = template.New(name).Option("missingkey=error").Parse(*format); err != nil {
			return usageErrf("%s --format: %v", name, err)
		}
	}

	if !*allFlag {
		filters = append(filters, "status=running")
	}
	if !slices.Contains(listSortKeys, *sort) {
		return usageErrf("--sort expects %s%s", orList(listSortKeys), didYouMean(*sort, listSortKeys))
	}
	if !*watch {
		return a.listOnce(ctx, filters, *quiet, *sort, tmpl, nil, nil)
	}
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	changed := make(chan struct{}, 1)
	feed := sync.OnceValue(func() grokFeed {
		return followGrok(ctx, grokAgentStates, func(string, backend.Status) { nudge(changed) })
	})
	sshPool := newSSHWatchPool()
	sshPool.openAgent = a.openAgent
	defer sshPool.closeAll()
	for round := 0; ; round++ {
		if round > 0 && !a.json && !*quiet && tmpl == nil {
			fmt.Fprintln(a.Out) // between tables
		}
		if err := a.listOnce(ctx, filters, *quiet, *sort, tmpl, feed, sshPool); err != nil {
			return err
		}
		woken, err := a.sleepOr(ctx, 5*time.Second, changed)
		if woken {
			err = a.sleep(ctx, time.Second) // changes come in groups
		}
		if err != nil {
			return err
		}
	}
}

type sshWatchPool struct{ *probePool }

func newSSHWatchPool() *sshWatchPool {
	return &sshWatchPool{newProbePool(probeSpec{
		keep: func(s *session.Session) bool { return s.Backend == "ssh" },
		agentCall: func(ctx context.Context, ag *agent.Client, _ *session.Session) (string, error) {
			var ping agent.PingResult
			return "", ag.Call(ctx, "ping", nil, &ping)
		},
		streamSetup: func(*session.Session) string { return "" },
		streamBody:  ":",
	})}
}

func (p *sshWatchPool) probe(ctx context.Context, s *session.Session, refresh func(*vm.VM)) error {
	_, err := p.call(ctx, s, refresh)
	return err
}

// listOnce prints the sessions once. feed, for --watch, starts to follow the Grok agents on its first call
// and returns the feed. It is not called without a Grok session.
func (a *App) listOnce(ctx context.Context, filters []string, quiet bool, sort string, tmpl *template.Template, feed func() grokFeed, sshPool *sshWatchPool) error {
	all, err := a.Store.List()
	if err != nil {
		// List skips corrupt files (named here); the rest still list.
		a.writeErrLocked(fmt.Sprintf("warning: %s\n", textbound.SingleLine(textbound.RedactHome(err.Error()))))
	}
	stored := len(all) // before the filters
	noteEmpty := func() {
		if stored > 0 {
			a.note("no matching sessions")
		} else {
			a.note("no sessions")
		}
	}
	if sort != "created" {
		key := func(s *session.Session) string {
			switch sort {
			case "name":
				return cmp.Or(s.Name, s.ID)
			case "backend":
				return s.Backend
			default:
				return s.ProfileName()
			}
		}
		slices.SortStableFunc(all, func(x, y *session.Session) int { return strings.Compare(key(x), key(y)) })
	}
	status := ""
	for _, f := range filters {
		k, v, _ := strings.Cut(f, "=")
		if k == "status" {
			if status != "" && status != v {
				all = nil
			}
			status = v
			continue
		}
		all = slices.DeleteFunc(all, func(s *session.Session) bool {
			switch k {
			case "backend":
				return s.Backend != v
			case "profile":
				return s.ProfileName() != v && s.Profile != v // custom matches every script
			case "name":
				return s.Name != v
			default:
				return !slices.ContainsFunc(s.Labels, func(l string) bool { return l == v || strings.HasPrefix(l, v+"=") })
			}
		})
	}
	if quiet && status == "" {
		for _, s := range all {
			fmt.Fprintln(a.Out, s.ID)
		}
		return nil
	}
	if len(all) == 0 {
		if a.json {
			return a.emit(struct {
				Items []lsItem `json:"items"`
			}{[]lsItem{}})
		}
		if !quiet {
			noteEmpty()
		}
		return nil
	}
	states := make([]backend.Status, len(all))
	// Per-session probe causes (expired login, unreachable host,
	// unrebuildable backend), warned after the pool joins.
	probeErrs := make([]error, len(all))
	for i := range states {
		states[i] = backend.Unknown
	}
	var grokCount int
	for _, s := range all {
		if s.Backend == "grok" {
			grokCount++
		}
	}
	// Two or more Grok sessions share one account listing, read beside the pool:
	// Grok RPC latency swings by seconds, so N parallel per-agent reads wait for the
	// slowest of N.
	var grokStates map[string]backend.Status
	var grokErr error
	grokDone := make(chan struct{})
	followed := false
	if feed != nil && grokCount > 0 {
		grokStates, followed = feed().States()
	}
	shared := followed || grokCount > 1
	if shared && !followed {
		go func() {
			defer close(grokDone)
			pctx, cancel := context.WithTimeout(ctx, probeTimeout)
			defer cancel()
			grokStates, grokErr = grokAgentStates(pctx)
		}()
	} else {
		close(grokDone)
	}
	if sshPool != nil {
		sshPool.prune(all)
	}
	// Fixed worker pool: a goroutine per session would grow without bound as the
	// store accumulates sessions.
	runBoundedCtx(ctx, len(all), listProbes, func(i int) {
		if ctx.Err() != nil {
			return
		}
		b, err := statusBackendFor(all[i])
		if err != nil {
			probeErrs[i] = err
			return
		}
		// ssh Status is an SSH dial: probe once and refresh versions on that
		// connection. provider/cloud/agy use StatusErrOf (no dial; recorded versions).
		if all[i].Backend == "ssh" {
			// versionProbeTimeout (20s), the ssh backend's own Status
			// bound, not probeTimeout (a minute).
			pctx, pcancel := context.WithTimeout(ctx, versionProbeTimeout)
			var perr error
			if sshPool != nil {
				var refresh func(*vm.VM)
				if all[i].Gauntlet() {
					refresh = func(v *vm.VM) { a.refreshVersionsOn(ctx, v, all[i]) }
				}
				perr = sshPool.probe(pctx, all[i], refresh)
			} else {
				v, err := vm.Probe(pctx, connOf(all[i]))
				perr = err
				if perr == nil {
					if all[i].Gauntlet() {
						a.refreshVersionsOn(ctx, v, all[i])
					}
					v.Close()
				}
			}
			pcancel()
			if perr != nil {
				probeErrs[i] = fmt.Errorf("probe %s: %w", all[i].Addr, perr)
				return
			}
			states[i] = backend.Running
			return
		}
		// A cloud machine's state comes from the provider API; ls shows the
		// versions recorded at launch rather than dialing each running machine
		// (~4 s a connection over the relay) only to re-read them.
		read := true
		if all[i].Backend == "grok" && shared {
			<-grokDone
			st, ok := grokStates[all[i].Agent]
			// Over listProbes the listing is the only read. Otherwise an
			// agent it lacks or reports Unknown is read alone, which names
			// the cause.
			if ok && st != backend.Unknown || grokCount > listProbes {
				read = false
				if ok {
					states[i] = st
				}
			}
		}
		if read {
			pctx, cancel := context.WithTimeout(ctx, probeTimeout)
			states[i], probeErrs[i] = backend.StatusErrOf(pctx, b, all[i])
			cancel()
		}
	})
	<-grokDone
	for i, s := range all {
		states[i] = displayMachineState(s, states[i])
	}
	if grokErr != nil && grokCount > listProbes {
		a.writeErrLocked("warning: Grok fleet status unavailable; reporting unknown\n")
	}
	// One warning per failed probe, after the join so lines do not interleave.
	// A cancelled ctx explains Unknown rows itself.
	if ctx.Err() == nil {
		for i, perr := range probeErrs {
			if perr != nil {
				a.writeErrLocked(fmt.Sprintf("warning: %s: machine status unknown: %s\n", all[i].ID,
					textbound.SingleLine(textbound.RedactHome(perr.Error()))))
			}
		}
	}
	if status != "" {
		n := 0
		for i, s := range all {
			if string(states[i]) == status {
				all[n], states[n] = s, states[i]
				n++
			}
		}
		all, states = all[:n], states[:n]
	}
	if quiet {
		for _, s := range all {
			fmt.Fprintln(a.Out, s.ID)
		}
		return nil
	}
	if len(all) == 0 && !a.json {
		noteEmpty()
		return nil
	}
	if a.json || tmpl != nil {
		items := make([]lsItem, len(all))
		for i, s := range all {
			items[i] = lsItem{Name: optional(s.Name), Labels: append([]string{}, s.Labels...), ID: s.ID, Backend: s.Backend, Machine: string(states[i]), Repo: optional(s.Repo),
				Branch: optional(s.Branch), Profile: s.ProfileName(), Created: s.Created.UTC().Format(time.RFC3339),
				DeployKey: s.DeployKeyID != 0, SortieVersion: optional(s.SortieVersion),
				GauntletVersion: optional(s.GauntletVersion), MicroagentVersion: optional(s.MicroagentVersion),
				Dir: s.Dir, Host: sshHost(s),
				GPU: optional(s.GPU), GPUCount: optionalInt(s.GPUCount), CostPerHour: optionalFloat(s.CostPerHour)}
		}
		if tmpl != nil {
			var rendered bytes.Buffer
			for _, item := range items {
				rendered.Reset()
				if err := tmpl.Execute(&rendered, templateData(reflect.ValueOf(item))); err != nil {
					return usageErrf("%s --format: %v", tmpl.Name(), err)
				}
				rendered.WriteByte('\n')
				if _, err := rendered.WriteTo(a.Out); err != nil {
					return err
				}
			}
			return nil
		}
		return a.emit(struct {
			Items []lsItem `json:"items"`
		}{items})
	}
	t := table{
		head:     []string{"ID", "PROFILE", "BACKEND", "MACHINE", "REPO", "AGE", "KEY", "NAME", "SORTIE", "GAUNTLET", "MICROAGENT"},
		right:    []int{5},
		state:    []int{3},
		optional: []int{4, 6, 7, 8, 9, 10},
		spare:    []int{10, 9, 6, 8, 4, 5},
	}
	// One clock read, so ages in the table are comparable.
	now := a.now()
	for i, s := range all {
		var key, repo, age string
		if !s.Created.IsZero() {
			age = ageText(sessionAgeAt(now, s.Created))
		}
		if s.DeployKeyID != 0 {
			key = "yes"
		}
		if s.Repo != "" {
			repo = s.Repo + "@" + s.Branch
		}
		// No ARGS column: s.Args are free-form and may carry paths, prompts or
		// personal data; ID/REPO/AGE tell sessions apart. The args stay in the
		// operator's 0600/0700 session file.
		t.add(s.ID, s.ProfileName(), s.Backend, string(states[i]), repo,
			age, key, s.Name, s.SortieVersion, s.GauntletVersion, s.MicroagentVersion)
	}
	return a.printTable(&t)
}

// refreshVersionsOn reads installed gauntlet/microagent versions over an
// existing connection v and saves changes (keeps recorded versions on error).
func (a *App) refreshVersionsOn(ctx context.Context, v *vm.VM, s *session.Session) {
	ctx, cancel := context.WithTimeout(ctx, versionProbeTimeout)
	defer cancel()
	d := qSessionDir(s)
	out, err := v.OutputCtx(ctx, d+"/bin/gauntlet --version && "+d+"/bin/microagent --version")
	if err != nil {
		return
	}
	g, gok := releaseTag(out, 0, "gauntlet")
	m, mok := releaseTag(out, 1, "microagent")
	if !gok || !mok || (g == s.GauntletVersion && m == s.MicroagentVersion) {
		return
	}
	// Re-read: s was loaded before the probe, and saving that copy would undo a concurrent rm or
	// session update. A session gone since is left gone, and one a launch or rm holds is left to it.
	op, _, err := a.lockOperation(s.ID)
	if err != nil {
		return
	}
	defer op.unlock()
	fresh, err := a.Store.Load(s.ID)
	if err != nil {
		return
	}
	c := *fresh
	c.GauntletVersion, c.MicroagentVersion = g, m
	if err := a.Store.Save(&c); err != nil {
		a.writeErrLocked(fmt.Sprintf("warning: %s: cannot record installed versions: %s\n", s.ID,
			textbound.SingleLine(textbound.RedactHome(err.Error()))))
		return
	}
	// Only ls calls this, from workers that each own a distinct all[i]; wg.Wait
	// orders this write before the table reads it, so the row shows the refreshed
	// versions.
	*s = c
}

// releaseTag turns line `lineIndex` of `--version` output ("gauntlet 1.55.0") into the release tag
// recorded at launch ("v1.55.0"). lineIndex must be 0 or 1 (the two `--version` lines). Store.Save
// validates the result as remote input.
func releaseTag(out string, lineIndex int, name string) (string, bool) {
	lines := strings.Split(out, "\n")
	if len(lines) != 2 || lineIndex < 0 || lineIndex >= len(lines) {
		return "", false
	}
	f := strings.Fields(lines[lineIndex])
	if len(f) != 2 || f[0] != name {
		return "", false
	}
	return "v" + strings.TrimPrefix(f[1], "v"), true
}

// ageText shows an age in its two largest units, down to minutes: 227h55m is 9d11h.
func ageText(age time.Duration) string {
	minutes := int(age / time.Minute)
	switch hours := minutes / 60; {
	case minutes < 1:
		return "<1m"
	case hours < 1:
		return fmt.Sprintf("%dm", minutes)
	case hours < 24:
		return fmt.Sprintf("%dh%dm", hours, minutes%60)
	default:
		return fmt.Sprintf("%dd%dh", hours/24, hours%24)
	}
}

// sessionAgeAt returns display wall-clock age clamped at 0 (zero Created or
// backward clock steps return 0; never used for timeouts/retries).
func sessionAgeAt(now, created time.Time) time.Duration {
	if created.IsZero() {
		return 0
	}
	return max(now.Sub(created), 0).Round(time.Minute)
}

// ghLazy creates the sweep's GitHub client on the first gauntlet session: one credential
// failure must not strand the sessions that need no token.
type ghLazy struct {
	app   *App
	cli   *github.Client
	cause error
	tried bool
}

// forSession returns the client, creating it once for a gauntlet session.
func (g *ghLazy) forSession(ctx context.Context, s *session.Session) *github.Client {
	if !s.Gauntlet() || g.tried {
		return g.cli
	}
	g.tried = true
	var token string
	token, g.cause = github.TokenCtx(ctx)
	if g.cause == nil {
		g.cli = github.New(token).WithNow(g.app.Now).WithSleep(g.app.Sleep)
	}
	return g.cli
}

func (a *App) remove(ctx context.Context, args []string) error {
	defer outliveReader()()
	fs := flag.NewFlagSet("rm", flag.ContinueOnError)
	a.setUsage(fs, "sortie rm [-f] [--dry-run] [ID... | AGENT... | --all]", "Remove sessions and permanently delete their Grok conversations. Print each removed ID.\nWithout an ID, remove the newest session for this repo, or the only session.\nOne that fails or does not exist does not stop the rest.\nAGENT is an untracked Grok agent ID (bc-...) listed by doctor --backend=grok. Use rm --force AGENT.\n\nExample: sortie rm 20261207-150000 worker")
	dry := fs.Bool("dry-run", false, previewHelp)
	all := fs.Bool("all", false, "remove every session")
	force := fs.Bool("force", false, "allow removal of a cloud shell session or a machine with unpushed work or no connection")
	fs.BoolVar(force, "f", false, "short for --force")
	args, help, err := a.parseMixed(fs, args)
	if help || err != nil {
		return err
	}
	// Any ID conflicts with --all, valid or not: check before ID validity.
	if *all && len(args) > 0 {
		return usageErrf("rm takes IDs or --all, not both")
	}
	var ids, agents []string
	for _, id := range args {
		if !backend.ValidGrokAgentID(id) {
			ids = append(ids, id)
		} else if !slices.Contains(agents, id) {
			agents = append(agents, id)
		}
	}

	var targets []*session.Session
	var errs []error
	switch {
	case *all:
		// A corrupt file (skipped by List) fails --all closed: leaving it
		// behind would misreport the sweep and strand its machine/key. Fix
		// or delete it first (docs/recovery.md).
		if targets, err = a.Store.List(); err != nil {
			return err
		}
		if len(targets) == 0 {
			a.note("no sessions")
		}
	case len(args) == 0:
		s, err := a.resolve(ctx, "")
		if err != nil {
			return err
		}
		targets = []*session.Session{s}
	default:
		if targets, errs, err = a.resolveAll(ctx, ids); err != nil {
			return err
		}
	}
	if *dry {
		plan := []string{}
		for _, s := range targets {
			plan = append(plan, s.ID)
		}
		if len(plan)+len(agents) > 0 {
			a.note("Dry run. Without --dry-run, this removes:") // stdout stays a list of IDs
		}
		return errors.Join(append(errs, a.removalPlan(append(plan, agents...)))...)
	}
	gh := ghLazy{app: a}
	keys := cmp.Or(a.keys, &keySweep{})
	removed := []string{}
	done := func(id string) {
		removed = append(removed, id)
		if !a.json {
			fmt.Fprintln(a.Out, id)
		}
	}
	for _, s := range targets {
		client := gh.forSession(ctx, s)
		if s.DeployKeyID != 0 && client == nil {
			errs = append(errs, fmt.Errorf("session %s: deploy key %d cannot be deleted without a GitHub token: %w (it was not removed)", s.ID, s.DeployKeyID, gh.cause))
			continue
		}
		if err := a.removeOne(ctx, s, client, *force, keys); err != nil {
			errs = append(errs, fmt.Errorf("session %s: %w", s.ID, err))
		} else {
			done(s.ID)
		}
	}
	for _, id := range agents {
		if err := a.removeGrokAgent(ctx, id, *force); err != nil {
			errs = append(errs, err)
		} else {
			done(id)
		}
	}
	if a.json && (len(removed) > 0 || len(agents) == 0) {
		// What was removed, also when some sessions failed: Main adds the error envelope.
		if err := a.emit(struct {
			Removed []string `json:"removed"`
		}{removed}); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// prunable reports whether b's provider confirms s's agent archived, cancelled or expired; false for a backend
// that cannot say. Tests swap it.
var prunable = func(ctx context.Context, b backend.Backend, s *session.Session) (bool, error) {
	check, ok := b.(interface {
		Prunable(context.Context, *session.Session) (bool, error)
	})
	if !ok {
		return false, nil
	}
	return check.Prunable(ctx, s)
}

// probeStore asks every stored session's provider for terminal state through
// listProbes workers: each session costs a network round trip and a store
// accumulates sessions until pruned, so sequential latency grows with the store
// (each probe may wait up to probeTimeout). Results keep session order; probing
// is read-only, so the caller's removals stay sequential.
func probeStore(ctx context.Context, sessions []*session.Session) (stopped []bool, errs []error) {
	stopped = make([]bool, len(sessions))
	errs = make([]error, len(sessions))
	runBounded(len(sessions), listProbes, func(i int) {
		b, err := backendFor(sessions[i])
		if err != nil {
			errs[i] = err
			return
		}
		pctx, cancel := context.WithTimeout(ctx, probeTimeout)
		stopped[i], errs[i] = prunable(pctx, b, sessions[i])
		cancel()
	})
	return stopped, errs
}

// prune never contacts the guest or issues a release. Only a provider that
// can confirm terminal state is eligible.
func (a *App) prune(ctx context.Context, dry bool) error {
	sessions, err := a.Store.List()
	var errs []error
	if err != nil {
		if len(sessions) == 0 {
			return err
		}
		errs = append(errs, err) // names the records it cannot read, which are kept
	}
	stopped, probeErrs := probeStore(ctx, sessions)
	for i, s := range sessions {
		if probeErrs[i] == nil && stopped[i] { // the preview lists only what --yes accepts
			r, err := readOperation(filepath.Join(a.journalDir(), s.ID+".json"), s.ID)
			probeErrs[i] = cmp.Or(err, pendingRelease(s.ID, r.Phase))
		}
	}
	noteEmpty := func() {
		a.note("no archived, cancelled or expired Grok sessions to prune")
		if len(sessions) > 0 {
			a.note(plural(len(sessions), "other session") + " kept; list them with sortie ls, remove one with sortie rm ID")
		}
	}
	if dry {
		ids := []string{}
		for i, s := range sessions {
			if probeErrs[i] != nil {
				errs = append(errs, fmt.Errorf("session %s: %w", s.ID, probeErrs[i]))
			} else if stopped[i] {
				ids = append(ids, s.ID)
			}
		}
		switch {
		case len(ids) == 0 && len(errs) == 0:
			noteEmpty()
		case len(ids) > 0 && !a.json:
			fmt.Fprintln(a.Out, "Dry run. Use sortie prune --yes to forget these sessions.")
		}
		return errors.Join(append(errs, a.removalPlan(ids))...)
	}
	removed := []string{}
	gh := ghLazy{app: a}
	keys := &keySweep{}
	for i, s := range sessions {
		err := probeErrs[i]
		if err == nil && stopped[i] {
			client := gh.forSession(ctx, s)
			if s.DeployKeyID != 0 && client == nil {
				err = fmt.Errorf("deploy key cleanup requires a GitHub token: %w", gh.cause)
			} else {
				err = a.forgetPrunable(ctx, s, client, keys)
			}
			if err == nil {
				removed = append(removed, s.ID)
			}
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("session %s: %w", s.ID, err))
		}
	}
	if a.json {
		errs = append(errs, a.emit(struct {
			Removed []string `json:"removed"`
		}{removed}))
	} else if len(removed) == 0 && len(errs) == 0 {
		noteEmpty()
	}
	return errors.Join(errs...)
}

// removeGrokAgent deletes an untracked agent. Tracked agents need rm SESSION for checkout checks.
func (a *App) removeGrokAgent(ctx context.Context, id string, force bool) error {
	sessions, err := a.Store.List()
	if err != nil {
		return err
	}
	for _, s := range sessions {
		if s.Backend == "grok" && s.Agent == id {
			return fmt.Errorf("agent %s belongs to session %s; run sortie rm %s", id, s.ID, s.ID)
		}
	}
	if !force {
		return fmt.Errorf("no session tracks agent %s; rm --force %s deletes it without checkout checks", id, id)
	}
	return deleteGrokAgent(ctx, id)
}

// deleteGrokAgent is a var so tests can replace the provider call.
var deleteGrokAgent = backend.DeleteGrokAgent

// saveLastUsage records one last reading before rm deletes the Grok conversation or RunPod pod.
// A failed reading warns and does not stop the removal.
func (a *App) saveLastUsage(ctx context.Context, b backend.Backend, s *session.Session) {
	pctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	u, err := usageOf(pctx, b, s)
	if err != nil {
		kind := "token usage"
		if s.Backend == "runpod" {
			kind = "cost usage"
		}
		a.writeErrLocked(fmt.Sprintf("warning: could not read %s for session %s: %s\n", kind, s.ID, textbound.SingleLine(textbound.RedactHome(err.Error()))))
		return
	}
	a.recordUsage(s, u)
}

// ensureLogDir creates/tightens logDir (0700) and fsyncs each parent entered
// so power loss cannot drop logs/ID.log or ID.dropped after rm wipes the remote
// copy (docs/recovery.md). Fails closed on sync error.
func ensureLogDir(logDir string) error {
	created := textbound.MissingDirs(logDir)
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(logDir, 0o700); err != nil {
		return err
	}
	for _, d := range created {
		if err := textbound.SyncDir(filepath.Dir(d)); err != nil {
			return fmt.Errorf("sync log parent dir %s: %w", textbound.DisplayPath(filepath.Dir(d)), textbound.RedactFSErr(err))
		}
	}
	return nil
}

// removeOne saves the run log locally, refuses to drop unpushed work, wipes the
// session from the machine, releases it, deletes the deploy key and forgets the
// session. State goes last, so a failed step can be retried.
func (a *App) removeOne(ctx context.Context, s *session.Session, gh *github.Client, force bool, keys *keySweep) error {
	if err := ctx.Err(); err != nil { // Ctrl-C also ends the removals after the interrupted one
		return err
	}
	op, s, err := a.beginCleanup(s, gh)
	if err != nil || s == nil {
		return err
	}
	defer op.unlock()
	if err := op.confirmDrain(s, force); err != nil {
		return err
	}
	if op.phase == opReleased {
		return a.finishCleanup(ctx, op, s, gh, keys)
	}
	b, err := backendFor(s)
	if err != nil {
		return err
	}
	if op.phase != opDrained {
		if !s.Runs() && b.Cloud() && s.Agent != "" && !force {
			return errors.New("releasing this VM deletes its files; copy out what you need, then use rm --force")
		}
		if s.Runs() && s.Addr == "" && s.Agent != "" {
			if !force {
				return errors.New("agent has no recorded address, so its files cannot be inspected (sortie recover may find it; use --force to release it anyway)")
			}
			// A cloud session whose agent launched but whose address never
			// arrived may hold a checkout and log rm can never inspect: the same
			// unverified destruction as an unreachable machine with an address.
			// No Agent means nothing launched, so no remote work can be lost.
			if werr := a.recordUnverifiedDrop(s, "unreachable: no address recorded (agent launched, address never arrived); checkout and log never inspected",
				"no address recorded, releasing without saving its log"); werr != nil {
				return werr
			}
		}
		// An agy shell has no run to save, but its agent keeps the VM until drain leaves the release file.
		if s.Addr != "" && (s.Runs() || s.Backend == "agy") {
			pctx, cancel := context.WithTimeout(ctx, probeTimeout)
			v, err := vm.Probe(pctx, connOf(s))
			cancel()
			switch {
			case err != nil && ctx.Err() != nil: // interrupted: the machine may be reachable
				return ctx.Err()
			case err != nil && !force:
				return fmt.Errorf("machine unreachable, so its files cannot be inspected (use --force to remove the session anyway): %w", err)
			case err != nil && force:
				// --force forgets an unreachable session (ssh or cloud; cloud
				// Release destroys the remote-only checkout too) whose checkout,
				// log and unpushed work were never inspected: leave the same
				// durable evidence as a checked drop.
				if werr := a.recordUnverifiedDrop(s, "unreachable: "+err.Error(), "machine unreachable, releasing without saving its log"); werr != nil {
					return werr
				}
			default:
				err := a.drain(ctx, v, s, b.Cloud(), force)
				v.Close()
				if err != nil {
					return err
				}
			}
		}
		if err := op.mark(s, opDrained); err != nil {
			return err
		}
	}

	if s.Backend == "grok" && s.Agent != "" {
		a.saveLastUsage(ctx, b, s)
		err = deleteGrokAgent(ctx, s.Agent)
	} else {
		if s.Backend == "runpod" && s.Agent != "" {
			a.saveLastUsage(ctx, b, s)
		}
		err = b.Release(ctx, s)
	}
	if err != nil {
		return fmt.Errorf("release: %w", err)
	}
	if err := op.mark(s, opReleased); err != nil {
		return err
	}
	vm.MuxEvict(ctx, connOf(s))
	return a.finishCleanup(ctx, op, s, gh, keys)
}

// recordUnverifiedDrop fsyncs a dropped-work record for s before Release deletes
// the session file (the only pointer to its remote work), then reports where it
// went. notice names what could not be inspected. A write failure returns before
// anything is removed.
func (a *App) recordUnverifiedDrop(s *session.Session, reason, notice string) error {
	logDir := filepath.Join(a.Store.Dir, "logs")
	if err := ensureLogDir(logDir); err != nil {
		return fmt.Errorf("record unverified removal of session %s: %w (nothing was removed)", s.ID, err)
	}
	if err := addDroppedWork(logDir, s.ID, reason, a.now()); err != nil {
		return fmt.Errorf("record unverified removal of session %s: %w (nothing was removed)", s.ID, err)
	}
	a.writeErrLocked(fmt.Sprintf("==> %s: %s (--force); recorded in %s\n", s.ID, notice, textbound.DisplayPath(filepath.Join(logDir, s.ID+".dropped"))))
	return nil
}

// keySweep deletes deploy keys using one repo listing snapshot per command
// (shared by parallel removals; 404 counts as deleted; failures persist for the command).
type keySweep struct {
	repos sync.Map // repo -> *keyListing
}

type keyListing struct {
	turn    chan struct{} // of one, held while listing or reading
	listed  bool
	byTitle map[string][]int64 // NFC title -> ids
	err     error
}

// titleIDs returns the ids titled title in repo, listing repo on first use or waiting for the removal that
// does. An interrupted listing says nothing about repo and is not kept.
func (k *keySweep) titleIDs(ctx context.Context, gh *github.Client, repo, title string) ([]int64, error) {
	v, _ := k.repos.LoadOrStore(repo, &keyListing{turn: make(chan struct{}, 1)})
	l := v.(*keyListing)
	select {
	case l.turn <- struct{}{}:
		defer func() { <-l.turn }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if !l.listed {
		l.byTitle, l.err = gh.DeployKeyIDsByTitle(ctx, repo)
		l.listed = l.err == nil || ctx.Err() == nil
	}
	return l.byTitle[title], l.err
}

// skipKeySweep reports whether s can be forgotten although listing its repository's deploy keys failed
// with err. GitHub hides the keys from a token without admin rights, which could not have created one
// either, and from everyone once the repository is deleted. It names the key that may remain. A
// recorded key was created, so only a repository that is gone too lets it go.
func (a *App) skipKeySweep(ctx context.Context, gh *github.Client, s *session.Session, err error) bool {
	if !githubHidden(err) {
		return false
	}
	if s.DeployKeyID != 0 {
		if _, rerr := gh.RepoPrivate(ctx, s.Repo); !githubHidden(rerr) {
			return false
		}
	}
	a.writeErrLocked(fmt.Sprintf("==> %s: cannot list the deploy keys of %s (%s); if one is named \"sortie %s\", delete it under Settings > Deploy keys\n",
		s.ID, s.Repo, textbound.SingleLine(err.Error()), s.ID))
	return true
}

// githubHidden reports a 404 or 403 API reply ("GitHub GET PATH: 404 Not Found") that is not a rate limit.
func githubHidden(err error) bool {
	if err == nil {
		return false
	}
	_, status, _ := strings.Cut(err.Error(), ": ")
	return strings.HasPrefix(status, "404 ") || strings.HasPrefix(status, "403 ") && !strings.Contains(strings.ToLower(status), "rate limit")
}

func (a *App) forgetSession(ctx context.Context, s *session.Session, gh *github.Client, keys *keySweep) error {
	if err := a.closeBudget(ctx, s); err != nil {
		return err
	}
	// Sweep by title (catches unrecorded/duplicate keys from crashes or retries)
	// plus recorded ID separately if retitled.
	if s.Gauntlet() && gh != nil {
		title := "sortie " + s.ID
		ids, err := keys.titleIDs(ctx, gh, s.Repo, norm.NFC.String(title))
		if err != nil && !a.skipKeySweep(ctx, gh, s, err) {
			return fmt.Errorf("deploy key sweep: %w", err)
		}
		for _, id := range ids {
			if err := gh.DeleteDeployKey(ctx, s.Repo, id); err != nil {
				return fmt.Errorf("deploy key sweep: %w", err)
			}
		}
		if s.DeployKeyID != 0 && !slices.Contains(ids, s.DeployKeyID) {
			if err := gh.DeleteDeployKey(ctx, s.Repo, s.DeployKeyID); err != nil {
				return fmt.Errorf("deploy key: %w", err)
			}
		}
	} else if s.Gauntlet() {
		// Callers refuse a recorded DeployKeyID without a client, so only an unrecorded key can remain.
		// Its private half lived in the session dir on the machine.
		a.writeErrLocked(fmt.Sprintf("==> %s: no GitHub token, so a deploy key \"sortie %s\" left by an interrupted launch was not looked for; check %s under Settings > Deploy keys\n", s.ID, s.ID, s.Repo))
	}
	if err := a.Store.Remove(s.ID); err != nil {
		return err
	}
	a.record(s, "removed", nil)
	if err := a.invalidateCollection(s); err != nil {
		a.writeErrLocked("warning: unable to clear local collection record\n")
	}
	a.writeErrLocked(fmt.Sprintf("==> removed %s\n", s.ID))
	return nil
}

// sessionGone reports whether the machine has no session dir: a previous rm wiped
// it (and saved the log) but died before forgetting the session, or it was
// deleted by hand. Absence means nothing remains to lose. A probe error is not
// "gone": drain fails closed on it, so a transient failure cannot skip the log
// save and work check.
func sessionGone(ctx context.Context, v *vm.VM, s *session.Session) (bool, error) {
	out, err := v.OutputCtx(ctx, "test -d "+remote.Path(sessionDirPath(s))+" && echo present || echo gone")
	if err != nil {
		return false, fmt.Errorf("check the machine for the session directory: %w", err)
	}
	switch out {
	case "gone":
		return true, nil
	case "present":
		return false, nil
	default:
		return false, fmt.Errorf("check the machine for the session directory: bad reply %q", textbound.Snippet(out))
	}
}

// drain saves the log, checks unpushed work, and wipes the remote session dir.
// Without force, probe/log/work failures abort before wipe (fail closed);
// interrupts always abort before wipe. Already-wiped dirs converge without
// re-saving logs; cloud VMs always get the release signal.
func (a *App) drain(ctx context.Context, v *vm.VM, s *session.Session, cloud, force bool) error {
	gone, err := sessionGone(ctx, v, s)
	if err != nil {
		return err
	}
	if gone {
		if cloud { // the release file may not have been written with the wipe
			return v.RunCtx(ctx, cloudMarkerCmd(backend.ReleaseFile)+" && "+cloudMarkerCmd(backend.LegacyReleaseFile), nil, nil, nil)
		}
		return nil
	}
	logDir := filepath.Join(a.Store.Dir, "logs")
	if err := ensureLogDir(logDir); err != nil {
		return err
	}
	if err := v.RunCtx(ctx, stopRunCmd(s), nil, nil, nil); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// A dead docker daemon fails the container check; --force must still get past it.
		if !force {
			return fmt.Errorf("stop the remote run before saving its files: %w (nothing was removed; --force removes it anyway)", err)
		}
		a.writeErrLocked(fmt.Sprintf("==> %s: cannot stop the remote run (%s); removing anyway (--force)\n", s.ID, textbound.SingleLine(textbound.RedactHome(err.Error()))))
	}
	logPath := filepath.Join(logDir, s.ID+".log")
	if err := a.saveRunLog(ctx, v, logDir, logPath, s); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !force {
			if errors.Is(err, errLogUnchanged) {
				// The saved log is intact and nothing was wiped: report
				// the transfer failure as is.
				return err
			}
			return fmt.Errorf("save run log to %s: %w (sortie rm --force forgets the log too)", textbound.DisplayPath(logPath), err)
		}
		if errors.Is(err, errLogUnchanged) {
			a.writeErrLocked(fmt.Sprintf("==> %s: %s (--force)\n", s.ID, textbound.SingleLine(textbound.RedactHome(err.Error()))))
		} else {
			a.writeErrLocked(fmt.Sprintf("==> %s: cannot save run log (%s); removing anyway (--force)\n", s.ID, textbound.SingleLine(textbound.RedactHome(err.Error()))))
		}
	}
	if !s.Gauntlet() { // a script profile has no checkout to check
		return wipeSessionDir(ctx, v, s, cloud)
	}
	// git log --stdin stops at a blank line, which an empty $refs or $stashes would be.
	// -n maxDrainCheckLines+1 bounds the transfer; the extra line proves the
	// listing exceeded the cap. A merge's combined diff leaves out what a parent already has.
	base := remote.Quote(s.Base)
	const heads = `{ git worktree list --porcelain | sed -n '/^HEAD 0*$/d; s/^HEAD //p'; printf '%s\n%s\n' "$refs" "$stashes" | sed '/^$/d'; }`
	const unsavedRevs = ` --stdin HEAD --branches --not --remotes`
	out, checkErr := v.LongOutputCtx(ctx, worktreeCmd(s)+` && `+nestedCmd+` && `+lfsCmd+` && { [ "$t" = "$(git rev-parse 'HEAD^{tree}')" ] || echo "$t uncommitted changes"; } && `+
		`nested . "$t" `+base+` "" && lfs git diff-tree -r HEAD "$t" && `+
		linkedCmd(`[ "$t" = "$(git -C "$w" rev-parse -q --verify 'HEAD^{tree}')" ] || echo "$t uncommitted changes"; nested "$w" "$t" `+base+` "" || exit 1; `+
			`lfs git diff-tree -r "${h:-$(git hash-object -t tree /dev/null)}" "$t" || exit 1`)+` && `+
		stashesCmd+` && `+refsCmd+` && `+heads+` | lfs git -c log.showRoot=true log --format= --raw --no-abbrev --no-renames -c`+unsavedRevs+` && `+
		heads+` | `+fmt.Sprintf("git log -n %d --format='%%H %%s'", maxDrainCheckLines+1)+unsavedRevs)
	// Over the cap is a failed check (.dropped records "unchecked:").
	if checkErr == nil && out != "" && workCheckLines(out) > maxDrainCheckLines {
		checkErr = fmt.Errorf("machine work check lists more than %d lines", maxDrainCheckLines)
	}
	var unsaved string
	if checkErr == nil {
		unsaved = notLocalCtx(ctx, s.Dir, out)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if checkErr != nil {
		if !force {
			return fmt.Errorf("check the machine for work that is neither on GitHub nor pulled: %w (nothing was removed; --force drops it)", checkErr)
		}
		// No check result to list, but record that an unverified wipe happened.
		if err := addDroppedWork(logDir, s.ID, "unchecked: "+checkErr.Error(), a.now()); err != nil {
			return fmt.Errorf("record unchecked dropped work for session %s: %w (nothing was removed)", s.ID, err)
		}
		a.writeErrLocked(fmt.Sprintf("==> %s: cannot check for unsaved work (%s); removing anyway (--force); recorded in %s\n", s.ID, textbound.SingleLine(textbound.RedactHome(checkErr.Error())), textbound.DisplayPath(filepath.Join(logDir, s.ID+".dropped"))))
	} else if unsaved != "" {
		if !force {
			// Count only: subjects are free-form personal text, kept out
			// of shareable stderr (--force records them in the 0600 .dropped file).
			n := strings.Count(strings.TrimSpace(unsaved), "\n") + 1
			hint := "sortie pull fetches the commits"
			if _, nested, ok := strings.Cut("\n"+unsaved, "\n"+nestedPrefix); ok {
				path, _, _ := strings.Cut(nested, ": ")
				hint += ", but not those in submodule " + textbound.Snippet(path) + ": push or copy them from the machine"
			}
			if strings.Contains("\n"+unsaved, "\n"+lfsPrefix) {
				hint += ", but not the content of Git LFS files: push or copy it from the machine"
			}
			return fmt.Errorf("the machine has %s of work that is neither on GitHub nor pulled (%s; --force drops it)", plural(n, "line"), hint)
		}
		// --force drops the work, never silently: fsynced evidence (SHAs + subjects)
		// outlives the session file in the state dir. A failed evidence write fails
		// closed even under --force.
		if err := addDroppedWork(logDir, s.ID, unsaved, a.now()); err != nil {
			return fmt.Errorf("record dropped work for session %s: %w (nothing was removed)", s.ID, err)
		}
		a.writeErrLocked(fmt.Sprintf("==> %s: dropping work that is neither on GitHub nor pulled (--force); SHAs recorded in %s\n", s.ID, textbound.DisplayPath(filepath.Join(logDir, s.ID+".dropped"))))
	}
	return wipeSessionDir(ctx, v, s, cloud)
}

// wipeSessionDir names the directory in its error: on a server that is kept, the user may have to delete it.
func wipeSessionDir(ctx context.Context, v *vm.VM, s *session.Session, cloud bool) error {
	if err := runLaunchCommand(ctx, v, removeSessionCmd(s, cloud), nil); err != nil {
		return fmt.Errorf("remove %s on the machine: %w", sessionDirPath(s), err)
	}
	return nil
}

// isObjectID reports whether sha is a full git object id: 40 hex digits in a
// SHA-1 repo, 64 in a SHA-256 one. Short (abbreviated) ids are not.
func isObjectID(sha string) bool {
	return (len(sha) == 40 || len(sha) == 64) && textbound.IsHex(sha)
}

// workCheckLines counts the commits in rm's work check: one line each, less the
// "<tree> uncommitted changes" marker of each worktree that differs from its
// HEAD. Counting the markers would fail a complete listing that reaches the
// cap, losing the SHA evidence to "unchecked:".
func workCheckLines(out string) int {
	n := strings.Count(out, "\n") + 1 // OutputCtx trims one trailing newline
	for line := range strings.SplitSeq(out, "\n") {
		if sha, rest, ok := strings.Cut(line, " "); !ok || rest != "uncommitted changes" || !isObjectID(sha) {
			break // the markers come first
		}
		n--
	}
	return n
}

// errLogUnchanged marks a failed log transfer that left the previously saved
// log (possibly the only surviving copy) untouched.
var errLogUnchanged = errors.New("log transfer failed; saved log unchanged")

// saveRunLog transfers the machine log to a temp fsynced beside logPath, then
// renames it over logPath and fsyncs the dir. A failed or empty transfer never
// truncates a saved log: the temp publishes only after a complete transfer. A
// missing machine log with no prior copy publishes nothing. Of a log over maxLogBytes it saves the end.
func (a *App) saveRunLog(ctx context.Context, v *vm.VM, logDir, logPath string, s *session.Session) error {
	// Sweep this ID's temps (up to maxLogBytes each) a SIGKILLed rm never removed
	// (here or in writeDroppedWorkAt). Only this ID's prefix, so a concurrent rm of
	// another session keeps its live temp; StaleTempMaxAge is far past any live
	// temp's age. A stranded temp stays until that ID's next rm.
	textbound.PruneStaleTempsAt(logDir, s.ID+".*.tmp", textbound.StaleTempMaxAge, a.now())
	tmp, err := os.CreateTemp(logDir, s.ID+".*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if err := tmp.Chmod(0o600); err != nil {
		cerr := tmp.Close()
		return fmt.Errorf("%w: chmod: %w", errLogUnchanged, errors.Join(err, cerr))
	}
	logW := textbound.NewBoundedWriter(tmp, int64(maxLogBytes))
	log := remote.Path(sessionDirPath(s) + "/run.log")
	// Refusing a longer log would keep the machine: no removal without --force could ever finish.
	// cat takes the others, as the macOS tail can exit 0 on what it cannot read.
	rerr := v.RunCtx(ctx, fmt.Sprintf(`if [ -e %[1]s ] || [ -L %[1]s ]; then if [ "$(wc -c <%[1]s)" -gt %[2]d ]; then tail -c %[2]d %[1]s; else cat %[1]s; fi; fi`, log, maxLogBytes), nil, logW, nil)
	if rerr == nil {
		rerr = logW.Err()
	}
	var serr error
	if rerr == nil {
		serr = tmp.Sync()
	}
	cerr := errors.Join(serr, tmp.Close())
	if rerr != nil || cerr != nil {
		return fmt.Errorf("%w: %w", errLogUnchanged, errors.Join(rerr, cerr))
	}
	st, err := os.Stat(tmpPath)
	if err != nil {
		return err
	}
	if st.Size() == 0 {
		if _, err := os.Stat(logPath); err == nil {
			return fmt.Errorf("%w: machine log is empty but %s already holds the run", errLogUnchanged, textbound.DisplayPath(logPath))
		}
		return nil
	}
	if err := os.Rename(tmpPath, logPath); err != nil {
		return fmt.Errorf("%w: rename: %w", errLogUnchanged, err)
	}
	if err := textbound.SyncDir(logDir); err != nil {
		return fmt.Errorf("sync log dir %s: %w", textbound.DisplayPath(logDir), textbound.RedactFSErr(err))
	}
	cut := ""
	if st.Size() == int64(maxLogBytes) {
		cut = fmt.Sprintf(" (only its last %d MiB)", maxLogBytes>>20)
	}
	a.writeErrLocked(fmt.Sprintf("==> log saved to %s%s\n", textbound.DisplayPath(logPath), cut))
	return nil
}

// addDroppedWork adds a record to the evidence of an earlier rm --force that failed after writing it:
// what that attempt destroyed can no longer be listed. The caller holds the operation lock.
func addDroppedWork(logDir, id, record string, now time.Time) error {
	old, err := textbound.ReadCappedFile(filepath.Join(logDir, id+".dropped"), maxLogBytes)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return textbound.RedactFSErr(err)
	}
	prior := strings.TrimSuffix(string(old), "\n")
	switch {
	case prior == "":
	case strings.Contains("\n"+prior+"\n", "\n"+record+"\n"):
		record = prior
	default:
		record = prior + "\n" + record
	}
	return writeDroppedWorkAt(logDir, id, record, now)
}

// writeDroppedWorkAt fsyncs the list of machine-only commits a --force rm is about
// to destroy, so the evidence outlives the session file and a crash. A unique temp
// renamed over the target publishes one whole record even when concurrent --force
// rm runs race; in-place writes would tear the file.
func writeDroppedWorkAt(logDir, id, unsaved string, now time.Time) error {
	path := filepath.Join(logDir, id+".dropped")
	textbound.PruneStaleTempsAt(logDir, id+".*.tmp", textbound.StaleTempMaxAge, now)
	return textbound.WriteFileAtomic(path, []byte(unsaved+"\n"), textbound.AtomicWriteOptions{
		Pattern: id + ".*.tmp",
		Perm:    0o600,
		SyncDir: true,
	})
}

// notLocalCtx drops the lines ("<sha> <what>") whose object the local repo already has: commits, and the
// tree of uncommitted work, both fetched by pull. One `git cat-file --batch-check` process answers every
// SHA. On any lookup failure every line is kept, so rm refuses rather than guesses the work is safe.
func notLocalCtx(ctx context.Context, repoDir, lines string) string {
	var keep []string
	var shas []string
	for line := range strings.Lines(lines) {
		line = strings.TrimRight(line, "\n")
		if line == "" {
			continue
		}
		keep = append(keep, line)
		sha, _, _ := strings.Cut(line, " ")
		if isObjectID(sha) {
			shas = append(shas, sha)
		}
	}
	have := localObjectsCtx(ctx, repoDir, shas)
	if len(have) == 0 {
		return strings.Join(keep, "\n")
	}
	kept := keep[:0]
	for _, line := range keep {
		sha, _, _ := strings.Cut(line, " ")
		if have[sha] {
			continue
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n")
}

// localObjectsCtx reports which of the SHAs exist in repoDir; a run failure or a short reply returns nil,
// which the caller reads as "unknown, keep all".
func localObjectsCtx(ctx context.Context, repoDir string, shas []string) map[string]bool {
	if len(shas) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	out, err := gitrepo.GitStdinCtx(ctx, strings.NewReader(strings.Join(shas, "\n")+"\n"), "-C", repoDir, "cat-file", "--batch-check=%(objectname)")
	if err != nil {
		return nil
	}
	// Replies in query order: "<sha>" when present, "<sha> missing" when not. Only a bare
	// "<sha>" line counts as present.
	var replies []string
	for line := range strings.Lines(out) {
		replies = append(replies, strings.TrimSuffix(strings.TrimRight(line, "\n"), "\r"))
	}
	if len(replies) != len(shas) {
		return nil // a short or long reply cannot be matched to queries; keep every line
	}
	have := make(map[string]bool, len(shas))
	for i, sha := range shas {
		if replies[i] == sha {
			have[sha] = true
		}
	}
	return have
}

// worktreeCmd enters the checkout and sets $t to the tree of everything in it, untracked files included
// and ignored ones not, through a scratch index so the machine's own index and files stay untouched. It sets
// $since for refsCmd to a day before the launch, as the two clocks can differ.
func worktreeCmd(s *session.Session) string {
	q := remote.Path(wipIndexPath(s))
	// EXIT trap cleans scratch index + .lock (via $WIP_IDX to avoid nested-quote
	// breakage); HUP/PIPE/TERM trap ensures non-bash shells run EXIT on drop.
	return fmt.Sprintf(`WIP_IDX=%[2]s && cd %[1]s && trap 'rm -f "$WIP_IDX" "$WIP_IDX.lock"' EXIT && trap 'exit 1' HUP PIPE TERM && rm -f %[2]s %[2]s.lock && { cp "$(git rev-parse --git-dir)/index" %[2]s 2>/dev/null; true; } && `+
		`GIT_INDEX_FILE=%[2]s git add -A && t=$(GIT_INDEX_FILE=%[2]s git write-tree) && rm -f %[2]s %[2]s.lock && since=%[3]d`, remote.Path(s.Workdir), q, s.Created.AddDate(0, 0, -1).Unix())
}

// wipIndexSeq disambiguates wipIndexPath's fallback name within one process.
var wipIndexSeq atomic.Uint64

// wipIndexPath returns a per-call unique scratch-index path in the session dir, so
// concurrent pulls (or pull and rm's work check) cannot collide on one index's
// .lock or read a half-built index. worktreeCmd's EXIT trap removes it. A rand
// failure keeps the name unique (pid plus a per-process counter) instead of
// sharing one fixed index that concurrent callers race on.
func wipIndexPath(s *session.Session) string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%s/wip-index-%d-%d", sessionDirPath(s), os.Getpid(), wipIndexSeq.Add(1))
	}
	return sessionDirPath(s) + "/wip-index-" + hex.EncodeToString(b[:])
}

// resumer is a backend whose agent can end its turn early and be asked to hold its VM again (grok).
type resumer interface {
	Resume(context.Context, *session.Session) (bool, error)
}

// wakeEvery is how often an interactive attach/ssh pokes a --no-hold Grok VM without a turn.
var wakeEvery = 4 * time.Minute

// resumeWhile starts the background agent-hold loop for interactive attach and
// ssh and returns the join func (defer it): every resumeEvery it asks a resumable
// backend's agent to keep holding its VM while the interactive session goes, or
// for --no-hold Grok sessions wakes the VM via file read every wakeEvery.
// Other backends get no loop; the join is still safe.
func (a *App) runEvery(ctx context.Context, every time.Duration, fn func(context.Context)) func() {
	actx, stop := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Go(func() {
		for a.sleep(actx, every) == nil {
			fn(actx)
		}
	})
	return func() {
		stop()
		wg.Wait()
	}
}

func (a *App) resumeWhile(ctx context.Context, s *session.Session) func() {
	if s.NoHold && canWake(s) {
		b, err := wakeBackendFor(s)
		if err != nil {
			return func() {}
		}
		w, ok := b.(waker)
		if !ok {
			return func() {}
		}
		return a.runEvery(ctx, wakeEvery, func(actx context.Context) {
			pctx, cancel := context.WithTimeout(actx, probeTimeout)
			_ = w.Wake(pctx, s)
			cancel()
		})
	}
	if !canResume(s) {
		return func() {}
	}
	return a.runEvery(ctx, resumeEvery, func(actx context.Context) {
		a.resumeAgent(actx, s, true)
	})
}

// canResume reports whether s's backend has cloud agents resumeAgent can re-open.
func canResume(s *session.Session) bool {
	if s.NoHold {
		return false
	}
	b, err := backendFor(s)
	if err != nil || !b.Cloud() {
		return false
	}
	_, ok := b.(resumer)
	return ok
}

// wakeOnce pokes a Grok VM once via /proc/uptime read without starting an agent turn.
func (a *App) wakeOnce(ctx context.Context, s *session.Session) {
	if !canWake(s) {
		return
	}
	b, err := wakeBackendFor(s)
	if err != nil {
		return
	}
	w, ok := b.(waker)
	if !ok {
		return
	}
	pctx, cancel := context.WithTimeout(ctx, probeTimeout)
	_ = w.Wake(pctx, s)
	cancel()
}

// resumeAgent reopens an ended cloud-agent turn while a run is active (skips --no-hold).
// Failures warn without failing the caller; declined agents warn once. raw uses "\r\n" for attach.
func (a *App) resumeAgent(ctx context.Context, s *session.Session, raw bool) bool {
	if s.NoHold {
		return false
	}
	b, err := statusBackendFor(s)
	if err != nil || !b.Cloud() {
		return false
	}
	r, ok := b.(resumer)
	return ok && a.resumeWith(ctx, r, s, raw)
}

func (a *App) resumeWith(ctx context.Context, r resumer, s *session.Session, raw bool) bool {
	lead, nl := "", "\n"
	if raw {
		lead, nl = "\r\n", "\r\n"
	}
	pctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	resumed, err := r.Resume(pctx, s)
	if errors.Is(err, backend.ErrDeclined) {
		if _, warned := a.declined.LoadOrStore(s.Agent, true); warned {
			return false
		}
	}
	switch {
	case err != nil && ctx.Err() == nil:
		a.writeErrLocked(fmt.Sprintf("%s==> warning: %s%s", lead, textbound.SingleLine(textbound.RedactHome(err.Error())), nl))
	case resumed:
		a.auditAction(s, "resume", nil)
		a.writeErrLocked(fmt.Sprintf("%s==> agent %s had ended its turn while the run goes on; asked it to hold the VM again%s", lead, s.Agent, nl))
	}
	return resumed
}

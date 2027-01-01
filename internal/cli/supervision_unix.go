//go:build unix

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/textbound"
)

const monitorSupported = true

// The child inherits the locked plan to prevent duplicate cleanup on concurrent starts.
func startMonitor(path string, start bool) (bool, error) {
	const maxPlanRetries = 8
	for range maxPlanRetries {
		f, err := textbound.OpenNoFollowRegular(path)
		if err != nil {
			return false, err
		}
		info, err := f.Stat()
		if err != nil {
			_ = f.Close()
			return false, err
		}
		// Only a monitor holds an exclusive lock for longer than its start. A probe shares its lock, so
		// neither another probe nor a start takes it for a monitor.
		fd, how := int(f.Fd()), syscall.LOCK_SH
		if start {
			how = syscall.LOCK_EX
		}
		locked := false
		for {
			if err = syscall.Flock(fd, how|syscall.LOCK_NB); !errors.Is(err, syscall.EWOULDBLOCK) {
				break
			}
			if !start || errors.Is(syscall.Flock(fd, syscall.LOCK_SH|syscall.LOCK_NB), syscall.EWOULDBLOCK) {
				locked = true
				break
			}
			// Held through the pause, the shared lock would keep out another start in this loop.
			if err = syscall.Flock(fd, syscall.LOCK_UN); err != nil {
				_ = f.Close()
				return false, err
			}
			monitorPause()
		}
		if locked {
			fi, lerr := os.Lstat(path)
			_ = f.Close()
			if lerr != nil {
				return false, lerr
			}
			if !os.SameFile(info, fi) {
				continue
			}
			return true, nil
		}
		if err != nil {
			_ = f.Close()
			return false, err
		}
		fi, lerr := os.Lstat(path)
		if lerr != nil {
			_ = f.Close()
			return false, lerr
		}
		if !os.SameFile(info, fi) {
			_ = f.Close()
			continue
		}
		if !start {
			_ = f.Close()
			return false, nil
		}
		exe, err := monitorExe()
		if err != nil {
			_ = f.Close()
			return false, err
		}
		cmd := exec.Command(exe, filepath.Base(path))
		cmd.Args[0] = monitorName
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		cmd.ExtraFiles = []*os.File{f}
		if err = cmd.Start(); err != nil {
			_ = f.Close()
			return false, err
		}
		_ = f.Close()
		go cmd.Wait()
		return true, nil
	}
	return false, errors.New("monitor plan kept changing during start")
}

func monitorMain(ctx context.Context, args []string) (code int) {
	if len(args) != 1 || !session.ValidID(args[0]) {
		return 1
	}
	a := &App{Store: session.DefaultStore(), Out: io.Discard, Err: io.Discard}
	id := args[0]
	path := filepath.Join(a.Store.Dir, "supervisor", id)
	f := os.NewFile(3, path)
	if f == nil {
		return 1
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return 1
	}
	matches := func() bool { fi, err := os.Lstat(path); return err == nil && os.SameFile(info, fi) }
	var p monitorPlan
	if !matches() || syscall.Flock(3, syscall.LOCK_EX|syscall.LOCK_NB) != nil || json.NewDecoder(f).Decode(&p) != nil {
		return 1
	}
	syscall.CloseOnExec(3)
	end := a.startAudit("monitor", []string{id}, false) // the background process of a supervised run
	defer func() { end(code) }()
	return runMonitor(ctx, a, id, path, p, matches)
}

// monitorTries spreads attempts at a stop or removal over about two hours, so a sleeping laptop
// or an unreachable machine does not leave a workload past its deadline.
const monitorTries = 16

func (a *App) monitorRetry(ctx context.Context, matches func() bool, do func() error) bool {
	for i := range monitorTries {
		if do() == nil {
			return true
		}
		if a.sleep(ctx, min(15*time.Second<<i, 10*time.Minute)) != nil || !matches() {
			break
		}
	}
	return false
}

// superseded reports whether the workload of session id must stay stopped: a Compose replacement took over
// its work, or its removal has begun.
func (a *App) superseded(id string, phase operationPhase) bool {
	if phase == opCleaning || phase == opDrained || phase == opReleased {
		return true
	}
	all, _ := a.Store.List() // readable sessions, also beside a corrupt one
	return slices.ContainsFunc(all, func(s *session.Session) bool {
		return slices.Contains(s.Labels, "compose-replaces="+id)
	})
}

func runMonitor(ctx context.Context, a *App, id, path string, p monitorPlan, matches func() bool) int {
	if p.Retries < 0 || p.Retries > maxRestartRetries {
		return 1
	}
	var tunnels [][2]string
	if p.Publish != "" {
		for _, spec := range append([]string{p.Publish}, p.PublishMore...) {
			l, r, err := ports(spec)
			if err != nil {
				return 1
			}
			tunnels = append(tunnels, [2]string{l, r})
		}
	}
	var wait context.Context
	var cancel context.CancelFunc
	if p.Deadline.IsZero() {
		wait, cancel = context.WithCancel(ctx)
	} else {
		wait, cancel = context.WithDeadline(ctx, p.Deadline)
	}
	var shared *sharedVM
	if len(tunnels) > 0 {
		shared = &sharedVM{}
		defer shared.close()
	}
	var forwarding sync.WaitGroup
	defer func() {
		cancel()
		forwarding.Wait()
	}()
	retriesPath := path + ".retries-" + strconv.FormatInt(p.Created.UnixNano(), 10)
	retries := 0
	if p.Retries > 0 {
		err := readRegularJSON(retriesPath, 32, &retries)
		if err != nil && !errors.Is(err, os.ErrNotExist) || retries < 0 || retries > p.Retries {
			return 1
		}
	}
	retry := func(ctx context.Context, do func() error) bool {
		return a.monitorRetry(ctx, matches, func() error {
			err := do()
			if _, loadErr := a.Store.Load(id); errors.As(loadErr, new(session.NotFoundError)) {
				return nil // removed meanwhile, so nothing is left to stop or remove
			}
			return err
		})
	}
	held := false // stopped at Deadline, waiting for Expires
	// Timers can stand still while the computer sleeps, so the clock ends wait, too.
	passed := func() bool {
		t := p.Deadline
		if held {
			t = p.Expires
		}
		return !t.IsZero() && !a.now().Before(t)
	}
	pause := func(d time.Duration) {
		if passed() {
			cancel()
		} else {
			_ = a.sleep(wait, d)
		}
	}
	cursor := runStateCursor{openAgent: a.openAgent, shared: shared}
	defer func() { cursor.close(false) }()
	var stopWake func()
	defer func() {
		if stopWake != nil {
			stopWake()
		}
	}()
	readState := func(ctx context.Context, s *session.Session) (string, error) {
		if !s.Runs() {
			return "disabled", nil
		}
		return cursor.read(ctx, s)
	}
	for ctx.Err() == nil && matches() {
		s, err := a.Store.Load(id)
		if _, missing := errors.AsType[session.NotFoundError](err); missing || err == nil && !s.Created.Equal(p.Created) {
			break
		}
		if err != nil || p.Retries > 0 && (s.Gauntlet() || !s.Runs() || !s.Keep) {
			return 1
		}
		if stopWake == nil && s.NoHold && canWake(s) {
			stopWake = a.resumeWhile(ctx, s)
		}
		if wait.Err() != nil {
			cursor.close(false)
			if ctx.Err() != nil {
				return 1
			}
			if !held && !p.Expires.IsZero() {
				expiry, end := context.WithDeadline(ctx, p.Expires)
				defer end() // reached once
				wait, cancel, held = expiry, end, true
				retry(expiry, func() error { return a.control(expiry, s, "stop") })
				a.record(s, "timed_out", nil)
				continue
			}
			// Removal stops the workload too, so an expired machine need not stop cleanly first.
			stop := func() error { return a.control(ctx, s, "stop") }
			if p.Remove {
				_ = stop()
			} else if !retry(ctx, stop) {
				return 1
			}
			if !held {
				a.record(s, "timed_out", nil)
			}
		} else if held {
			pause(time.Minute)
			continue
		} else {
			until := wait // wait may be replaced while the tunnels run
			for _, t := range tunnels {
				forwarding.Go(func() { _ = a.forwardPortOn(until, shared, s, t[0], t[1], true) })
			}
			tunnels = nil // started once
			state, err := readState(wait, s)
			code, codeErr := strconv.Atoi(strings.TrimPrefix(state, "exited "))
			if err != nil || !strings.HasPrefix(state, "exited ") || codeErr != nil || code < 0 || code > 255 {
				pause(2 * time.Second)
				continue
			}
			a.record(s, "exited", &code)
			if retries < p.Retries && code != 0 && code != 130 && code != 143 {
				pause(min(time.Second<<retries, 30*time.Second))
				if passed() {
					cancel() // the deadline ends the retries, and the session stays until a later Expires
				}
				if wait.Err() != nil || !matches() {
					continue
				}
				// Held until the workload runs, so a removal cannot begin meanwhile.
				op, _, err := a.lockOperation(id)
				for errors.Is(err, errOperationBusy) && a.sleep(wait, 2*time.Second) == nil {
					op, _, err = a.lockOperation(id)
				}
				if err != nil {
					if wait.Err() != nil {
						continue
					}
					return 1
				}
				// Recheck after backoff so a manual restart can take precedence.
				if current, err := readState(wait, s); err != nil || current != state {
					op.unlock()
					continue
				}
				if a.superseded(id, op.phase) {
					op.unlock()
					retries = p.Retries // ends like a workload without attempts left
					continue
				}
				retries++
				// Charge the attempt before SSH so an interrupted supervisor cannot reset its budget.
				if writeMonitorJSON(retriesPath, retries) != nil {
					op.unlock()
					return 1
				}
				attempt, stop := context.WithTimeout(wait, time.Minute)
				err = a.control(attempt, s, opRetry)
				stop()
				op.unlock()
				if errors.Is(err, errWorkloadStopped) {
					retries = p.Retries // the user's stop ends the retries
				} else if err != nil {
					a.record(s, "restart_failed", nil)
				}
				continue
			}
		}
		if p.Remove && !retry(ctx, func() error { return a.remove(ctx, []string{id}) }) {
			return 1
		}
		break
	}
	if ctx.Err() != nil || !matches() || os.Remove(path) != nil {
		return 1
	}
	_ = os.Remove(retriesPath)
	return 0
}

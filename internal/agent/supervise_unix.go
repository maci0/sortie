//go:build unix

package agent

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func (s *supervisor) runEntry(ctx context.Context, e *supervisedEntry) {
	timer := time.NewTimer(0)
	if !timer.Stop() {
		<-timer.C
	}
	defer timer.Stop()
	for {
		if ctx.Err() != nil {
			return
		}
		done, wait := s.stepEntry(ctx, e)
		if done {
			return
		}
		if wait <= 0 {
			continue
		}
		timer.Reset(wait)
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
	}
}

func (s *supervisor) releaseWait(releaseAt int64) time.Duration {
	if releaseAt <= 0 {
		return s.tickEvery
	}
	rem := time.Unix(releaseAt, 0).Sub(s.now())
	if rem <= 0 {
		return 0
	}
	return rem
}

func (s *supervisor) clampToDeadlines(wait time.Duration, spec SuperviseSpec) time.Duration {
	now := s.now()
	if spec.TimeoutAt > 0 {
		rem := max(time.Unix(spec.TimeoutAt, 0).Sub(now), 0)
		wait = min(wait, rem)
	}
	if spec.ReleaseAt > 0 {
		rem := max(time.Unix(spec.ReleaseAt, 0).Sub(now), 0)
		wait = min(wait, rem)
	}
	return wait
}

func readExitCode(dir string) (int, bool) {
	b, err := os.ReadFile(filepath.Join(dir, "exit-code"))
	if err != nil {
		return 0, false
	}
	n, err := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 8)
	if err != nil {
		return 0, false
	}
	return int(n), true
}

func exitFinished(st SupervisedStatus, stopped bool) bool {
	if st.LastExit == nil {
		return false
	}
	code := *st.LastExit
	return stopped || code == 0 || code == 130 || code == 143 || st.Retries >= st.Spec.MaxRetries
}

func (s *supervisor) stepEntry(ctx context.Context, e *supervisedEntry) (bool, time.Duration) {
	s.mu.Lock()
	st := e.status
	s.mu.Unlock()
	spec := st.Spec
	dir := expandTilde(spec.Dir)
	now := s.now().Unix()

	if spec.ReleaseAt > 0 && now >= spec.ReleaseAt && !st.Released {
		stopWorkloadUnix(ctx, dir, spec.Target)
		if spec.Cloud && spec.ReleaseFile != "" {
			_ = touchSyncedFile(spec.ReleaseFile)
		}
		st.Released = true
		st.Done = true
		st.State = "released"
		s.mu.Lock()
		e.status = st
		s.mu.Unlock()
		s.removePlanIfCurrent(e)
		s.events.Append(spec.ID, "ttl_expired", nil, "")
		return true, 0
	}

	if st.TimedOut {
		return false, s.releaseWait(spec.ReleaseAt)
	}

	_, stoppedErr := os.Stat(filepath.Join(dir, ".stopped"))
	stopped := stoppedErr == nil
	if exitFinished(st, stopped) {
		if spec.ReleaseAt == 0 {
			st.Done = true
			s.mu.Lock()
			e.status = st
			s.mu.Unlock()
			s.removePlanIfCurrent(e)
			return true, 0
		}
		return false, s.releaseWait(spec.ReleaseAt)
	}

	if spec.TimeoutAt > 0 && now >= spec.TimeoutAt && !st.TimedOut && !st.Done {
		if code, ok := readExitCode(dir); ok && (stopped || code == 0 || code == 130 || code == 143 || st.Retries >= spec.MaxRetries) {
			c := code
			st.LastExit = &c
			st.State = "exited " + strconv.Itoa(code)
			if !e.reportedExit || e.lastReported != st.Retries {
				e.reportedExit = true
				e.lastReported = st.Retries
				s.events.Append(spec.ID, "exited", &c, "")
			}
			if spec.ReleaseAt == 0 {
				st.Done = true
			}
			s.mu.Lock()
			e.status = st
			s.mu.Unlock()
			if st.Done {
				s.removePlanIfCurrent(e)
				return true, 0
			}
			_, _ = s.savePlanIfCurrent(e, st)
			return false, s.releaseWait(spec.ReleaseAt)
		}
		stopWorkloadUnix(ctx, dir, spec.Target)
		st.TimedOut = true
		st.State = "timed_out"
		if spec.ReleaseAt == 0 {
			st.Done = true
		}
		s.mu.Lock()
		e.status = st
		s.mu.Unlock()
		if st.Done {
			s.removePlanIfCurrent(e)
		} else {
			_, _ = s.savePlanIfCurrent(e, st)
		}
		s.events.Append(spec.ID, "timed_out", nil, "")
		if st.Done {
			return true, 0
		}
		return false, s.releaseWait(spec.ReleaseAt)
	}

	rs, err := handleRunState(ctx, RunStateParams{Dir: spec.Dir, Target: spec.Target})
	if err != nil {
		return false, s.tickEvery
	}
	st.State = rs.State
	if after, ok := strings.CutPrefix(rs.State, "exited "); ok {
		code, cerr := strconv.Atoi(strings.TrimSpace(after))
		if cerr == nil && code >= 0 && code <= 255 {
			c := code
			st.LastExit = &c
			if !e.reportedExit || e.lastReported != st.Retries {
				e.reportedExit = true
				e.lastReported = st.Retries
				s.events.Append(spec.ID, "exited", &c, "")
			}
			_, stoppedErr := os.Stat(filepath.Join(dir, ".stopped"))
			stopped := stoppedErr == nil
			if st.Retries < spec.MaxRetries && code != 0 && code != 130 && code != 143 && !stopped {
				delay := min(s.retryBase<<st.Retries, 30*time.Second)
				delay = s.clampToDeadlines(delay, spec)
				if delay > 0 {
					timer := time.NewTimer(delay)
					select {
					case <-ctx.Done():
						timer.Stop()
						return true, 0
					case <-timer.C:
					}
				}
				if _, err := os.Stat(filepath.Join(dir, ".stopped")); err == nil {
					st.State = "stopped"
					if spec.ReleaseAt == 0 {
						st.Done = true
					}
				} else if (spec.TimeoutAt > 0 && s.now().Unix() >= spec.TimeoutAt) || (spec.ReleaseAt > 0 && s.now().Unix() >= spec.ReleaseAt) {
					s.mu.Lock()
					e.status = st
					s.mu.Unlock()
					return false, 0
				} else {
					st.Retries++
					s.mu.Lock()
					e.status = st
					s.mu.Unlock()
					_, _ = s.savePlanIfCurrent(e, st)
					if ctx.Err() != nil || !s.isCurrent(e) {
						return true, 0
					}
					_ = os.Remove(filepath.Join(dir, "running"))
					_ = os.Remove(filepath.Join(dir, "exit-code"))
					_ = os.Remove(filepath.Join(dir, "profile.pid"))
					launch := exec.CommandContext(ctx, "bash", filepath.Join(dir, "launch.sh"))
					if err := launch.Run(); err != nil {
						e.lastReported = st.Retries
						writeExitCodeIfAbsent(dir, code)
						s.events.Append(spec.ID, "restart_failed", nil, err.Error())
					} else {
						e.reportedExit = false
						s.events.Append(spec.ID, "restarting", nil, "")
					}
					return false, s.tickEvery
				}
			} else if spec.ReleaseAt == 0 {
				st.Done = true
			}
		}
	}
	s.mu.Lock()
	e.status = st
	s.mu.Unlock()
	if st.Done {
		s.removePlanIfCurrent(e)
		return true, 0
	}
	if exitFinished(st, st.State == "stopped") && spec.ReleaseAt > 0 {
		_, _ = s.savePlanIfCurrent(e, st)
		return false, s.releaseWait(spec.ReleaseAt)
	}
	return false, s.tickEvery
}

func controlLockHeld(dir string) bool {
	f, err := os.Open(filepath.Join(dir, ".control.lock"))
	if err == nil {
		defer f.Close()
		ferr := syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB)
		return errors.Is(ferr, syscall.EWOULDBLOCK) || errors.Is(ferr, syscall.EAGAIN)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return false
	}
	if fi, serr := os.Stat(filepath.Join(dir, ".control")); serr == nil && time.Since(fi.ModTime()) < 5*time.Minute {
		_, lerr := exec.LookPath("flock")
		return lerr != nil
	}
	return false
}

func stopWorkloadUnix(ctx context.Context, dir, target string) {
	_ = os.WriteFile(filepath.Join(dir, ".stopped"), nil, 0o600)
	// Signal profile.pid only if boot ID matches (or either is absent) and process is not a zombie.
	if b, err := os.ReadFile(filepath.Join(dir, "profile.pid")); err == nil {
		pidStr := strings.TrimSpace(string(b))
		if pid, perr := strconv.Atoi(pidStr); perr == nil && pid > 1 && pid != os.Getpid() {
			sameBoot := true
			was, errW := os.ReadFile(filepath.Join(dir, "profile.boot"))
			now, errN := os.ReadFile("/proc/sys/kernel/random/boot_id")
			if errW == nil && errN == nil {
				w, n := strings.TrimSpace(string(was)), strings.TrimSpace(string(now))
				if w != "" && n != "" && w != n {
					sameBoot = false
				}
			}
			if sameBoot {
				_ = syscall.Kill(pid, syscall.SIGTERM)
			}
		}
	}
	if target != "" {
		_ = exec.CommandContext(ctx, "tmux", "kill-session", "-t", target).Run()
	}
	writeExitCodeIfAbsent(dir, 143)
}

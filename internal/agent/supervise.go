package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type supervisedEntry struct {
	status       SupervisedStatus
	lastReported int
	reportedExit bool
	cancel       context.CancelFunc
}

type supervisor struct {
	dir       string
	events    *eventRing
	tickEvery time.Duration
	retryBase time.Duration
	now       func() time.Time

	mu      sync.Mutex
	ctx     context.Context
	wg      sync.WaitGroup
	entries map[string]*supervisedEntry
}

func newSupervisor(stateDir string, events *eventRing) *supervisor {
	return &supervisor{
		dir:       filepath.Join(stateDir, "supervise"),
		events:    events,
		tickEvery: time.Second,
		retryBase: time.Second,
		now:       time.Now,
		entries:   make(map[string]*supervisedEntry),
	}
}

func validSuperviseID(id string) bool {
	if len(id) == 0 || len(id) > 32 {
		return false
	}
	for _, r := range id {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-') {
			return false
		}
	}
	return true
}

func (s *supervisor) validate(spec SuperviseSpec) error {
	if !validSuperviseID(spec.ID) {
		return &RPCError{Code: "invalid_params", Message: "invalid supervision id"}
	}
	if strings.TrimSpace(spec.Dir) == "" {
		return &RPCError{Code: "invalid_params", Message: "supervision dir is required"}
	}
	if spec.MaxRetries < 0 || spec.MaxRetries > 20 {
		return &RPCError{Code: "invalid_params", Message: "max_retries must be 0..20"}
	}
	return nil
}

func (s *supervisor) planPath(id string) string {
	return filepath.Join(s.dir, id+".json")
}

func (s *supervisor) saveLocked(st SupervisedStatus) error {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.dir, ".plan-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), s.planPath(st.Spec.ID))
}

func (s *supervisor) removePlan(id string) {
	_ = os.Remove(s.planPath(id))
}

func (s *supervisor) Start(ctx context.Context) error {
	s.mu.Lock()
	s.ctx = ctx
	s.mu.Unlock()
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(s.dir, e.Name()))
		if err != nil {
			continue
		}
		var st SupervisedStatus
		if json.Unmarshal(b, &st) != nil || s.validate(st.Spec) != nil || st.Done {
			continue
		}
		s.launch(st)
	}
	return nil
}

func (s *supervisor) Set(spec SuperviseSpec) (SupervisedStatus, error) {
	if err := s.validate(spec); err != nil {
		return SupervisedStatus{}, err
	}
	st := SupervisedStatus{Spec: spec, State: "watching"}
	s.mu.Lock()
	if old, ok := s.entries[spec.ID]; ok {
		old.cancel()
		delete(s.entries, spec.ID)
	}
	if err := s.saveLocked(st); err != nil {
		s.mu.Unlock()
		return SupervisedStatus{}, err
	}
	s.mu.Unlock()
	s.launch(st)
	s.events.Append(spec.ID, "supervise_started", nil, "")
	return st, nil
}

func (s *supervisor) Cancel(id string) bool {
	if !validSuperviseID(id) {
		return false
	}
	s.mu.Lock()
	e, ok := s.entries[id]
	if ok {
		e.cancel()
		delete(s.entries, id)
	}
	s.mu.Unlock()
	s.removePlan(id)
	if ok {
		s.events.Append(id, "supervise_cancelled", nil, "")
	}
	return ok
}

func (s *supervisor) List() []SupervisedStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]SupervisedStatus, 0, len(s.entries))
	for _, e := range s.entries {
		out = append(out, e.status)
	}
	return out
}

func (s *supervisor) ActiveCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, e := range s.entries {
		if !e.status.Done {
			n++
		}
	}
	return n
}

func (s *supervisor) Wait() {
	s.wg.Wait()
}

func (s *supervisor) launch(initial SupervisedStatus) {
	s.mu.Lock()
	parent := s.ctx
	if parent == nil {
		parent = context.Background()
	}
	cctx, cancel := context.WithCancel(parent)
	e := &supervisedEntry{status: initial, cancel: cancel}
	s.entries[initial.Spec.ID] = e
	s.mu.Unlock()

	s.wg.Go(func() {
		defer cancel()
		s.runEntry(cctx, e)
	})
}

func touchSyncedFile(path string) error {
	p := expandTilde(path)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func writeExitCodeIfAbsent(dir string, code int) {
	exitPath := filepath.Join(dir, "exit-code")
	if _, err := os.Stat(exitPath); err == nil {
		return
	}
	tmp := filepath.Join(dir, fmt.Sprintf(".exit-code.agent.%d", os.Getpid()))
	if err := os.WriteFile(tmp, fmt.Appendf(nil, "%d\n", code), 0o600); err != nil {
		return
	}
	if err := os.Rename(tmp, exitPath); err != nil {
		_ = os.Remove(tmp)
	}
}

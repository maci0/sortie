package agent

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

const (
	defaultMetricCap  = 360 // 30 minutes at 5s interval
	defaultEventCap   = 512
	maxEventLogBytes  = 1 << 20
	defaultLogTailMax = 32 << 10
	capLogTailMax     = 256 << 10
)

type ring[T any] struct {
	mu    sync.Mutex
	buf   []T
	cap   int
	head  int
	count int
}

func newRing[T any](capacity, defaultCap int) ring[T] {
	if capacity <= 0 {
		capacity = defaultCap
	}
	return ring[T]{buf: make([]T, capacity), cap: capacity}
}

func (r *ring[T]) pushLocked(v T) {
	r.buf[r.head] = v
	r.head = (r.head + 1) % r.cap
	if r.count < r.cap {
		r.count++
	}
}

func (r *ring[T]) Count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.count
}

func (r *ring[T]) query(limit int, match func(T) (keep, stop bool)) []T {
	r.mu.Lock()
	defer r.mu.Unlock()
	alloc := r.count
	if limit > 0 {
		alloc = min(alloc, limit)
	}
	out := make([]T, 0, alloc)
	start := (r.head - r.count + r.cap) % r.cap
	for i := r.count - 1; i >= 0; i-- {
		v := r.buf[(start+i)%r.cap]
		keep, stop := match(v)
		if stop {
			break
		}
		if !keep {
			continue
		}
		out = append(out, v)
		if limit > 0 && len(out) == limit {
			break
		}
	}
	slices.Reverse(out)
	return out
}

type metricRing struct {
	ring[MetricSample]
}

func newMetricRing(capacity int) *metricRing {
	return &metricRing{ring: newRing[MetricSample](capacity, defaultMetricCap)}
}

func (r *metricRing) Add(s MetricSample) {
	r.mu.Lock()
	r.pushLocked(s)
	r.mu.Unlock()
}

func (r *metricRing) Query(since int64, limit int) []MetricSample {
	return r.query(limit, func(s MetricSample) (bool, bool) {
		return since <= 0 || s.Timestamp >= since, false
	})
}

type eventRing struct {
	ring[Event]
	seq  uint64
	path string
}

func newEventRing(capacity int, logPath string) *eventRing {
	return &eventRing{ring: newRing[Event](capacity, defaultEventCap), path: logPath}
}

func (r *eventRing) Append(sessionID, kind string, exitCode *int, detail string) Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seq++
	ev := Event{
		Seq:       r.seq,
		Timestamp: time.Now().Unix(),
		SessionID: sessionID,
		Kind:      kind,
		Detail:    detail,
	}
	if exitCode != nil {
		c := *exitCode
		ev.ExitCode = &c
	}
	r.pushLocked(ev)
	if r.path != "" {
		r.persistLocked(ev)
	}
	return ev
}

func (r *eventRing) persistLocked(ev Event) {
	if fi, err := os.Lstat(r.path); err == nil && fi.Mode().IsRegular() && fi.Size() >= maxEventLogBytes {
		_ = os.Remove(r.path)
	}
	f, err := os.OpenFile(r.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	if b, err := json.Marshal(ev); err == nil {
		_, _ = f.Write(append(b, '\n'))
	}
}

func (r *eventRing) Query(sessionID string, sinceSeq uint64, limit int) []Event {
	return r.query(limit, func(ev Event) (bool, bool) {
		if ev.Seq <= sinceSeq {
			return false, true
		}
		return sessionID == "" || ev.SessionID == sessionID, false
	})
}

func readLogTail(dir string, maxBytes int) (LogTailResult, error) {
	if maxBytes <= 0 {
		maxBytes = defaultLogTailMax
	}
	maxBytes = min(maxBytes, capLogTailMax)
	p := filepath.Join(expandTilde(dir), "run.log")
	fi, err := os.Lstat(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return LogTailResult{}, nil
		}
		return LogTailResult{}, err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return LogTailResult{}, &RPCError{Code: "symlink", Message: p + " is a symbolic link"}
	}
	if !fi.Mode().IsRegular() {
		return LogTailResult{}, &RPCError{Code: "not_file", Message: p + " is not a regular file"}
	}
	f, err := os.Open(p)
	if err != nil {
		return LogTailResult{}, err
	}
	defer f.Close()
	size := fi.Size()
	truncated := false
	if size > int64(maxBytes) {
		if _, err := f.Seek(size-int64(maxBytes), io.SeekStart); err != nil {
			return LogTailResult{}, err
		}
		truncated = true
	}
	data, err := io.ReadAll(io.LimitReader(f, int64(maxBytes)))
	if err != nil {
		return LogTailResult{}, err
	}
	return LogTailResult{Content: string(data), Size: size, Truncated: truncated}, nil
}

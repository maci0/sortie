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

type metricRing struct {
	mu    sync.Mutex
	buf   []MetricSample
	cap   int
	head  int
	count int
}

func newMetricRing(capacity int) *metricRing {
	if capacity <= 0 {
		capacity = defaultMetricCap
	}
	return &metricRing{buf: make([]MetricSample, capacity), cap: capacity}
}

func (r *metricRing) Add(s MetricSample) {
	r.mu.Lock()
	r.buf[r.head] = s
	r.head = (r.head + 1) % r.cap
	if r.count < r.cap {
		r.count++
	}
	r.mu.Unlock()
}

func (r *metricRing) Count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.count
}

func (r *metricRing) Query(since int64, limit int) []MetricSample {
	r.mu.Lock()
	defer r.mu.Unlock()
	alloc := r.count
	if limit > 0 {
		alloc = min(alloc, limit)
	}
	out := make([]MetricSample, 0, alloc)
	start := (r.head - r.count + r.cap) % r.cap
	for i := r.count - 1; i >= 0; i-- {
		s := r.buf[(start+i)%r.cap]
		if since > 0 && s.Timestamp < since {
			continue
		}
		out = append(out, s)
		if limit > 0 && len(out) == limit {
			break
		}
	}
	slices.Reverse(out)
	return out
}

type eventRing struct {
	mu    sync.Mutex
	buf   []Event
	cap   int
	head  int
	count int
	seq   uint64
	path  string
}

func newEventRing(capacity int, logPath string) *eventRing {
	if capacity <= 0 {
		capacity = defaultEventCap
	}
	return &eventRing{buf: make([]Event, capacity), cap: capacity, path: logPath}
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
	r.buf[r.head] = ev
	r.head = (r.head + 1) % r.cap
	if r.count < r.cap {
		r.count++
	}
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

func (r *eventRing) Count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.count
}

func (r *eventRing) Query(sessionID string, sinceSeq uint64, limit int) []Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	alloc := r.count
	if limit > 0 {
		alloc = min(alloc, limit)
	}
	out := make([]Event, 0, alloc)
	start := (r.head - r.count + r.cap) % r.cap
	for i := r.count - 1; i >= 0; i-- {
		ev := r.buf[(start+i)%r.cap]
		if ev.Seq <= sinceSeq {
			break
		}
		if sessionID != "" && ev.SessionID != sessionID {
			continue
		}
		out = append(out, ev)
		if limit > 0 && len(out) == limit {
			break
		}
	}
	slices.Reverse(out)
	return out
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

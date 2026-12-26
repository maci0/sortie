//go:build unix

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

// Daemon hosts a persistent sortie-agent Unix socket server with background
// metric/event ring buffers and offline-resilient workload supervision.
type Daemon struct {
	version     string
	sock        string
	stateDir    string
	startedAt   int64
	sampleEvery time.Duration

	metrics *metricRing
	events  *eventRing
	sup     *supervisor

	srv    *Server
	cancel context.CancelFunc
}

// NewDaemon creates a Daemon listening on sock and storing state under stateDir.
func NewDaemon(version, sock, stateDir string) *Daemon {
	events := newEventRing(defaultEventCap, filepath.Join(stateDir, "events.ndjson"))
	d := &Daemon{
		version:     version,
		sock:        sock,
		stateDir:    stateDir,
		sampleEvery: 5 * time.Second,
		metrics:     newMetricRing(defaultMetricCap),
		events:      events,
		sup:         newSupervisor(stateDir, events),
	}
	srv := NewServer(version)
	srv.daemon = d
	d.srv = srv
	return d
}

func ensurePrivateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%s is a symbolic link", dir)
	}
	if !fi.IsDir() {
		return fmt.Errorf("%s is not a directory", dir)
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Geteuid() {
		return fmt.Errorf("%s is not owned by current user", dir)
	}
	return os.Chmod(dir, 0o700)
}

func openNoFollowRegular(path string) (*os.File, os.FileInfo, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) || errors.Is(err, syscall.EMLINK) {
			return nil, nil, &RPCError{Code: "symlink", Message: path + " is a symbolic link"}
		}
		if errors.Is(err, syscall.ENXIO) || errors.Is(err, syscall.EOPNOTSUPP) {
			if fi, lerr := os.Lstat(path); lerr == nil && !fi.Mode().IsRegular() {
				return nil, nil, &RPCError{Code: "not_file", Message: path + " is not a regular file"}
			}
		}
		return nil, nil, err
	}
	fi, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	if !fi.Mode().IsRegular() {
		_ = f.Close()
		return nil, nil, &RPCError{Code: "not_file", Message: path + " is not a regular file"}
	}
	return f, fi, nil
}

func openAppendNoFollow(path string, perm os.FileMode) (*os.File, error) {
	return os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY|syscall.O_NOFOLLOW, perm)
}

// Run acquires the state-dir lock, listens on the Unix socket (0600), runs
// sampling and supervision loops, and serves clients until ctx ends or stop is called.
func (d *Daemon) Run(ctx context.Context) error {
	if err := ensurePrivateDir(d.stateDir); err != nil {
		return err
	}
	sockDir := filepath.Dir(d.sock)
	if err := ensurePrivateDir(sockDir); err != nil {
		return err
	}
	lockPath := filepath.Join(d.stateDir, "daemon.lock")
	lockFile, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	defer lockFile.Close()
	if err := syscall.Flock(int(lockFile.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return errors.New("sortie-agent daemon already running")
		}
		return err
	}
	defer func() { _ = syscall.Flock(int(lockFile.Fd()), syscall.LOCK_UN) }()

	// Remove any stale socket only after holding the exclusive lock.
	if fi, err := os.Lstat(d.sock); err == nil {
		if fi.Mode()&os.ModeSocket == 0 {
			return fmt.Errorf("%s exists and is not a Unix socket", d.sock)
		}
		if err := os.Remove(d.sock); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	ln, err := net.Listen("unix", d.sock)
	if err != nil {
		return err
	}
	if err := os.Chmod(d.sock, 0o600); err != nil {
		_ = ln.Close()
		_ = os.Remove(d.sock)
		return err
	}
	defer func() {
		_ = ln.Close()
		_ = os.Remove(d.sock)
	}()

	dctx, cancel := context.WithCancel(ctx)
	d.cancel = cancel
	d.startedAt = time.Now().Unix()
	d.srv.lastQuery.Store(time.Now().UnixNano())
	defer cancel()

	stopListen := context.AfterFunc(dctx, func() { _ = ln.Close() })
	defer stopListen()

	if err := d.sup.Start(dctx); err != nil {
		return err
	}
	d.events.Append("", "daemon_started", nil, "")

	var wg sync.WaitGroup
	wg.Go(func() { d.sampleLoop(dctx) })

	for {
		conn, err := ln.Accept()
		if err != nil {
			if dctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				break
			}
			_ = sleepCtx(dctx, 50*time.Millisecond)
			continue
		}
		wg.Go(func() {
			defer conn.Close()
			stopConn := context.AfterFunc(dctx, func() { _ = conn.Close() })
			defer stopConn()
			_ = d.srv.Serve(dctx, conn, conn)
		})
	}
	cancel()
	wg.Wait()
	d.sup.Wait()
	return nil
}

const (
	idleQueryAfter  = 5 * time.Minute
	idleSampleEvery = 30 * time.Second
)

func (d *Daemon) sampleLoop(ctx context.Context) {
	if !d.sampleOnce(ctx) {
		return
	}
	timer := time.NewTimer(d.nextSampleDelay())
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			if !d.sampleOnce(ctx) {
				return
			}
			timer.Reset(d.nextSampleDelay())
		}
	}
}

func (d *Daemon) nextSampleDelay() time.Duration {
	if d.sampleEvery <= 0 {
		return 5 * time.Second
	}
	last := d.srv.lastQuery.Load()
	if last > 0 && time.Since(time.Unix(0, last)) > idleQueryAfter && d.sup.ActiveCount() == 0 {
		return max(d.sampleEvery, idleSampleEvery)
	}
	return d.sampleEvery
}

func (d *Daemon) sampleOnce(ctx context.Context) bool {
	st, err := d.srv.handleStats(ctx)
	if err != nil {
		if re, ok := errors.AsType[*RPCError](err); ok && re.Code == "unsupported" {
			return false
		}
		return true
	}
	d.metrics.Add(MetricSample{Timestamp: time.Now().Unix(), Stats: st})
	return true
}

func (d *Daemon) dispatch(_ context.Context, method string, raw json.RawMessage) (any, bool, error) {
	switch method {
	case "daemon_info":
		d.srv.lastQuery.Store(time.Now().UnixNano())
		return DaemonInfoResult{
			Version:       d.version,
			PID:           os.Getpid(),
			StartedAt:     d.startedAt,
			Socket:        d.sock,
			Supervised:    d.sup.List(),
			MetricSamples: d.metrics.Count(),
			EventCount:    d.events.Count(),
		}, true, nil
	case "supervise_set":
		var spec SuperviseSpec
		if err := json.Unmarshal(raw, &spec); err != nil {
			return nil, true, &RPCError{Code: "invalid_params", Message: err.Error()}
		}
		st, err := d.sup.Set(spec)
		return st, true, err
	case "supervise_cancel":
		var p SuperviseCancelParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, true, &RPCError{Code: "invalid_params", Message: err.Error()}
		}
		return map[string]bool{"cancelled": d.sup.Cancel(p.ID)}, true, nil
	case "supervise_list":
		return SuperviseListResult{Items: d.sup.List()}, true, nil
	case "events":
		var p EventsParams
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, &p); err != nil {
				return nil, true, &RPCError{Code: "invalid_params", Message: err.Error()}
			}
		}
		return EventsResult{Events: d.events.Query(p.SessionID, p.SinceSeq, p.Limit)}, true, nil
	case "metrics_history":
		d.srv.lastQuery.Store(time.Now().UnixNano())
		var p MetricsHistoryParams
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, &p); err != nil {
				return nil, true, &RPCError{Code: "invalid_params", Message: err.Error()}
			}
		}
		return MetricsHistoryResult{Samples: d.metrics.Query(p.Since, p.Limit)}, true, nil
	case "daemon_stop":
		var p DaemonStopParams
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, &p); err != nil {
				return nil, true, &RPCError{Code: "invalid_params", Message: err.Error()}
			}
		}
		if !p.Force && d.sup.ActiveCount() > 0 {
			return nil, true, &RPCError{Code: "active_supervision", Message: "daemon has active supervised workloads; pass --force to stop"}
		}
		if d.cancel != nil {
			time.AfterFunc(25*time.Millisecond, d.cancel)
		}
		return DaemonStopResult{Stopped: true}, true, nil
	default:
		return nil, false, nil
	}
}

// ProxyStdio bridges in/out directly to the running resident daemon Unix socket.
func ProxyStdio(ctx context.Context, sock string, in io.Reader, out io.Writer) error {
	dialer := net.Dialer{Timeout: 2 * time.Second}
	conn, err := dialer.DialContext(ctx, "unix", sock)
	if err != nil {
		return fmt.Errorf("connect daemon %s: %w", sock, err)
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()

	done := make(chan error, 1)
	go func() {
		_, cerr := io.Copy(conn, in)
		done <- cerr
		if uc, ok := conn.(*net.UnixConn); ok {
			_ = uc.CloseWrite()
		}
	}()
	_, rerr := io.Copy(out, conn)
	_ = conn.Close()
	var werr error
	select {
	case werr = <-done:
	default:
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if rerr != nil {
		return rerr
	}
	if werr != nil && !errors.Is(werr, net.ErrClosed) {
		return werr
	}
	return nil
}

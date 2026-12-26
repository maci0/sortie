package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestRingQueryLimitAndOrder(t *testing.T) {
	mr := newMetricRing(64)
	for i := range 64 {
		mr.Add(MetricSample{Timestamp: int64(100 + i)})
	}
	got := mr.Query(0, 5)
	if len(got) != 5 || cap(got) != 5 {
		t.Fatalf("metricRing.Query len=%d cap=%d, want 5/5", len(got), cap(got))
	}
	for i, s := range got {
		if want := int64(159 + i); s.Timestamp != want {
			t.Fatalf("got[%d].Timestamp=%d, want %d", i, s.Timestamp, want)
		}
	}
	// Out-of-order timestamp still returns matching newer entries.
	mr.Add(MetricSample{Timestamp: 50})
	mr.Add(MetricSample{Timestamp: 200})
	sinceGot := mr.Query(162, 5)
	if len(sinceGot) != 3 || sinceGot[0].Timestamp != 162 || sinceGot[1].Timestamp != 163 || sinceGot[2].Timestamp != 200 {
		t.Fatalf("metricRing.Query(since=162) = %+v", sinceGot)
	}
	if all := mr.Query(0, 0); len(all) != 64 {
		t.Fatalf("metricRing.Query(limit=0) len=%d, want 64", len(all))
	}

	er := newEventRing(64, "")
	for i := range 64 {
		sid := "a"
		if i%2 == 1 {
			sid = "b"
		}
		er.Append(sid, "tick", nil, "")
	}
	ev := er.Query("a", 0, 4)
	if len(ev) != 4 || cap(ev) != 4 {
		t.Fatalf("eventRing.Query len=%d cap=%d, want 4/4", len(ev), cap(ev))
	}
	for i, wantSeq := range []uint64{57, 59, 61, 63} {
		if ev[i].Seq != wantSeq {
			t.Fatalf("ev[%d].Seq=%d, want %d", i, ev[i].Seq, wantSeq)
		}
	}
	evSince := er.Query("b", 60, 10)
	if len(evSince) != 2 || evSince[0].Seq != 62 || evSince[1].Seq != 64 {
		t.Fatalf("eventRing.Query(sinceSeq=60) = %+v", evSince)
	}
}

type stallingWriter struct {
	stall   atomic.Bool
	writes  atomic.Int32
	release chan struct{}
	closed  atomic.Bool
	mu      sync.Mutex
	buf     bytes.Buffer
}

func (w *stallingWriter) Write(p []byte) (int, error) {
	if w.stall.Load() {
		<-w.release
	}
	if w.closed.Load() {
		return 0, io.ErrClosedPipe
	}
	w.mu.Lock()
	w.buf.Write(p)
	w.mu.Unlock()
	w.writes.Add(1)
	return len(p), nil
}

func (w *stallingWriter) Close() error {
	w.closed.Store(true)
	return nil
}

func TestClientCallCancelDoesNotBlockOnStalledPipe(t *testing.T) {
	outR, outW := io.Pipe()
	sw := &stallingWriter{release: make(chan struct{})}
	c := NewClient(sw, outR, func() {
		_ = outW.Close()
		_ = outR.Close()
	})
	defer func() {
		close(sw.release)
		c.Close()
	}()

	const n = maxQueuedCancels + 8
	ctxs := make([]context.Context, n)
	cancels := make([]context.CancelFunc, n)
	errs := make(chan error, n)
	for i := range n {
		ctxs[i], cancels[i] = context.WithCancel(t.Context())
		go func(ctx context.Context) {
			errs <- c.Call(ctx, "slow", nil, nil)
		}(ctxs[i])
	}
	// Wait until every call has finished its request Write.
	deadline := time.Now().Add(2 * time.Second)
	for sw.writes.Load() < n {
		if time.Now().After(deadline) {
			t.Fatalf("only %d/%d request writes completed", sw.writes.Load(), n)
		}
		time.Sleep(5 * time.Millisecond)
	}
	// Now stall the pipe and cancel every in-flight call.
	sw.stall.Store(true)
	start := time.Now()
	for _, cancel := range cancels {
		cancel()
	}
	for range n {
		select {
		case err := <-errs:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("Call err=%v, want context.Canceled", err)
			}
		case <-time.After(time.Second):
			t.Fatalf("canceled Call blocked on stalled pipe after %v", time.Since(start))
		}
	}
}

func TestSyncInspectReusesHasherAcrossFiles(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	files := []struct {
		name string
		data []byte
	}{
		{"small.txt", []byte("alpha")},
		{"large.bin", bytes.Repeat([]byte("0123456789abcdef"), 3000)}, // 48 KiB > 32 KiB buffer
		{"empty.txt", nil},
		{"tail.txt", []byte("omega")},
	}
	names := make([]string, len(files))
	for i, f := range files {
		names[i] = f.name
		if err := os.WriteFile(filepath.Join(root, f.name), f.data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	res, err := handleSyncInspect(t.Context(), SyncInspectParams{
		Root:  root,
		Files: names,
	})
	if err != nil {
		t.Fatal(err)
	}
	for i, f := range files {
		sum := sha256.Sum256(f.data)
		want := hex.EncodeToString(sum[:])
		if got := res.Files[i].Sum; got != want {
			t.Fatalf("file %s sum=%s, want %s", f.name, got, want)
		}
	}
}

func TestSyncInspectPathTraversalAndSymlinkGuards(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// Empty root is rejected.
	var rpcErr *RPCError
	if _, err := handleSyncInspect(t.Context(), SyncInspectParams{Root: ""}); !errors.As(err, &rpcErr) || rpcErr.Code != "invalid_params" {
		t.Fatalf("empty root = %v, want invalid_params", err)
	}
	// Traversal and absolute paths are rejected in both Dirs and Files.
	for _, bad := range []string{"..", "../outside", "a/../../outside", "/etc/passwd", ""} {
		if _, err := handleSyncInspect(t.Context(), SyncInspectParams{Root: root, Dirs: []string{bad}}); !errors.As(err, &rpcErr) || rpcErr.Code != "invalid_params" {
			t.Fatalf("bad dir %q = %v, want invalid_params", bad, err)
		}
		if _, err := handleSyncInspect(t.Context(), SyncInspectParams{Root: root, Files: []string{bad}}); !errors.As(err, &rpcErr) || rpcErr.Code != "invalid_params" {
			t.Fatalf("bad file %q = %v, want invalid_params", bad, err)
		}
	}

	if runtime.GOOS == "windows" {
		return
	}
	realTarget := filepath.Join(root, "real")
	if err := os.Mkdir(realTarget, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(realTarget, "secret"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Symlinked root must be rejected even when Dirs does not contain ".".
	symRoot := filepath.Join(root, "symroot")
	if err := os.Symlink(realTarget, symRoot); err != nil {
		t.Fatal(err)
	}
	if _, err := handleSyncInspect(t.Context(), SyncInspectParams{Root: symRoot, Files: []string{"secret"}}); !errors.As(err, &rpcErr) || rpcErr.Code != "symlink" {
		t.Fatalf("symlinked root = %v, want symlink RPCError", err)
	}
	// Symlinked intermediate directory must be rejected even when Dirs is empty.
	subLink := filepath.Join(root, "sublink")
	if err := os.Symlink(realTarget, subLink); err != nil {
		t.Fatal(err)
	}
	if _, err := handleSyncInspect(t.Context(), SyncInspectParams{Root: root, Files: []string{"sublink/secret"}}); !errors.As(err, &rpcErr) || rpcErr.Code != "symlink" {
		t.Fatalf("symlinked parent dir = %v, want symlink RPCError", err)
	}
}

func TestServerPerConnectionWriteIsolation(t *testing.T) {
	srv := NewServer("test")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	// Connection A has a writer that blocks forever until released.
	aInR, aInW := io.Pipe()
	stalled := &stallingWriter{release: make(chan struct{})}
	stalled.stall.Store(true)
	aDone := make(chan struct{})
	go func() {
		defer close(aDone)
		_ = srv.Serve(ctx, aInR, stalled)
	}()

	// Connection B is normal and shares the same Server.
	bInR, bInW := io.Pipe()
	bOutR, bOutW := io.Pipe()
	bDone := make(chan struct{})
	go func() {
		defer close(bDone)
		_ = srv.Serve(ctx, bInR, bOutW)
	}()
	clientB := NewClient(bInW, bOutR, func() {
		_ = bInR.Close()
		_ = bOutW.Close()
		_ = bOutR.Close()
	})
	defer func() {
		close(stalled.release)
		_ = aInW.Close()
		_ = aInR.Close()
		clientB.Close()
		cancel()
		<-aDone
		<-bDone
	}()

	// Trigger a response write on stalled Connection A.
	if _, err := io.WriteString(aInW, `{"id":1,"method":"ping"}`+"\n"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(25 * time.Millisecond)

	// Connection B must still receive responses without blocking on Connection A.
	pctx, pcancel := context.WithTimeout(ctx, time.Second)
	defer pcancel()
	var ping PingResult
	if err := clientB.Call(pctx, "ping", nil, &ping); err != nil || ping.Version != "test" {
		t.Fatalf("clientB ping while clientA stalled = %+v, %v", ping, err)
	}
}

func TestRunStateEmptyTargetAndCancel(t *testing.T) {
	dir := t.TempDir()
	rs, err := handleRunState(t.Context(), RunStateParams{Dir: dir, Target: ""})
	if err != nil || rs.State != "gone" {
		t.Fatalf("handleRunState empty target = %+v, %v; want gone", rs, err)
	}
	cctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := handleRunState(cctx, RunStateParams{Dir: dir, Target: "=none:"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("handleRunState canceled = %v, want context.Canceled", err)
	}
	var rpcErr *RPCError
	if _, err := readLogTail("", 0); !errors.As(err, &rpcErr) || rpcErr.Code != "invalid_params" {
		t.Fatalf("readLogTail empty dir = %v, want invalid_params", err)
	}
}

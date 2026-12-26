//go:build unix

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestSupervisorSetReplacementGuardAndRace(t *testing.T) {
	stateDir := t.TempDir()
	events := newEventRing(64, "")
	sup := newSupervisor(stateDir, events)
	sup.tickEvery = 10 * time.Millisecond
	sup.retryBase = 10 * time.Millisecond

	ctx, cancel := context.WithCancel(t.Context())
	defer func() {
		cancel()
		sup.Wait()
	}()
	if err := sup.Start(ctx); err != nil {
		t.Fatal(err)
	}

	// Direct ownership check: stale entry cannot overwrite or delete replacement plan.
	oldDir := t.TempDir()
	newDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(oldDir, "exit-code"), []byte("0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sup.mu.Lock()
	stale := &supervisedEntry{id: "job-1", status: SupervisedStatus{Spec: SuperviseSpec{ID: "job-1", Dir: oldDir}}, done: make(chan struct{})}
	close(stale.done)
	sup.entries["job-1"] = stale
	stale.cancel = func() {}
	sup.mu.Unlock()

	wantSpec := SuperviseSpec{ID: "job-1", Dir: newDir, MaxRetries: 7}
	if _, err := sup.Set(wantSpec); err != nil {
		t.Fatal(err)
	}
	sup.removePlanIfCurrent(stale)
	if saved, err := sup.savePlanIfCurrent(stale, stale.status); err != nil || saved {
		t.Fatalf("stale savePlanIfCurrent = (%v, %v), want (false, nil)", saved, err)
	}
	b, err := os.ReadFile(sup.planPath("job-1"))
	if err != nil {
		t.Fatalf("new plan deleted by stale entry: %v", err)
	}
	var got SupervisedStatus
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if got.Spec.Dir != newDir || got.Spec.MaxRetries != 7 {
		t.Fatalf("plan spec = %+v, want %+v", got.Spec, wantSpec)
	}

	// Repeated rapid Set replacements while old entries are finishing.
	var lastDir string
	for i := range 15 {
		d := t.TempDir()
		if i < 14 {
			if err := os.WriteFile(filepath.Join(d, "exit-code"), []byte("0\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		} else {
			lastDir = d
		}
		if _, err := sup.Set(SuperviseSpec{
			ID:         "churn-1",
			Dir:        d,
			MaxRetries: i,
			ReleaseAt:  time.Now().Add(time.Hour).Unix(),
		}); err != nil {
			t.Fatal(err)
		}
	}
	b, err = os.ReadFile(sup.planPath("churn-1"))
	if err != nil {
		t.Fatalf("final replacement plan missing: %v", err)
	}
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if got.Spec.Dir != lastDir || got.Spec.MaxRetries != 14 {
		t.Fatalf("final plan = %+v, want dir=%s retries=14", got.Spec, lastDir)
	}
	if !sup.Cancel("churn-1") {
		t.Fatal("expected Cancel to return true")
	}
	if _, err := os.Stat(sup.planPath("churn-1")); !os.IsNotExist(err) {
		t.Fatalf("plan still exists after Cancel: %v", err)
	}
}

func TestSupervisorTimedOutSleepsUntilReleaseAt(t *testing.T) {
	stateDir := t.TempDir()
	events := newEventRing(16, "")
	sup := newSupervisor(stateDir, events)
	sup.tickEvery = 10 * time.Millisecond
	now := time.Unix(1000, 0)
	sup.now = func() time.Time { return now }

	dir := t.TempDir()
	releaseAt := int64(4600) // 1 hour later
	e := &supervisedEntry{
		id: "to-1",
		status: SupervisedStatus{
			Spec: SuperviseSpec{
				ID:        "to-1",
				Dir:       dir,
				TimeoutAt: 900,
				ReleaseAt: releaseAt,
			},
		},
		cancel: func() {},
		done:   make(chan struct{}),
	}
	sup.entries["to-1"] = e

	done, wait := sup.stepEntry(t.Context(), e)
	if done {
		t.Fatal("expected timed-out entry with future ReleaseAt not to be done")
	}
	if wait != time.Hour {
		t.Fatalf("wait after timeout = %v, want 1h", wait)
	}
	// Subsequent step while still timed out keeps sleeping until ReleaseAt.
	now = time.Unix(2000, 0)
	done, wait = sup.stepEntry(t.Context(), e)
	if done || wait != 2600*time.Second {
		t.Fatalf("step while TimedOut = (%v, %v), want (false, 2600s)", done, wait)
	}
	// Once ReleaseAt arrives, entry releases and completes.
	now = time.Unix(releaseAt, 0)
	done, _ = sup.stepEntry(t.Context(), e)
	if !done || !e.status.Released || !e.status.Done {
		t.Fatalf("step at ReleaseAt: done=%v status=%+v", done, e.status)
	}
}

func TestControlLockHeld(t *testing.T) {
	dir := t.TempDir()
	if controlLockHeld(dir) {
		t.Fatal("expected false when no lock file exists")
	}
	lockPath := filepath.Join(dir, ".control.lock")
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if controlLockHeld(dir) {
		t.Fatal("expected false when lock file is unlocked")
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	if !controlLockHeld(dir) {
		t.Fatal("expected true while exclusive flock is held")
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	if controlLockHeld(dir) {
		t.Fatal("expected false after flock released")
	}
}

func TestDaemonShutdownWithOpenClientAndProxyNoDeadlock(t *testing.T) {
	sockDir, err := os.MkdirTemp("/tmp", "sortie-ag-shut-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	sock := filepath.Join(sockDir, "daemon.sock")
	d := NewDaemon("test-ver", sock, t.TempDir())
	d.sampleEvery = time.Hour

	dctx, dcancel := context.WithCancel(t.Context())
	defer dcancel()
	daemonDone := make(chan error, 1)
	go func() { daemonDone <- d.Run(dctx) }()
	waitUntil(t, "daemon socket", func() bool {
		fi, err := os.Stat(sock)
		return err == nil && fi.Mode()&os.ModeSocket != 0
	})

	// Keep inW open and idle while daemon stops; neither Daemon.Run nor ProxyStdio may deadlock.
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	defer func() {
		_ = inW.Close()
		_ = inR.Close()
		_ = outR.Close()
	}()
	proxyDone := make(chan error, 1)
	go func() {
		proxyDone <- ProxyStdio(t.Context(), sock, inR, outW)
		_ = outW.Close()
	}()

	// Send one ping to ensure the proxy connection is active on the server.
	if _, err := io.WriteString(inW, `{"id":1,"method":"ping"}`+"\n"); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 256)
	if n, err := outR.Read(buf); err != nil || !strings.Contains(string(buf[:n]), `"test-ver"`) {
		t.Fatalf("proxy ping read = %q, %v", string(buf[:n]), err)
	}

	// Cancel daemon while client stdin remains open.
	dcancel()
	select {
	case err := <-daemonDone:
		if err != nil {
			t.Fatalf("Daemon.Run returned error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Daemon.Run deadlocked with open client connection")
	}
	select {
	case <-proxyDone:
	case <-time.After(3 * time.Second):
		t.Fatal("ProxyStdio deadlocked waiting on idle stdin after daemon shutdown")
	}
}

func TestDaemonSecurityDirAndSockGuards(t *testing.T) {
	base := t.TempDir()
	realDir := filepath.Join(base, "real")
	if err := os.Mkdir(realDir, 0o700); err != nil {
		t.Fatal(err)
	}
	symState := filepath.Join(base, "symstate")
	if err := os.Symlink(realDir, symState); err != nil {
		t.Fatal(err)
	}
	sockDir, err := os.MkdirTemp("/tmp", "sortie-ag-sec-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	sock := filepath.Join(sockDir, "daemon.sock")

	if err := NewDaemon("v", sock, symState).Run(t.Context()); err == nil || !strings.Contains(err.Error(), "symbolic link") {
		t.Fatalf("symlink stateDir Run = %v, want symlink error", err)
	}

	// Regular file at socket path must be refused and preserved.
	if err := os.WriteFile(sock, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := NewDaemon("v", sock, filepath.Join(base, "state")).Run(t.Context()); err == nil || !strings.Contains(err.Error(), "not a Unix socket") {
		t.Fatalf("regular file sock Run = %v, want not a Unix socket error", err)
	}
	if b, err := os.ReadFile(sock); err != nil || string(b) != "keep" {
		t.Fatalf("regular file at sock was modified or deleted: %q, %v", string(b), err)
	}
}

func TestSyncInspectAndLogTailFIFO(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(root, "run.log")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skipf("mkfifo unavailable: %v", err)
	}
	var rpcErr *RPCError
	if _, err := readLogTail(root, 1024); !errors.As(err, &rpcErr) || rpcErr.Code != "not_file" {
		t.Fatalf("readLogTail FIFO = %v, want not_file RPCError", err)
	}
	if _, err := handleSyncInspect(t.Context(), SyncInspectParams{Root: root, Files: []string{"run.log"}}); !errors.As(err, &rpcErr) || rpcErr.Code != "not_file" {
		t.Fatalf("handleSyncInspect FIFO = %v, want not_file RPCError", err)
	}
}

func TestEventRingDoesNotFollowSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, []byte("orig"), 0o600); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(dir, "events.ndjson")
	if err := os.Symlink(target, logPath); err != nil {
		t.Fatal(err)
	}
	er := newEventRing(16, logPath)
	er.Append("s1", "test", nil, "detail")
	b, err := os.ReadFile(target)
	if err != nil || string(b) != "orig" {
		t.Fatalf("symlink target modified: %q, %v", string(b), err)
	}
}

func TestSupervisorExitedBeforeTimeoutDoesNotSpuriouslyTimeOut(t *testing.T) {
	stateDir := t.TempDir()
	events := newEventRing(32, "")
	sup := newSupervisor(stateDir, events)
	sup.tickEvery = 10 * time.Millisecond
	now := time.Unix(900, 0)
	sup.now = func() time.Time { return now }

	dir := t.TempDir()
	rel := filepath.Join(t.TempDir(), "release")
	if err := os.WriteFile(filepath.Join(dir, "exit-code"), []byte("0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e := &supervisedEntry{
		id: "clean-1",
		status: SupervisedStatus{
			Spec: SuperviseSpec{
				ID:          "clean-1",
				Dir:         dir,
				TimeoutAt:   1000,
				ReleaseAt:   4600,
				Cloud:       true,
				ReleaseFile: rel,
			},
		},
		cancel: func() {},
		done:   make(chan struct{}),
	}
	sup.entries["clean-1"] = e

	// Workload exits 0 at t=900: should sleep directly until ReleaseAt (3700s).
	done, wait := sup.stepEntry(t.Context(), e)
	if done || wait != 3700*time.Second {
		t.Fatalf("step at t=900: done=%v wait=%v, want (false, 3700s)", done, wait)
	}
	// Passing TimeoutAt at t=1500 must NOT mark TimedOut or write .stopped.
	now = time.Unix(1500, 0)
	done, wait = sup.stepEntry(t.Context(), e)
	if done || e.status.TimedOut || wait != 3100*time.Second {
		t.Fatalf("step at t=1500: done=%v timedOut=%v wait=%v", done, e.status.TimedOut, wait)
	}
	if _, err := os.Stat(filepath.Join(dir, ".stopped")); !os.IsNotExist(err) {
		t.Fatalf(".stopped written for cleanly exited job: %v", err)
	}
	// At ReleaseAt, job releases and preserves original exit-code 0.
	now = time.Unix(4600, 0)
	done, _ = sup.stepEntry(t.Context(), e)
	if !done || !e.status.Released || !e.status.Done || e.status.TimedOut {
		t.Fatalf("step at ReleaseAt: done=%v status=%+v", done, e.status)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "exit-code")); err != nil || strings.TrimSpace(string(b)) != "0" {
		t.Fatalf("exit-code overwritten: %q, %v", string(b), err)
	}
	if _, err := os.Stat(rel); err != nil {
		t.Fatalf("release file not touched: %v", err)
	}

	// Case 2: exit-code 0 written just before TimeoutAt is polled.
	dir2 := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir2, "exit-code"), []byte("0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	now = time.Unix(1005, 0)
	e2 := &supervisedEntry{
		id: "clean-2",
		status: SupervisedStatus{
			Spec: SuperviseSpec{ID: "clean-2", Dir: dir2, TimeoutAt: 1000},
		},
		cancel: func() {},
		done:   make(chan struct{}),
	}
	sup.entries["clean-2"] = e2
	done, _ = sup.stepEntry(t.Context(), e2)
	if !done || e2.status.TimedOut || e2.status.LastExit == nil || *e2.status.LastExit != 0 {
		t.Fatalf("late-polled clean exit: done=%v status=%+v", done, e2.status)
	}
}

func TestSupervisorRestartFailureTerminates(t *testing.T) {
	stateDir := t.TempDir()
	events := newEventRing(32, "")
	sup := newSupervisor(stateDir, events)
	sup.tickEvery = 10 * time.Millisecond
	sup.retryBase = 10 * time.Millisecond

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "exit-code"), []byte("7\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer func() {
		cancel()
		sup.Wait()
	}()
	if err := sup.Start(ctx); err != nil {
		t.Fatal(err)
	}
	// Missing launch.sh with MaxRetries=1 must emit restart_failed and terminate Done=true.
	if _, err := sup.Set(SuperviseSpec{ID: "fail-restart", Dir: dir, MaxRetries: 1}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "failed restart completion", func() bool {
		return sup.ActiveCount() == 0
	})
	evs := events.Query("fail-restart", 0, 20)
	sawFailed := false
	for _, ev := range evs {
		if ev.Kind == "restart_failed" {
			sawFailed = true
		}
	}
	if !sawFailed {
		t.Fatalf("expected restart_failed event, got %+v", evs)
	}
}

func TestSupervisorStartRejectsBadPlansAndWriteExitCode(t *testing.T) {
	stateDir := t.TempDir()
	supDir := filepath.Join(stateDir, "supervise")
	if err := os.MkdirAll(supDir, 0o700); err != nil {
		t.Fatal(err)
	}
	workDir := t.TempDir()
	bad1, _ := json.Marshal(SupervisedStatus{Spec: SuperviseSpec{ID: "real-id", Dir: workDir}})
	if err := os.WriteFile(filepath.Join(supDir, "wrong-name.json"), bad1, 0o600); err != nil {
		t.Fatal(err)
	}
	bad2, _ := json.Marshal(SupervisedStatus{Spec: SuperviseSpec{ID: "neg-ret", Dir: workDir}, Retries: -1})
	if err := os.WriteFile(filepath.Join(supDir, "neg-ret.json"), bad2, 0o600); err != nil {
		t.Fatal(err)
	}
	sup := newSupervisor(stateDir, newEventRing(16, ""))
	ctx, cancel := context.WithCancel(t.Context())
	defer func() {
		cancel()
		sup.Wait()
	}()
	if err := sup.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if items := sup.List(); len(items) != 0 {
		t.Fatalf("expected invalid plans to be skipped, got %+v", items)
	}

	// writeExitCodeIfAbsent must not overwrite an existing exit-code.
	d := t.TempDir()
	writeExitCodeIfAbsent(d, 0)
	writeExitCodeIfAbsent(d, 143)
	b, err := os.ReadFile(filepath.Join(d, "exit-code"))
	if err != nil || strings.TrimSpace(string(b)) != "0" {
		t.Fatalf("exit-code = %q, %v; want 0", string(b), err)
	}
}

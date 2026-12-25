package vm

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func setVar[T any](t *testing.T, p *T, v T) {
	t.Helper()
	old := *p
	*p = v
	t.Cleanup(func() { *p = old })
}

func dialTest(t *testing.T, s Conn) *VM {
	t.Helper()
	v, err := Dial(t.Context(), s)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(v.Close)
	return v
}

// fakeTool puts an executable shell script ahead of the real tool on the machine's PATH.
func fakeTool(t *testing.T, name, body string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

type endless struct{}

func (endless) Read(p []byte) (int, error) { return len(p), nil }

// A machine that stops reading ends the upload as a timeout, not as the user's Ctrl-C.
func TestUploadStallTimesOut(t *testing.T) {
	fakeTool(t, "cat", "exec sleep 60\n")
	_, s := setup(t)
	setVar(t, &uploadStall, 200*time.Millisecond)
	err := dialTest(t, s).UploadCtx(t.Context(), "~/x", 0o600, endless{})
	if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "no progress for 200ms") {
		t.Fatalf("err = %v", err)
	}
}

// slowSteps delivers one byte per released step, each step moving the total past uploadStall.
type slowSteps struct {
	gap  time.Duration
	left int
}

func (r *slowSteps) Read(p []byte) (int, error) {
	if r.left == 0 {
		return 0, io.EOF
	}
	r.left--
	time.Sleep(r.gap)
	p[0] = 'x'
	return 1, nil
}

func TestSlowUploadOutlivesStallLimit(t *testing.T) {
	srv, s := setup(t)
	setVar(t, &uploadStall, 2*time.Second)
	if err := dialTest(t, s).UploadCtx(t.Context(), "~/x", 0o600, &slowSteps{50 * time.Millisecond, 50}); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(srv.Home, "x")); err != nil || len(b) != 50 {
		t.Fatalf("uploaded %d bytes, %v", len(b), err)
	}
}

// Hashing a large file on the machine may take longer than a probe may.
func TestUploadVerifiedOutlivesProbeTimeout(t *testing.T) {
	sum := fmt.Sprintf("%x", sha256.Sum256([]byte("data")))
	fakeTool(t, "sha256sum", "sleep 0.5; echo "+sum+"\n")
	_, s := setup(t)
	setVar(t, &runCtxTimeout, 100*time.Millisecond)
	local := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(local, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := dialTest(t, s).UploadVerifiedCtx(t.Context(), local, "~/x", 0o600, sum); err != nil {
		t.Fatal(err)
	}
	if _, err := dialTest(t, s).OutputCtx(t.Context(), "sleep 5"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("OutputCtx lost its cap: %v", err)
	}
}

// Received data keeps a connection whose keepalive replies are stuck behind it; silence still ends it.
func TestKeepaliveCountsReceivedData(t *testing.T) {
	client := rawSSHClient(t, func(<-chan *ssh.Request) { time.Sleep(10 * time.Second) })
	received := new(atomic.Int64)
	var ticks atomic.Int32
	const alive = 20
	v := &VM{ssh: client, done: make(chan struct{}), kaDone: make(chan struct{}), received: received}
	// Each keepalive waits twice: for its turn, then for the missing reply.
	SetDialSleep(func(context.Context, time.Duration) error {
		if ticks.Add(1) <= alive {
			received.Add(1)
		}
		return nil
	})
	defer SetDialSleep(nil)
	go v.keepalive(time.Millisecond, 3)
	select {
	case <-v.done:
	case <-time.After(5 * time.Second):
		t.Fatal("a silent peer kept the connection")
	}
	if n := ticks.Load(); n <= alive+2 {
		t.Fatalf("connection closed after %d waits, while data still arrived", n)
	}
	v.Close()
}

// A full disk or size cap ends the run at once and leaves the connection usable.
func TestRunCtxEndsOnWriteError(t *testing.T) {
	_, s := setup(t)
	v := dialTest(t, s)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	full := errors.New("disk full")
	err := v.RunCtx(ctx, "yes", nil, writerFunc(func([]byte) (int, error) { return 0, full }), nil)
	if !errors.Is(err, full) || ctx.Err() != nil {
		t.Fatalf("err = %v, ctx = %v", err, ctx.Err())
	}
	if out, err := v.OutputCtx(ctx, "echo ok"); err != nil || out != "ok" {
		t.Fatalf("next run = %q, %v", out, err)
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

func TestKeepaliveSkipsProbeWhenReceiving(t *testing.T) {
	var probes atomic.Int32
	client := rawSSHClient(t, func(reqs <-chan *ssh.Request) {
		for r := range reqs {
			if r.Type == "keepalive@openssh.com" {
				probes.Add(1)
			}
			if r.WantReply {
				_ = r.Reply(true, nil)
			}
		}
	})
	received := new(atomic.Int64)
	var ticks atomic.Int32
	v := &VM{ssh: client, done: make(chan struct{}), kaDone: make(chan struct{}), received: received}
	done := make(chan struct{})
	SetDialSleep(func(ctx context.Context, _ time.Duration) error {
		if n := ticks.Add(1); n <= 5 {
			received.Add(1)
			return nil
		}
		close(done)
		<-ctx.Done()
		return ctx.Err()
	})
	defer SetDialSleep(nil)
	go v.keepalive(time.Millisecond, 3)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("keepalive ticks did not advance")
	}
	v.Close()
	if got := probes.Load(); got != 0 {
		t.Fatalf("sent %d keepalive probes while data was arriving, want 0", got)
	}
}

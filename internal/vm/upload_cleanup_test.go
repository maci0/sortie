package vm

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

// errReader fails after one chunk, simulating a broken upload stream.
type errReader struct{ done bool }

func (r *errReader) Read(p []byte) (int, error) {
	if !r.done {
		r.done = true
		copy(p, "partial")
		return 7, nil
	}
	return 0, errors.New("boom")
}

func TestUploadFailureCleansTemp(t *testing.T) {
	srv, s := setup(t)
	v, err := Dial(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	if err := v.UploadCtx(context.Background(), "~/x/y", 0o600, &errReader{}); err == nil {
		t.Fatal("upload with failing reader succeeded")
	}
	if left, err := filepath.Glob(filepath.Join(srv.Home, "x/y.sortie-upload-*")); err != nil || len(left) != 0 {
		t.Fatalf("temp upload left behind: %v, %v", left, err)
	}
	// A clean upload still works and leaves no temp.
	if err := v.UploadCtx(context.Background(), "~/x/z", 0o600, strings.NewReader("ok")); err != nil {
		t.Fatal(err)
	}
	if left, err := filepath.Glob(filepath.Join(srv.Home, "x/z.sortie-upload-*")); err != nil || len(left) != 0 {
		t.Fatalf("clean upload left temp: %v, %v", left, err)
	}
}

// The network ends a connection without Close, up to a minute before the keepalive notices.
func TestCleanupRedialsLostConnection(t *testing.T) {
	srv, s := setup(t)
	v := dialTest(t, s)
	_ = v.ssh.Close()
	left := filepath.Join(srv.Home, "left")
	if err := os.WriteFile(left, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := v.CleanupCtx(t.Context(), "rm ~/left"); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(left); err == nil {
		t.Error("file left behind")
	}
	// The machine's own answer is final: no second connection for a command that failed.
	conns := srv.Conns()
	var exit *ssh.ExitError
	if err := dialTest(t, s).CleanupCtx(t.Context(), "exit 3"); !errors.As(err, &exit) || srv.Conns() != conns+1 {
		t.Errorf("failed cleanup = %v over %d connections", err, srv.Conns()-conns)
	}
}

type cancelAfterFirstRead struct {
	done   bool
	cancel context.CancelFunc
	wait   <-chan struct{}
}

func (r *cancelAfterFirstRead) Read(p []byte) (int, error) {
	if !r.done {
		r.done = true
		return copy(p, "partial"), nil
	}
	r.cancel()
	<-r.wait
	return 0, context.Canceled
}

func TestUploadCancelCleansTemp(t *testing.T) {
	srv, s := setup(t)
	v, err := Dial(t.Context(), s)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	conns := srv.Conns()
	ctx, cancel := context.WithCancel(t.Context())
	r := &cancelAfterFirstRead{cancel: cancel, wait: ctx.Done()}
	if err := v.UploadCtx(ctx, "~/x/cancelled", 0o600, r); !errors.Is(err, context.Canceled) {
		t.Fatalf("UploadCtx = %v, want context.Canceled", err)
	}
	if left, err := filepath.Glob(filepath.Join(srv.Home, "x/cancelled.sortie-upload-*")); err != nil || len(left) != 0 {
		t.Fatalf("temp upload left behind after cancel: %v, %v", left, err)
	}
	if srv.Conns() <= conns {
		t.Fatalf("expected CleanupCtx to redial closed connection (conns=%d, before=%d)", srv.Conns(), conns)
	}
}

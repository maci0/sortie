package vm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/sshtest"
)

func sha256HexForTest(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func setup(t *testing.T) (*sshtest.Server, Conn) {
	t.Helper()
	client, server := t.TempDir(), t.TempDir()
	t.Setenv("HOME", client)
	t.Setenv("SORTIE_SSH_KEY", "")
	t.Setenv("SSH_AUTH_SOCK", "")
	srv := sshtest.Start(t, client, server)
	return srv, Conn{ID: "t", Transport: transportSSH, Addr: srv.Addr, User: "tester"}
}

func TestRunAndUpload(t *testing.T) {
	srv, s := setup(t)
	v, err := Dial(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	if out, err := v.OutputCtx(context.Background(), "echo hi; echo $HOME"); err != nil || out != "hi\n"+srv.Home {
		t.Errorf("Output = %q, %v", out, err)
	}
	if _, err := v.OutputCtx(context.Background(), "echo oops >&2; exit 3"); err == nil || !strings.Contains(err.Error(), "oops") {
		t.Errorf("failing command: %v, want its stderr in the error", err)
	}
	if err := v.UploadCtx(context.Background(), "~/a/b/f", 0o640, strings.NewReader("data")); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(srv.Home, "a/b/f"))
	if err != nil || fi.Mode().Perm() != 0o640 {
		t.Errorf("uploaded file: %v, mode %v", err, fi)
	}
	if b, err := os.ReadFile(filepath.Join(srv.Home, "a/b/f")); err != nil || string(b) != "data" {
		t.Errorf("uploaded content %q, %v; want %q", b, err, "data")
	}
	if left, err := filepath.Glob(filepath.Join(srv.Home, "a/b/f.sortie-upload-*")); err != nil || len(left) != 0 {
		t.Error("temporary upload file left behind")
	}

	local := filepath.Join(t.TempDir(), "bin")
	if err := os.WriteFile(local, []byte("binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := v.UploadVerifiedCtx(context.Background(), local, "~/bin", 0o755, sha256HexForTest([]byte("binary"))); err != nil {
		t.Errorf("UploadVerified with the right sum: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(srv.Home, "bin")); err != nil || string(b) != "binary" {
		t.Errorf("verified upload content %q, %v; want %q", b, err, "binary")
	}
	if err := v.UploadVerifiedCtx(context.Background(), local, "~/bin2", 0o755, sha256HexForTest([]byte("other"))); err == nil {
		t.Error("UploadVerified accepted a wrong checksum")
	}
}

func TestUnknownHostKeyFailsFast(t *testing.T) {
	srv, s := setup(t)
	if err := os.WriteFile(filepath.Join(os.Getenv("HOME"), ".ssh", "known_hosts"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Dial(context.Background(), s)
	if !errors.Is(err, errHostKey) && (err == nil || !strings.Contains(err.Error(), errHostKey.Error())) {
		t.Fatalf("err %v, want a host key error", err)
	}
	if n := srv.Conns(); n != 1 {
		t.Errorf("host key failure: %d attempts, want 1", n)
	}
}

func TestWrongClientKeyFailsFast(t *testing.T) {
	srv, s := setup(t)
	stranger := t.TempDir()
	sshtest.Start(t, stranger, t.TempDir()) // mints a client key this server does not accept
	t.Setenv("SORTIE_SSH_KEY", filepath.Join(stranger, ".ssh", "id_ed25519"))
	if _, err := Dial(context.Background(), s); err == nil || !strings.Contains(err.Error(), "rejected") {
		t.Fatalf("err %v, want key rejected", err)
	}
	if n := srv.Conns(); n != 1 {
		t.Errorf("auth failure: %d attempts, want 1", n)
	}
}

func TestKnownHostsAlgorithms(t *testing.T) {
	srv, _ := setup(t)
	_, algos, err := knownHosts(srv.Addr)
	if err != nil || len(algos) != 1 || algos[0] != "ssh-ed25519" {
		t.Errorf("algorithms %v, %v; want [ssh-ed25519]", algos, err)
	}
}

// sha256sum marks a name holding a backslash by starting its line with one.
func TestUploadVerifiedBackslashPath(t *testing.T) {
	srv, s := setup(t)
	local := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(local, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := dialTest(t, s).UploadVerifiedCtx(t.Context(), local, `~/a\b/f`, 0o600, sha256HexForTest([]byte("data"))); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(srv.Home, `a\b`, "f")); err != nil || string(b) != "data" {
		t.Errorf("uploaded = %q, %v", b, err)
	}
}

type nonConcurrentWriter struct {
	n      int
	closed bool
	err    error
	onHit  func()
}

func (w *nonConcurrentWriter) Write(p []byte) (int, error) {
	if w.closed {
		panic("write after OpenSession returned")
	}
	w.n += len(p)
	if w.onHit != nil {
		w.onHit()
	}
	if w.err != nil {
		return 0, w.err
	}
	return len(p), nil
}

// Cancelling OpenSession's ctx must stop all writes to out before returning,
// and a write error on out must not be masked by a clean command exit.
func TestOpenSessionCancelStopsWriterBeforeReturn(t *testing.T) {
	_, s := setup(t)
	v := dialTest(t, s)

	run, err := v.OpenSession(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	w := &nonConcurrentWriter{onHit: cancel}
	err = run(ctx, `python3 -c 'import sys; [sys.stdout.write("x"*4096) for _ in range(500)]'`, nil, w)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled OpenSession = %v, want context.Canceled", err)
	}
	// Mutate and read w immediately after return; any lingering SSH copy
	// goroutine touching w will trigger -race or panic.
	w.closed = true
	_ = w.n
	time.Sleep(50 * time.Millisecond)

	run2, err := v.OpenSession(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	boom := errors.New("writer boom")
	if err := run2(t.Context(), "echo hi", nil, &nonConcurrentWriter{err: boom}); !errors.Is(err, boom) {
		t.Fatalf("OpenSession write error = %v, want %v", err, boom)
	}
}

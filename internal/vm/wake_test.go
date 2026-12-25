package vm

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/retry"
	"golang.org/x/crypto/ssh"
)

func TestDialWithWakeRetriesAfterTransientFailure(t *testing.T) {
	srv, s := setup(t)
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var online atomic.Bool
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			if !online.Load() {
				_ = c.Close()
				continue
			}
			go func(client net.Conn) {
				defer client.Close()
				up, err := net.DialTimeout("tcp4", srv.Addr, time.Second)
				if err != nil {
					return
				}
				defer up.Close()
				done := make(chan struct{})
				go func() {
					defer close(done)
					buf := make([]byte, 32<<10)
					for {
						n, err := client.Read(buf)
						if n > 0 {
							_, _ = up.Write(buf[:n])
						}
						if err != nil {
							_ = up.Close()
							return
						}
					}
				}()
				buf := make([]byte, 32<<10)
				for {
					n, err := up.Read(buf)
					if n > 0 {
						_, _ = client.Write(buf[:n])
					}
					if err != nil {
						_ = client.Close()
						break
					}
				}
				<-done
			}(c)
		}
	}()
	s.Addr = ln.Addr().String()
	host, port, err := net.SplitHostPort(s.Addr)
	if err != nil {
		t.Fatal(err)
	}
	kh := filepath.Join(os.Getenv("HOME"), ".ssh", "known_hosts")
	b, err := os.ReadFile(kh)
	if err != nil {
		t.Fatal(err)
	}
	_, keyData, _ := strings.Cut(strings.TrimSpace(string(b)), " ")
	if err := os.WriteFile(kh, []byte("["+host+"]:"+port+" "+keyData+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	oldRetry := DialRetry
	DialRetry = retry.Policy{Attempts: 1, Base: time.Millisecond, Max: time.Millisecond}
	t.Cleanup(func() { DialRetry = oldRetry })

	var wakes atomic.Int32
	ctx := WithWake(t.Context(), func(context.Context) error {
		wakes.Add(1)
		online.Store(true)
		return nil
	})
	v, err := Dial(ctx, s)
	if err != nil {
		t.Fatalf("Dial with wake: %v", err)
	}
	v.Close()
	if got := wakes.Load(); got != 1 {
		t.Fatalf("wake calls = %d, want 1", got)
	}
}

func TestDialWithWakeSkipsOnPermanentFailure(t *testing.T) {
	_, s := setup(t)
	s.HostKey = "" // force known_hosts lookup (missing host key -> permanent failure)
	t.Setenv("HOME", t.TempDir())

	var wakes atomic.Int32
	ctx := WithWake(t.Context(), func(context.Context) error {
		wakes.Add(1)
		return nil
	})
	if _, err := Dial(ctx, s); err == nil {
		t.Fatal("expected Dial to fail with unknown host key")
	}
	if got := wakes.Load(); got != 0 {
		t.Fatalf("wake calls = %d, want 0", got)
	}

	// Wrong client key is also a permanent failure.
	_, s = setup(t)
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	blk, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatal(err)
	}
	wrongKey := filepath.Join(t.TempDir(), "id_ed25519")
	if err := os.WriteFile(wrongKey, pem.EncodeToMemory(blk), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SORTIE_SSH_KEY", wrongKey)
	oldRetry := DialRetry
	DialRetry = retry.Policy{Attempts: 2, Base: time.Millisecond, Max: time.Millisecond}
	t.Cleanup(func() { DialRetry = oldRetry })
	if _, err := Dial(ctx, s); err == nil {
		t.Fatal("expected Dial to fail with wrong client key")
	}
	if got := wakes.Load(); got != 0 {
		t.Fatalf("wake calls after wrong client key = %d, want 0", got)
	}
}

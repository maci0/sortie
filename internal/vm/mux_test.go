//go:build unix

package vm

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/crypto/ssh"
)

func startTestMux(t *testing.T, idle time.Duration) (string, func()) {
	t.Helper()
	// Short path under /tmp to stay well below Unix socket sun_path limits.
	dir, err := os.MkdirTemp("", "sortie-mux-*")
	if err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(dir, "m.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		os.RemoveAll(dir)
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = ServeMux(ctx, l, idle)
	}()
	old := muxSocket()
	SetMuxSocket(sock)
	stop := func() {
		SetMuxSocket(old)
		cancel()
		l.Close()
		<-done
		os.RemoveAll(dir)
	}
	t.Cleanup(stop)
	return sock, stop
}

func TestMuxReusesConnectionAndSupportsOps(t *testing.T) {
	srv, conn := setup(t)
	sock, _ := startTestMux(t, 10*time.Second)

	v1, err := Dial(t.Context(), conn)
	if err != nil {
		t.Fatal(err)
	}
	out, err := v1.OutputCtx(t.Context(), "echo hello")
	if err != nil || out != "hello" {
		t.Fatalf("OutputCtx = %q, %v", out, err)
	}
	if err := v1.UploadCtx(t.Context(), "~/mux-file", 0o600, strings.NewReader("payload")); err != nil {
		t.Fatalf("UploadCtx: %v", err)
	}
	v1.Close()

	// Sequential Probe reuses the pooled connection.
	v2, err := Probe(t.Context(), conn)
	if err != nil {
		t.Fatal(err)
	}
	st, err := v2.OpenStream(t.Context(), "x=0", "x=$((x+1)); echo $x")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := st.Call(t.Context(), ""); err != nil || got != "1" {
		t.Fatalf("stream call 1 = %q, %v", got, err)
	}
	if got, err := st.Call(t.Context(), ""); err != nil || got != "2" {
		t.Fatalf("stream call 2 = %q, %v", got, err)
	}
	st.Close()

	// Loopback forwarding works through mux.
	echo, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echo.Close()
	go func() {
		for {
			c, err := echo.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); _, _ = io.Copy(c, c) }()
		}
	}()
	tc, err := v2.DialLoopback(t.Context(), echo.Addr().String())
	if err != nil {
		t.Fatalf("DialLoopback: %v", err)
	}
	_, _ = tc.Write([]byte("ping"))
	buf := make([]byte, 4)
	if _, err := io.ReadFull(tc, buf); err != nil || string(buf) != "ping" {
		t.Fatalf("loopback = %q, %v", buf, err)
	}
	tc.Close()

	// Cancelling one client's RunCtx keeps the remote connection warm.
	cctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if err := v2.RunCtx(cctx, "sleep 30", nil, nil, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("cancelled RunCtx = %v", err)
	}
	v2.Close()

	v3, err := Probe(t.Context(), conn)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := v3.OutputCtx(t.Context(), "cat ~/mux-file"); err != nil || got != "payload" {
		t.Fatalf("after cancel OutputCtx = %q, %v", got, err)
	}
	v3.Close()

	if conns := srv.Conns(); conns != 1 {
		t.Fatalf("remote SSH connections = %d, want 1", conns)
	}
	var list []MuxConnInfo
	deadline := time.Now().Add(2 * time.Second)
	for {
		list, err = MuxStatus(t.Context(), sock)
		if err != nil {
			t.Fatalf("MuxStatus = %+v, %v", list, err)
		}
		if len(list) == 1 && list[0].Users == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("MuxStatus = %+v, want 1 conn with Users=0", list)
		}
		time.Sleep(10 * time.Millisecond)
	}

	MuxEvict(t.Context(), conn)
	list, err = MuxStatus(t.Context(), sock)
	if err != nil || len(list) != 0 {
		t.Fatalf("MuxStatus after evict = %+v, %v", list, err)
	}
}

func TestMuxAuthFingerprintIsolatesKeys(t *testing.T) {
	_, conn := setup(t)
	fp1, err := authFingerprint(t.Context(), conn)
	if err != nil {
		t.Fatal(err)
	}
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(priv, "other")
	if err != nil {
		t.Fatal(err)
	}
	otherKey := filepath.Join(t.TempDir(), "id_ed25519")
	if err := os.WriteFile(otherKey, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SORTIE_SSH_KEY", otherKey)
	fp2, err := authFingerprint(t.Context(), conn)
	if err != nil {
		t.Fatal(err)
	}
	if fp1 == fp2 {
		t.Fatalf("authFingerprint did not change with SORTIE_SSH_KEY")
	}
}

func TestMuxIdleEvictionAndStop(t *testing.T) {
	srv, conn := setup(t)
	sock, _ := startTestMux(t, 120*time.Millisecond)

	v, err := Probe(t.Context(), conn)
	if err != nil {
		t.Fatal(err)
	}
	v.Close()
	if conns := srv.Conns(); conns != 1 {
		t.Fatalf("conns = %d, want 1", conns)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		list, err := MuxStatus(t.Context(), sock)
		if err != nil {
			t.Fatal(err)
		}
		if len(list) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("idle connection was not evicted: %+v", list)
		}
		time.Sleep(25 * time.Millisecond)
	}
	if err := MuxStop(t.Context(), sock); err != nil {
		t.Fatalf("MuxStop: %v", err)
	}
}

func TestDialMuxPreservesNonHostKeyPermanentError(t *testing.T) {
	dir, err := os.MkdirTemp("", "sortie-mux-perm-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "m.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()

	replies := make(chan string, 2)
	replies <- `{"ok":false,"permanent":true,"error":"SSH mux daemon stopping"}` + "\n"
	replies <- `{"ok":false,"permanent":true,"error":"SSH host key check failed: mismatch"}` + "\n"
	go func() {
		for range 2 {
			c, err := l.Accept()
			if err != nil {
				return
			}
			buf := make([]byte, 4096)
			_, _ = c.Read(buf)
			_, _ = io.WriteString(c, <-replies)
			_ = c.Close()
		}
	}()

	s := Conn{ID: "t", Transport: transportSSH, Addr: "127.0.0.1:22", User: "u"}
	_, used, perm, err := dialMux(t.Context(), sock, s, "fp", DialRetry)
	if !used || !perm || err == nil {
		t.Fatalf("non-hostkey permanent = (used=%v, perm=%v, err=%v)", used, perm, err)
	}
	if errors.Is(err, errHostKey) || !strings.Contains(err.Error(), "SSH mux daemon stopping") {
		t.Fatalf("non-hostkey permanent wrapped wrong: %v", err)
	}

	_, used, perm, err = dialMux(t.Context(), sock, s, "fp", DialRetry)
	if !used || !perm || !errors.Is(err, errHostKey) {
		t.Fatalf("hostkey permanent = (used=%v, perm=%v, err=%v), want errHostKey", used, perm, err)
	}
}

func newIdleTestVM() *VM {
	v := &VM{}
	v.once.Do(func() {})
	return v
}

func TestMuxReapEventDriven(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		m := &muxServer{
			ctx:      ctx,
			cancel:   cancel,
			idle:     10 * time.Second,
			entries:  make(map[muxKey]*muxEntry),
			flights:  make(map[muxKey]*muxFlight),
			reapWake: make(chan struct{}, 1),
		}
		m.wg.Go(m.reap)
		synctest.Wait()

		// Initial empty scan runs once, then sleeps with zero polling.
		if got := m.reapScans.Load(); got != 1 {
			t.Fatalf("initial reapScans = %d, want 1", got)
		}
		time.Sleep(10 * time.Minute)
		synctest.Wait()
		if got := m.reapScans.Load(); got != 1 {
			t.Fatalf("empty idle reapScans = %d, want 1 (zero polling)", got)
		}

		// Active entries do not arm the reaper timer or poll.
		k1 := muxKey{transport: "ssh", addr: "h1:22", user: "u"}
		e1 := &muxEntry{key: k1, id: "1", v: newIdleTestVM(), users: 1, clients: make(map[net.Conn]struct{})}
		k2 := muxKey{transport: "ssh", addr: "h2:22", user: "u"}
		e2 := &muxEntry{key: k2, id: "2", v: newIdleTestVM(), users: 1, clients: make(map[net.Conn]struct{})}
		m.mu.Lock()
		m.entries[k1] = e1
		m.entries[k2] = e2
		m.mu.Unlock()
		time.Sleep(10 * time.Minute)
		synctest.Wait()
		if got := m.reapScans.Load(); got != 1 {
			t.Fatalf("active-only reapScans = %d, want 1 (zero polling)", got)
		}

		// Release e1, wait 4s, release e2: e1 must reap at t=10s, e2 at t=14s.
		m.release(e1, nil)
		synctest.Wait()
		if got := m.reapScans.Load(); got != 2 {
			t.Fatalf("after release e1 reapScans = %d, want 2", got)
		}

		time.Sleep(4 * time.Second)
		synctest.Wait()
		m.release(e2, nil)
		synctest.Wait()
		if got := m.reapScans.Load(); got != 3 {
			t.Fatalf("after release e2 reapScans = %d, want 3", got)
		}

		// Just before e1 expires, both remain.
		time.Sleep(6*time.Second - time.Nanosecond)
		synctest.Wait()
		m.mu.Lock()
		remaining := len(m.entries)
		m.mu.Unlock()
		if remaining != 2 {
			t.Fatalf("before e1 deadline remaining = %d, want 2", remaining)
		}

		// At exact e1 deadline, only e1 is reaped.
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		m.mu.Lock()
		_, has1 := m.entries[k1]
		_, has2 := m.entries[k2]
		m.mu.Unlock()
		if has1 || !has2 {
			t.Fatalf("at e1 deadline has1=%v has2=%v, want false true", has1, has2)
		}

		// At exact e2 deadline (4s later), e2 is reaped promptly.
		time.Sleep(4 * time.Second)
		synctest.Wait()
		m.mu.Lock()
		remaining = len(m.entries)
		m.mu.Unlock()
		if remaining != 0 {
			t.Fatalf("at e2 deadline remaining = %d, want 0", remaining)
		}

		// Once empty again, zero further wakeups occur.
		scansAfterReap := m.reapScans.Load()
		time.Sleep(10 * time.Minute)
		synctest.Wait()
		if got := m.reapScans.Load(); got != scansAfterReap {
			t.Fatalf("post-reap idle reapScans = %d, want %d (zero polling)", got, scansAfterReap)
		}

		cancel()
		m.wg.Wait()
	})
}

// A slow remote dial (taking longer than muxHeaderTimeout) must not fail
// writeMuxResp with i/o timeout from the stale request-header deadline.
func TestMuxSlowDialOutlivesHeaderTimeout(t *testing.T) {
	srv, conn := setup(t)
	// Proxy TCP connections to srv.Addr with a delay exceeding muxHeaderTimeout.
	proxy, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer proxy.Close()
	go func() {
		for {
			in, err := proxy.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				time.Sleep(120 * time.Millisecond)
				out, err := net.Dial("tcp4", srv.Addr)
				if err != nil {
					return
				}
				defer out.Close()
				go func() { _, _ = io.Copy(out, c); _ = out.Close() }()
				_, _ = io.Copy(c, out)
			}(in)
		}
	}()
	// Record the host key under the proxy address too.
	khPath := filepath.Join(os.Getenv("HOME"), ".ssh", "known_hosts")
	khData, err := os.ReadFile(khPath)
	if err != nil {
		t.Fatal(err)
	}
	ph, pp, _ := net.SplitHostPort(proxy.Addr().String())
	_, keyPart, _ := strings.Cut(string(khData), " ")
	if err := os.WriteFile(khPath, []byte(string(khData)+"["+ph+"]:"+pp+" "+keyPart), 0o600); err != nil {
		t.Fatal(err)
	}
	conn.Addr = proxy.Addr().String()

	oldTimeout := muxHeaderTimeout
	muxHeaderTimeout = 40 * time.Millisecond
	t.Cleanup(func() { muxHeaderTimeout = oldTimeout })

	startTestMux(t, 10*time.Second)
	v, err := Probe(t.Context(), conn)
	if err != nil {
		t.Fatalf("slow mux dial failed: %v", err)
	}
	defer v.Close()
	if out, err := v.OutputCtx(t.Context(), "echo ok"); err != nil || out != "ok" {
		t.Fatalf("OutputCtx = %q, %v", out, err)
	}
}

// Stderr must not race CloseWrite or truncate when stdout finishes earlier.
func TestMuxBridgeStderrNoRaceOrTruncation(t *testing.T) {
	_, conn := setup(t)
	startTestMux(t, 10*time.Second)

	v, err := Dial(t.Context(), conn)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()

	wantErr := strings.Repeat("e", 32<<10) + "\n"
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			var out, errb bytes.Buffer
			cmd := `printf out; exec 1>&-; python3 -c 'import sys; sys.stderr.write("e"*32768 + "\n")'`
			if err := v.RunCtx(t.Context(), cmd, nil, &out, &errb); err != nil {
				t.Errorf("RunCtx: %v", err)
				return
			}
			if out.String() != "out" {
				t.Errorf("stdout = %q, want %q", out.String(), "out")
			}
			if errb.String() != wantErr {
				t.Errorf("stderr len = %d, want %d", errb.Len(), len(wantErr))
			}
		})
	}
	wg.Wait()
}

// A client whose authFP does not match the mux daemon's credentials/known_hosts
// must receive a fallback response instead of having the daemon substitute its
// own keys and cache the connection under the client's fingerprint.
func TestMuxAuthFingerprintMismatchFallsBack(t *testing.T) {
	srv, conn := setup(t)
	sock, _ := startTestMux(t, 10*time.Second)

	v, used, perm, err := dialMux(t.Context(), sock, conn, "mismatched-client-fp", DialRetry)
	if used || perm || err != nil || v != nil {
		t.Fatalf("dialMux mismatch = (v=%v, used=%v, perm=%v, err=%v), want fallback (nil, false, false, nil)", v, used, perm, err)
	}
	if conns := srv.Conns(); conns != 0 {
		t.Fatalf("daemon dialed remote %d times on mismatched authFP, want 0", conns)
	}
	if list, err := MuxStatus(t.Context(), sock); err != nil || len(list) != 0 {
		t.Fatalf("MuxStatus after mismatch = %+v, %v; want empty", list, err)
	}
}

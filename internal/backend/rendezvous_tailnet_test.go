//go:build !windows

package backend

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/ntfy"
)

// TestTailnetPostCmd runs the bootstrap's tailnet post against a fake tailscale CLI: it must join as
// host <topic> with the key from TS_AUTHKEY and serve the address, and do nothing without the key.
func TestTailnetPostCmd(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not on PATH")
	}
	tmp := t.TempDir()
	dir := filepath.Join(tmp, "sortie-ts-sortie-t")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "tailscale"), []byte("#!/bin/sh\necho \"$*\" >> \"$(dirname \"$0\")/calls\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("unix", filepath.Join(dir, "ts.sock")) // a running tailscaled
	if err != nil {
		t.Skipf("unix socket: %v", err)
	}
	defer l.Close()
	post, err := TailnetRendezvous{}.postCmd("sortie-t", `$(tc_addr "$tc_dir")`)
	if err != nil {
		t.Fatal(err)
	}
	run := func(key string) error {
		cmd := exec.Command(bash, "-c", `tc_dir=unused; tc_addr() { echo tcADDRESS; }; `+post)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "TMPDIR=" + tmp, "TS_AUTHKEY=" + key}
		return cmd.Run()
	}
	if run("") == nil {
		t.Error("post without TS_AUTHKEY succeeded")
	}
	if _, err := os.Stat(filepath.Join(dir, "calls")); err == nil {
		t.Error("post without TS_AUTHKEY ran tailscale")
	}
	if err := run("tskey-auth-x"); err != nil {
		t.Fatalf("post: %v", err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "calls"))
	if got := string(b); !strings.Contains(got, "up --auth-key=tskey-auth-x --hostname=sortie-t ") || !strings.Contains(got, "serve --bg --http=8467 text:tailcat=tcADDRESS") {
		t.Errorf("tailscale calls:\n%s", got)
	}
}

// TestTailnetWaitAddress: the wait keeps polling while the host is unreachable or Serve answers
// non-200, then returns the served address.
func TestTailnetWaitAddress(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) < 2 {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte("tailcat=tcABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmn0123"))
	}))
	defer srv.Close()
	var dialed atomic.Int32
	c := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
		if addr != "sortie-t:8467" {
			t.Errorf("dialed %s", addr)
		}
		if dialed.Add(1) == 1 {
			return nil, &net.DNSError{Err: "no such host", Name: "sortie-t", IsNotFound: true}
		}
		return (&net.Dialer{}).DialContext(ctx, "tcp", srv.Listener.Addr().String())
	}}}
	timing := ntfy.Default().WithSleep(func(context.Context, time.Duration) error { return nil })
	got, err := TailnetRendezvous{Timing: timing, HTTP: c}.WaitAddress(context.Background(), "sortie-t", time.Hour, func() error { return nil })
	if err != nil || !strings.HasPrefix(got, "tcABCDEF") {
		t.Fatalf("WaitAddress = %q, %v", got, err)
	}
}

// TestFetchCmdUsesCache: a tarball the Build cached is copied, with no download.
func TestFetchCmdUsesCache(t *testing.T) {
	home := t.TempDir()
	cache := filepath.Join(home, ".cache", "tc")
	if err := os.MkdirAll(cache, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cache, filepath.Base(tailscaleURL())), []byte("cached"), 0o600); err != nil {
		t.Fatal(err)
	}
	cp, err := exec.LookPath("cp")
	if err != nil {
		t.Skip("cp not on PATH")
	}
	bin := filepath.Join(home, "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(cp, filepath.Join(bin, "cp")); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(home, "ts.tgz")
	cmd := exec.Command("sh", "-c", fetchCmd(tailscaleURL(), dst))
	cmd.Env = []string{"HOME=" + home, "PATH=" + bin} // cp only, no curl: only the cache can satisfy it
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("fetch: %v %s", err, out)
	}
	if b, _ := os.ReadFile(dst); string(b) != "cached" {
		t.Errorf("dst = %q", b)
	}
}

//go:build linux

package agent

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestLoopbackScanIPv4AndIPv6(t *testing.T) {
	dir := t.TempDir()
	tcp4 := filepath.Join(dir, "tcp")
	tcp6 := filepath.Join(dir, "tcp6")

	// Port 10248 = 0x2808, port 4646 = 0x1226, port 5901 = 0x170D, port 5902 = 0x170E
	v4Content := `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 0100007F:2808 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 1001 1 0 100 0 0 10 0
   1: 00000000:1226 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 1002 1 0 100 0 0 10 0
`
	v6Content := `  sl  local_address                         remote_address                        st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 00000000000000000000000001000000:1226 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 2001 1 0 100 0 0 10 0
   1: 00000000000000000000000001000000:2808 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 2002 1 0 100 0 0 10 0
   2: 00000000000000000000000001000000:170D 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 2003 1 0 100 0 0 10 0
   3: 0000000000000000FFFF00000100007F:170E 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 2004 1 0 100 0 0 10 0
`
	if err := os.WriteFile(tcp4, []byte(v4Content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tcp6, []byte(v6Content), 0o600); err != nil {
		t.Fatal(err)
	}
	paths := []string{tcp4, tcp6}

	if got := loopbackListenHosts(paths, "10248"); !slices.Equal(got, []string{"127.0.0.1", "[::1]"}) {
		t.Fatalf("port 10248 hosts = %v, want [127.0.0.1 [::1]]", got)
	}
	// 4646 on 0.0.0.0 is ignored, [::1] is detected.
	if got := loopbackListenHosts(paths, "4646"); !slices.Equal(got, []string{"[::1]"}) {
		t.Fatalf("port 4646 hosts = %v, want [[::1]]", got)
	}
	if got := loopbackListenHosts(paths, "5902"); !slices.Equal(got, []string{"127.0.0.1"}) {
		t.Fatalf("port 5902 IPv4-mapped hosts = %v, want [127.0.0.1]", got)
	}
	if !inodesHaveLoopbackListener(paths, map[string]bool{"2001": true}) {
		t.Fatal("expected IPv6 loopback inode 2001 to match")
	}
	if !inodesHaveLoopbackListener(paths, map[string]bool{"2004": true}) {
		t.Fatal("expected IPv4-mapped loopback inode 2004 to match")
	}
	if inodesHaveLoopbackListener(paths, map[string]bool{"1002": true}) {
		t.Fatal("expected 0.0.0.0 inode 1002 not to match loopback")
	}
	if got := findVNCPortIn(paths); got != 5901 {
		t.Fatalf("findVNCPortIn = %d, want 5901", got)
	}
}

func TestHealthCommMatcher(t *testing.T) {
	cases := []struct {
		profile string
		comm    string
		want    bool
	}{
		{"gauntlet", "gauntlet", true},
		{"gauntlet", "gauntlet2", false},
		{"bench", "profile", true},
		{"bench", "python", true},
		{"bench", "python3.12", true},
		{"bench", "python3x", false},
		{"geekbench", "profile", true},
		{"blender", "blender", true},
		{"ghrunner", "Runner.Listener", true},
		{"ghrunner", "RunnerXListener", false},
		{"k0s", "kubelet", true},
		{"nomad", "nomad", true},
		{"paseo", "paseo-bun", true},
		{"custom", "myproc", true},
		{"custom", "", false},
		{"custom", "\n", false},
	}
	for _, tc := range cases {
		if got := healthCommMatcher(tc.profile)(tc.comm); got != tc.want {
			t.Errorf("healthCommMatcher(%q)(%q) = %v, want %v", tc.profile, tc.comm, got, tc.want)
		}
	}
}

func TestNVIDIACacheAndBootInvariants(t *testing.T) {
	s := NewServer("test")
	t.Setenv("PATH", t.TempDir())
	if gpus := s.readNVIDIA(t.Context()); gpus != nil {
		t.Fatalf("expected nil GPUs when nvidia-smi absent, got %+v", gpus)
	}
	s.nvidia.mu.Lock()
	nextLook := s.nvidia.nextLook
	s.nvidia.mu.Unlock()
	if !nextLook.After(time.Now().Add(time.Minute)) {
		t.Fatalf("expected negative cache deadline in future, got %v", nextLook)
	}

	// Fake nvidia-smi that writes a counter so we verify TTL caching.
	binDir := t.TempDir()
	counter := filepath.Join(binDir, "calls")
	script := "#!/bin/sh\necho x >> " + counter + "\necho '0, Test GPU, 42, 100, 1000'\n"
	if err := os.WriteFile(filepath.Join(binDir, "nvidia-smi"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir)
	s2 := NewServer("test")
	g1 := s2.readNVIDIA(t.Context())
	g2 := s2.readNVIDIA(t.Context())
	if len(g1) != 1 || len(g2) != 1 || g1[0].Name != "Test GPU" || g1[0].UtilPercent != 42 {
		t.Fatalf("unexpected GPUs: g1=%+v g2=%+v", g1, g2)
	}
	b, err := os.ReadFile(counter)
	if err != nil || len(b) != 2 { // "x\n" once
		t.Fatalf("expected nvidia-smi to be called once due to TTL cache, got %q err=%v", string(b), err)
	}

	if archName() == "" {
		t.Fatal("archName returned empty")
	}
	if clockTicks() == 0 {
		t.Fatal("clockTicks returned 0")
	}
}

func TestLoopbackHTTPGetOK(t *testing.T) {
	statusCases := []struct {
		line string
		want bool
	}{
		{"HTTP/1.1 200 OK\r", true},
		{"HTTP/1.0 204 No Content", true},
		{"HTTP/1.1 299", true},
		{"HTTP/1.1 199 Continue\r", false},
		{"HTTP/1.1 302 Found\r", false},
		{"HTTP/1.1 404 Not Found\r", false},
		{"HTTP/1.1 503 Service Unavailable\r", false},
		{"HTTP/2.0 200 OK\r", false},
		{"HTTP/1.1 2000 OK\r", false},
		{"HTTP/1.1 20X OK\r", false},
		{"", false},
	}
	for _, tc := range statusCases {
		if got := parseHTTPStatus2xx([]byte(tc.line)); got != tc.want {
			t.Errorf("parseHTTPStatus2xx(%q) = %v, want %v", tc.line, got, tc.want)
		}
	}

	if loopbackHTTPGetOK(t.Context(), "example.com", "80", "/") {
		t.Fatal("expected non-loopback host to be refused")
	}

	serveResp := func(t *testing.T, addr string, chunks ...string) (string, string) {
		t.Helper()
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			return "", ""
		}
		t.Cleanup(func() { _ = ln.Close() })
		go func() {
			for {
				conn, err := ln.Accept()
				if err != nil {
					return
				}
				go func(c net.Conn) {
					defer c.Close()
					var buf [512]byte
					_, _ = c.Read(buf[:])
					for _, ch := range chunks {
						_, _ = c.Write([]byte(ch))
						if len(chunks) > 1 {
							time.Sleep(5 * time.Millisecond)
						}
					}
				}(conn)
			}
		}()
		host, port, err := net.SplitHostPort(ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		if host == "::1" {
			host = "[::1]"
		}
		return host, port
	}

	// Split status line across TCP writes.
	h, p := serveResp(t, "127.0.0.1:0", "HTTP/1.1 ", "200 OK\r\n", "Content-Length: 2\r\n\r\nok")
	if h == "" {
		t.Fatal("failed to bind 127.0.0.1:0")
	}
	if !loopbackHTTPGetOK(t.Context(), h, p, "/healthz") {
		t.Fatal("expected 200 OK (split packet) to return true")
	}

	// Redirect must not be followed.
	h, p = serveResp(t, "127.0.0.1:0", "HTTP/1.1 302 Found\r\nLocation: http://127.0.0.1/\r\n\r\n")
	if loopbackHTTPGetOK(t.Context(), h, p, "/healthz") {
		t.Fatal("expected 302 redirect to return false")
	}

	// 503 fails.
	h, p = serveResp(t, "127.0.0.1:0", "HTTP/1.0 503 Service Unavailable\r\n\r\n")
	if loopbackHTTPGetOK(t.Context(), h, p, "/healthz") {
		t.Fatal("expected 503 to return false")
	}

	// IPv6 loopback if available.
	if h6, p6 := serveResp(t, "[::1]:0", "HTTP/1.1 200 OK\r\n\r\n"); h6 != "" {
		if !loopbackHTTPGetOK(t.Context(), h6, p6, "/v1/agent/health?type=client") {
			t.Fatal("expected IPv6 loopback 200 OK to return true")
		}
	}
}

func TestServerCrossConnectionCancelIsolation(t *testing.T) {
	srv := NewServer("test")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	// Connection A starts a slow first stats call with ID 1.
	aInR, aInW := io.Pipe()
	aOutR, aOutW := io.Pipe()
	aDone := make(chan struct{})
	go func() {
		defer close(aDone)
		_ = srv.Serve(ctx, aInR, aOutW)
	}()
	clientA := NewClient(aInW, aOutR, func() {
		_ = aInR.Close()
		_ = aOutW.Close()
		_ = aOutR.Close()
	})

	// Connection B shares srv and sends a cancel notification for ID 1.
	bInR, bInW := io.Pipe()
	bOutR, bOutW := io.Pipe()
	bDone := make(chan struct{})
	go func() {
		defer close(bDone)
		_ = srv.Serve(ctx, bInR, bOutW)
	}()
	defer func() {
		_ = bInW.Close()
		_ = bInR.Close()
		_ = bOutW.Close()
		_ = bOutR.Close()
		clientA.Close()
		cancel()
		<-aDone
		<-bDone
	}()

	resCh := make(chan error, 1)
	go func() {
		var st StatsResult
		resCh <- clientA.Call(ctx, "stats", nil, &st)
	}()
	time.Sleep(150 * time.Millisecond)
	if _, err := io.WriteString(bInW, `{"method":"cancel","params":{"id":1}}`+"\n"); err != nil {
		t.Fatal(err)
	}
	if err := <-resCh; err != nil {
		t.Fatalf("clientA stats was cancelled by clientB: %v", err)
	}
}

func TestParseMeminfoMalformedAndHealthGuards(t *testing.T) {
	if _, _, err := parseMeminfoBytes([]byte("MemTotal: 1000 kB\nMemAvailable: nope kB\n")); err == nil {
		t.Fatal("expected malformed MemAvailable to return error")
	}

	dir := t.TempDir()
	// Pre-cancelled context must return context.Canceled, not "stopped"/"unknown".
	cctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := handleHealth(cctx, HealthParams{Dir: dir, Target: "=none:"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("handleHealth canceled = %v, want context.Canceled", err)
	}

	// Empty Target must return unknown/tmux without querying tmux.
	hr, err := handleHealth(t.Context(), HealthParams{Dir: dir, Target: ""})
	if err != nil || hr.Status != "unknown" || hr.Check != "tmux" {
		t.Fatalf("handleHealth empty target = %+v, %v; want unknown/tmux", hr, err)
	}

	// Leading-dash Container must be rejected before invoking docker.
	binDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(binDir, "tmux"), []byte("#!/bin/sh\necho 123\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	dockerMarker := filepath.Join(binDir, "docker-ran")
	if err := os.WriteFile(filepath.Join(binDir, "docker"), []byte("#!/bin/sh\ntouch "+dockerMarker+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir)
	hr, err = handleHealth(t.Context(), HealthParams{Dir: dir, Target: "=s:", Image: "img", Container: "--format=bad"})
	if err != nil || hr.Status != "unknown" || hr.Check != "container" {
		t.Fatalf("handleHealth flag container = %+v, %v; want unknown/container", hr, err)
	}
	if _, err := os.Stat(dockerMarker); !os.IsNotExist(err) {
		t.Fatal("docker should not have been invoked for flag-like container name")
	}
}

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/maci0/sortie/internal/agent"
	"github.com/maci0/sortie/internal/backend"
	"github.com/maci0/sortie/internal/remote"
	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/vm"
)

func TestFindAgentBinaryRejectsTraversal(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	secret := filepath.Join(cache, "secret.key")
	copyTestWrite(t, secret, "top-secret-key", 0o600)

	app := &App{Version: "1.0.0", Store: session.Store{Dir: t.TempDir()}, Out: &bytes.Buffer{}, Err: &bytes.Buffer{}}
	// Path traversal in goarch/goos must never escape the agent cache directory.
	for _, tc := range [][2]string{
		{"linux", "/../../../../" + strings.TrimPrefix(filepath.ToSlash(secret), "/")},
		{"linux", "../../../secret.key"},
		{"../linux", "amd64"},
		{"linux", `..\..\secret.key`},
		{"linux", "amd64\n"},
	} {
		if p, sum := app.findAgentBinary(tc[0], tc[1]); p != "" || sum != "" {
			t.Fatalf("findAgentBinary(%q, %q) = (%q, %q), want empty", tc[0], tc[1], p, sum)
		}
	}

	// Traversal in Version must not escape the agent cache directory.
	badVer := &App{Version: "../../..", Store: app.Store, Out: &bytes.Buffer{}, Err: &bytes.Buffer{}}
	copyTestWrite(t, filepath.Join(cache, "sortie-agent_linux_amd64"), "not-an-agent", 0o600)
	if p, _ := badVer.findAgentBinary("linux", "amd64"); p == filepath.Join(cache, "sortie-agent_linux_amd64") {
		t.Fatalf("findAgentBinary escaped agent cache with bad version: %q", p)
	}

	// End-to-end check against remote uname returning a traversal payload.
	if runtime.GOOS != "windows" {
		bin := t.TempDir()
		copyTestWrite(t, filepath.Join(bin, "uname"), "#!/bin/sh\nif [ \"$1\" = -s ]; then echo linux; else echo '/../../../secret.key'; fi\n", 0o700)
		t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
		t.Setenv("SORTIE_AGENT", "1")
		f := newFixture(t)
		f.app.Version = "1.0.0"
		v, err := vm.Dial(t.Context(), connOf(f.s))
		if err != nil {
			t.Fatal(err)
		}
		defer v.Close()
		p, _, _, err := f.app.locateAgentBinary(t.Context(), v)
		if err == nil || p != "" {
			t.Fatalf("locateAgentBinary with malicious uname = (%q, %v), want error", p, err)
		}
	}
}

func TestAgentStopErrorsAndSanitizedOutput(t *testing.T) {
	f := newFixture(t)
	if err := f.app.Store.Save(f.s); err != nil {
		t.Fatal(err)
	}

	// Invalid SORTIE_AGENT path must fail agent stop instead of reporting stopped.
	t.Setenv("SORTIE_AGENT", filepath.Join(t.TempDir(), "does-not-exist"))
	if err := f.app.agentCmd(t.Context(), []string{"stop", f.s.ID}); err == nil {
		t.Fatal("agent stop succeeded with missing SORTIE_AGENT binary")
	}

	t.Setenv("SORTIE_AGENT", "relative/sortie-agent")
	var usage usageError
	if err := f.app.agentCmd(t.Context(), []string{"stop", f.s.ID}); !errors.As(err, &usage) {
		t.Fatalf("agent stop with relative SORTIE_AGENT = %v, want usageError", err)
	}

	// Remote daemon fields must be sanitized before writing to terminal output.
	out := &bytes.Buffer{}
	app := &App{Out: out, Err: &bytes.Buffer{}}
	ver := "1.0\x1b[31m\nforged"
	pid := 42
	ms, ec := 1, 1
	err := app.printAgentCmdOutput(agentCmdOutput{
		ID:            f.s.ID,
		Action:        "status",
		DaemonVersion: &ver,
		PID:           &pid,
		MetricSamples: &ms,
		EventCount:    &ec,
		Supervised: []agent.SupervisedStatus{{
			Spec:  agent.SuperviseSpec{ID: "id\x1b[2J"},
			State: "run\nfake",
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "\x1b") || strings.Contains(out.String(), "\nforged") || strings.Contains(out.String(), "\nfake") {
		t.Fatalf("unsanitized status output: %q", out.String())
	}

	out.Reset()
	err = app.printAgentCmdOutput(agentCmdOutput{
		ID:     f.s.ID,
		Action: "events",
		Events: []agent.Event{{
			Seq:       1,
			Timestamp: 1700000000,
			SessionID: "sess\x1b[31m",
			Kind:      "kind\nline",
			Detail:    "detail\x1b]52;c;bad\x07",
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "\x1b") || strings.Contains(out.String(), "\x07") || strings.Contains(out.String(), "\nline") {
		t.Fatalf("unsanitized events output: %q", out.String())
	}
}

func TestPortForwardOnSharedVMCancelsHalfClosedRelay(t *testing.T) {
	addr, _ := forwardingServer(t)
	clientEOF := make(chan struct{})
	releaseRemote := make(chan struct{})
	service, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		close(releaseRemote)
		service.Close()
	}()
	go func() {
		for {
			c, err := service.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_, _ = io.Copy(io.Discard, c)
				select {
				case clientEOF <- struct{}{}:
				default:
				}
				// Hold the server side open without replying until the test exits.
				<-releaseRemote
			}()
		}
	}()

	free, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	local := free.Addr().String()
	free.Close()

	ready := make(chan struct{}, 1)
	a := &App{Err: writerFunc(func(p []byte) (int, error) {
		if strings.Contains(string(p), "->") {
			select {
			case ready <- struct{}{}:
			default:
			}
		}
		return len(p), nil
	})}
	s := &session.Session{ID: "1207-150000", Backend: "ssh", Transport: session.TransportSSH, Addr: addr, User: "tester"}
	shared := &sharedVM{}
	defer shared.close()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- a.forwardPortOn(ctx, shared, s, local, service.Addr().String(), false) }()
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("forward ended early: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("forward did not become ready")
	}

	c, err := net.Dial("tcp4", local)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	// Half-close local write side so pump(d, c) finishes while pump(c, d) blocks on d.Read().
	if err := c.(*net.TCPConn).CloseWrite(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-clientEOF:
	case <-time.After(5 * time.Second):
		t.Fatal("remote service did not observe client half-close")
	}

	// Cancel forwardPortOn BEFORE shared.close(), matching supervisor shutdown order.
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("forwardPortOn = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("forwardPortOn deadlocked waiting for half-closed relay on sharedVM")
	}
}

func TestCopyUploadTrailingSlashRejectsTraversal(t *testing.T) {
	src := filepath.Join(t.TempDir(), "file.txt")
	copyTestWrite(t, src, "hello", 0o600)
	app := &App{Store: session.Store{Dir: t.TempDir()}, Out: &bytes.Buffer{}, Err: &bytes.Buffer{}}
	for _, dst := range []string{
		"worker:~/../etc/",
		"worker:/tmp/../etc/",
		"worker:~other/../x/",
		"worker:../escape/",
	} {
		var usage usageError
		if err := app.cp(t.Context(), []string{src, dst}); !errors.As(err, &usage) {
			t.Errorf("cp %s = %v, want usageError", dst, err)
		}
	}
}

func TestCopyResumeDownloadCapsExcessBytes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires POSIX remote tools")
	}
	a, s, _ := streamCmdFixture(t)
	if err := a.Store.SaveNew(s); err != nil {
		t.Fatal(err)
	}
	dir, bin := t.TempDir(), t.TempDir()
	src, dst := filepath.Join(dir, "source"), filepath.Join(dir, "download")
	copyTestWrite(t, src, "0123456789abcdef", 0o600)
	// Return more bytes than the fingerprinted size of 16 bytes.
	head := copyTestTool(t, "head")
	copyTestWrite(t, filepath.Join(bin, "head"), "#!/bin/sh\nif [ \"$2\" = 16 ]; then printf '0123456789abcdefEXTRA'; exit 0; fi\nexec "+remote.Quote(head)+" \"$@\"\n", 0o700)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	err := a.dispatch(t.Context(), []string{"cp", "--resume", s.ID + ":" + src, dst})
	if err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("oversized resume download = %v, want size/checksum mismatch", err)
	}
	if _, err := os.Lstat(dst); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("destination published after oversized download: %v", err)
	}
	checkpoint := filepath.Join(dir, copyCheckpoint(s.ID+"\x00"+filepath.ToSlash(src)+"\x00download"))
	if _, err := os.Lstat(checkpoint); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("oversized download saved corrupt checkpoint: %v", err)
	}
}

func TestSyncReverifiesExistingDirsBeforePublish(t *testing.T) {
	requireSyncTools(t)
	_, s, _ := streamCmdFixture(t)
	v, err := vm.Dial(t.Context(), connOf(s))
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()

	local := t.TempDir()
	if err := os.Mkdir(filepath.Join(local, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	copyTestWrite(t, filepath.Join(local, "sub", "data.txt"), "new", 0o600)

	remoteRoot := t.TempDir()
	outside := t.TempDir()
	copyTestWrite(t, filepath.Join(outside, "data.txt"), "keep", 0o600)
	subDir := filepath.Join(remoteRoot, "sub")
	if err := os.Mkdir(subDir, 0o700); err != nil {
		t.Fatal(err)
	}

	// Swap pre-existing subDir for a symlink to outside right as syncPublishScript extracts the archive.
	bin := t.TempDir()
	tarTool := remote.Quote(copyTestTool(t, "tar"))
	copyTestWrite(t, filepath.Join(bin, "tar"), "#!/bin/sh\nrm -rf "+remote.Quote(subDir)+" && ln -s "+remote.Quote(outside)+" "+remote.Quote(subDir)+"\nexec "+tarTool+" \"$@\"\n", 0o700)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	if _, err := syncTree(t.Context(), v, local, remoteRoot); err == nil || !strings.Contains(err.Error(), "symbolic link") {
		t.Fatalf("sync with swapped existing subdir = %v, want symbolic link error", err)
	}
	if got, err := os.ReadFile(filepath.Join(outside, "data.txt")); err != nil || string(got) != "keep" {
		t.Fatalf("outside file = %q, %v; want untouched 'keep'", got, err)
	}
}

func TestHistoryRejectsControlCharsInUsageSource(t *testing.T) {
	dir := t.TempDir()
	eventsDir := filepath.Join(dir, "events")
	if err := os.MkdirAll(eventsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	rec := event{
		Time:    time.Now().UTC().Format(time.RFC3339Nano),
		ID:      "1207-150000",
		Action:  "usage",
		Backend: "grok",
		Profile: "gauntlet",
		Usage:   &backend.Usage{TotalTokens: 10, Source: "bad\x1b[31m\nforged"},
	}
	data, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	copyTestWrite(t, filepath.Join(eventsDir, "20260101T000000.000000000-bad.json"), string(data)+"\n", 0o600)

	var out, errBuf bytes.Buffer
	app := &App{Store: session.Store{Dir: dir}, Out: &out, Err: &errBuf}
	if err := app.history(t.Context(), nil, false); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "\x1b") || strings.Contains(out.String(), "forged") {
		t.Fatalf("history printed unsanitized usage source: %q", out.String())
	}
	if !strings.Contains(errBuf.String(), "skipped invalid event record") {
		t.Fatalf("expected invalid record warning, stderr = %q", errBuf.String())
	}
}

func TestProbePoolPutAfterCloseAllClosesConn(t *testing.T) {
	addr, _ := forwardingServer(t)
	s := &session.Session{ID: "1207-150000", Backend: "ssh", Transport: session.TransportSSH, Addr: addr, User: "tester"}
	v, err := vm.Probe(t.Context(), connOf(s))
	if err != nil {
		t.Fatal(err)
	}
	waited := make(chan struct{})
	go func() {
		v.Wait()
		close(waited)
	}()

	pool := newProbePool(probeSpec{})
	pool.closeAll()
	pool.put(s.ID, &probeConn{conn: connOf(s), v: v})

	pool.mu.Lock()
	n := len(pool.conns)
	pool.mu.Unlock()
	if n != 0 {
		t.Fatalf("pool kept %d connections after closeAll", n)
	}
	select {
	case <-waited:
	case <-time.After(5 * time.Second):
		v.Close()
		t.Fatal("probeConn was not closed when put after closeAll")
	}
}

func TestAgentDaemonAutoStartRecoversStaleSocket(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux resident daemon")
	}
	bin := buildTestAgent(t)
	f := newFixture(t)
	t.Setenv("SORTIE_AGENT", bin)
	t.Setenv("SORTIE_AGENT_DAEMON", "1")

	// Plant a stale Unix socket file where no daemon is listening.
	agentDir := filepath.Join(f.srv.Home, ".sortie", "agent")
	if err := os.MkdirAll(agentDir, 0o700); err != nil {
		t.Fatal(err)
	}
	sockPath := filepath.Join(agentDir, "daemon.sock")
	l, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatal(err)
	}
	l.(*net.UnixListener).SetUnlinkOnClose(false)
	l.Close()

	v, err := vm.Dial(t.Context(), connOf(f.s))
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	t.Cleanup(func() {
		f.app.Out = &bytes.Buffer{}
		_ = f.app.agentCmd(t.Context(), []string{"stop", "--force", f.s.ID})
	})

	ag, err := f.app.openAgentDaemon(t.Context(), v, true)
	if err != nil || ag == nil {
		t.Fatalf("openAgentDaemon with stale socket = (%v, %v), want live client", ag, err)
	}
	defer ag.Close()
	var info agent.DaemonInfoResult
	if err := ag.Call(t.Context(), "daemon_info", nil, &info); err != nil || info.PID <= 0 {
		t.Fatalf("daemon_info after stale socket recovery = (%+v, %v)", info, err)
	}
}

func TestStatsFrameTruncatesUTF8Safely(t *testing.T) {
	row := "warning: café 日本語テスト"
	for width := 2; width < len(row)+4; width++ {
		frame := statsFrame("", "", []string{row}, width, 4, false)
		if !utf8.ValidString(frame) {
			t.Fatalf("width %d produced invalid UTF-8: %q", width, frame)
		}
	}
}

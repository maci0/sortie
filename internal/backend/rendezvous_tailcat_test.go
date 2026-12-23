package backend

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tailscale/tailcat"

	"github.com/maci0/sortie/internal/ntfy"
	"github.com/maci0/sortie/internal/retry"
	"github.com/maci0/sortie/internal/session"
)

const bootTestKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="

var (
	testListener = "tcLISTENER_-" + strings.Repeat("A", 40)
	testVMAddr   = "tcVM_-" + strings.Repeat("B", 40)
)

// localListener stands in for the tailcat listener on a loopback TCP port.
type localListener struct{ net.Listener }

func (localListener) address() string          { return testListener }
func (localListener) shutdown(context.Context) {}

func listenLocal(opened func()) func(context.Context) (reportListener, error) {
	return func(ctx context.Context) (reportListener, error) {
		if opened != nil {
			opened()
		}
		ln, err := new(net.ListenConfig).Listen(ctx, "tcp", "127.0.0.1:0")
		return localListener{ln}, err
	}
}

func openLocal(t *testing.T) *TailcatRendezvous {
	t.Helper()
	// An hour between polls: only a report itself ends the wait in time.
	rv := &TailcatRendezvous{Timing: &ntfy.Client{PollEvery: time.Hour}, listen: listenLocal(nil)}
	if err := rv.open(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(rv.close)
	return rv
}

// report sends message as the VM's tailcat does and returns the answer.
func report(t *testing.T, rv *TailcatRendezvous, message string) string {
	t.Helper()
	c, err := net.Dial("tcp", rv.ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_, _ = io.WriteString(c, message)
	_ = c.(*net.TCPConn).CloseWrite()
	b, _ := io.ReadAll(c)
	return string(b)
}

func TestTailcatRendezvousReport(t *testing.T) {
	t.Parallel()
	rv := openLocal(t)
	got := make(chan string, 1)
	go func() {
		addr, err := rv.WaitAddress(t.Context(), "", time.Hour, func() error { return nil })
		if err != nil {
			t.Error(err)
		}
		got <- addr
	}()
	for _, junk := range []string{"", "\n", "tailcat=tcshort\n", testVMAddr + "\n", strings.Repeat("x", 2*maxReportBytes) + "tailcat=" + testVMAddr + "\n"} {
		if answer := report(t, rv, junk); answer != "" {
			t.Errorf("answered %q to a report without an address", answer)
		}
	}
	if answer := report(t, rv, "tailcat="+testVMAddr+"\n"); answer != "ok\n" {
		t.Errorf("answer = %q", answer)
	}
	if addr := <-got; addr != testVMAddr {
		t.Errorf("address = %q", addr)
	}
	// The bootstrap repeats a report whose answer was lost.
	if answer := report(t, rv, "tailcat="+testVMAddr+"\n"); answer != "ok\n" {
		t.Errorf("answer to a repeated report = %q", answer)
	}
}

func TestTailcatRendezvousConflict(t *testing.T) {
	t.Parallel()
	rv := openLocal(t)
	report(t, rv, "tailcat="+testVMAddr+"\n")
	if answer := report(t, rv, "tailcat="+testVMAddr+"x\n"); answer != "" {
		t.Errorf("confirmed a second address: %q", answer)
	}
	if addr, err := rv.WaitAddress(t.Context(), "", time.Hour, func() error { return nil }); addr != "" || !errors.Is(err, ntfy.ErrConflict) {
		t.Errorf("WaitAddress = %q, %v", addr, err)
	}
}

// A connection that sends nothing must not hold the launch after its address arrived.
func TestTailcatRendezvousCloseIsBounded(t *testing.T) {
	t.Parallel()
	rv := openLocal(t)
	c, err := net.Dial("tcp", rv.ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	report(t, rv, "tailcat="+testVMAddr+"\n")
	start := time.Now()
	rv.close()
	if d := time.Since(start); d > reportTimeout/2 {
		t.Errorf("close took %s", d)
	}
}

// The command runs in the VM's bootstrap directory, beside its tailcat.
func TestReportCmd(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("runs the VM's shell command")
	}
	for name, tc := range map[string]struct {
		tailcat   string
		connected bool
		want      bool
	}{
		"confirmed":                     {`echo "$*" > args; cat > sent; echo ok`, false, true},
		"no answer":                     {`cat > sent`, false, false},
		"launcher gone":                 {`exit 1`, false, false},
		"answer lost, sortie connected": {`exit 1`, true, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			cmd, err := reportCmd(testListener, "$(echo "+testVMAddr+")")
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "tailcat"), []byte("#!/bin/sh\n"+tc.tailcat+"\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			// macOS has no timeout command.
			if err := os.WriteFile(filepath.Join(dir, "timeout"), []byte("#!/bin/sh\nshift\nexec \"$@\"\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			if tc.connected {
				if err := os.WriteFile(filepath.Join(dir, filepath.Base(ConnectedFile)), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			run := exec.CommandContext(t.Context(), "/bin/sh", "-c", cmd)
			run.Dir, run.Env = dir, []string{"HOME=" + dir, "PATH=" + dir + ":/usr/bin:/bin"}
			if out, err := run.CombinedOutput(); (err == nil) != tc.want {
				t.Fatalf("succeeded = %v, want %v: %s", err == nil, tc.want, out)
			}
			if name != "confirmed" {
				return
			}
			sent, _ := os.ReadFile(filepath.Join(dir, "sent"))
			args, _ := os.ReadFile(filepath.Join(dir, "args"))
			if string(sent) != "tailcat="+testVMAddr+"\n" || string(args) != "--key=new "+testListener+" 1\n" {
				t.Errorf("sent %q with %q", sent, args)
			}
		})
	}
	for _, bad := range []string{"", "tcshort", testListener + "\n", testListener + "; id", "$(id)" + testListener} {
		if _, err := reportCmd(bad, "x"); err == nil {
			t.Errorf("accepted the listener address %q", bad)
		}
	}
}

func TestProvisionCloudOverTailcat(t *testing.T) {
	t.Parallel()
	open := true
	rv := &TailcatRendezvous{Timing: &ntfy.Client{PollEvery: time.Hour}, listen: listenLocal(nil)}
	s := &session.Session{ID: "1207-150000", Backend: "grok"}
	env := Env{PubKey: bootTestKey, Rendezvous: rv, Log: io.Discard}
	err := provisionCloud(t.Context(), fakeCloud{}, s, env, 540, func(_ context.Context, s *session.Session, prompt string) error {
		if !strings.Contains(prompt, testListener) || strings.Contains(prompt, "ntfy") {
			t.Errorf("prompt = %s", prompt)
		}
		s.Agent = "agent-1"
		open = report(t, rv, "tailcat="+testVMAddr+"\n") == "ok\n"
		return nil
	})
	if err != nil || s.Addr != testVMAddr || !open || s.Topic != "" {
		t.Errorf("session %+v, reachable before the launch %v, %v", s, open, err)
	}
	// Not a dial: a child that a parallel test forks holds the socket open until it execs.
	if err := rv.ln.Close(); !errors.Is(err, net.ErrClosed) {
		t.Error("still listening after the launch")
	}
}

func TestProvisionCloudWithoutListener(t *testing.T) {
	t.Parallel()
	launch := func(context.Context, *session.Session, string) error {
		t.Error("started an agent that cannot report")
		return nil
	}
	refused := errors.New("no relay")
	rv := &TailcatRendezvous{Timing: &ntfy.Client{}, listen: func(context.Context) (reportListener, error) { return nil, refused }}
	env := Env{PubKey: bootTestKey, Rendezvous: rv}
	s := &session.Session{ID: "1207-150000", Backend: "agy"}
	err := provisionCloud(t.Context(), fakeCloud{}, s, env, 540, launch)
	if _, ok := errors.AsType[*ProvisionNotStarted](err); !ok || !errors.Is(err, refused) || s.Topic != "" {
		t.Errorf("session %+v, %v", s, err)
	}
	// The address of an earlier launch's listener is gone with it.
	s = &session.Session{ID: "1207-150000", Backend: "agy", Agent: "agent-1", Topic: "sortie-" + strings.Repeat("0", 32)}
	if err := provisionCloud(t.Context(), fakeCloud{}, s, env, 540, launch); err == nil || !strings.Contains(err.Error(), "launch again") {
		t.Errorf("rerun: %v", err)
	}
}

// tailcat's Listen succeeds without a relay. A VM started then had nowhere to report, and the launch waited
// until it timed out.
func TestTailcatListenerNeedsRelay(t *testing.T) {
	t.Parallel()
	s := &tailcat.Server{Logf: quietLog}
	const closedPort = `{"RegionID":1,"Nodes":[{"Name":"1","RegionID":1,"HostName":"127.0.0.1","IPv4":"127.0.0.1","IPv6":"none","STUNPort":-1,"DERPPort":1}]}`
	if err := json.Unmarshal([]byte(closedPort), &s.Region); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second) // the listener must start within it
	defer cancel()
	if _, err := startListener(ctx, s); err == nil || !strings.Contains(err.Error(), "relay") {
		t.Errorf("listener that no VM can reach: %v", err)
	}
}

// tailcat ends a ping after 10 seconds. Behind a firewall that drops UDP the server joins a relay with a
// round trip of a second later than that, and every launch stopped although SSH worked.
func TestPingRelayWaitsForSlowRelay(t *testing.T) {
	t.Parallel()
	broken := errors.New("no network stack")
	for name, tc := range map[string]struct {
		joins time.Duration // when the server is on the relay
		fails error         // the ping's own failure
		want  error
		after time.Duration
	}{
		"near relay":    {joins: 4 * time.Second, after: 4 * time.Second},
		"distant relay": {joins: 14 * time.Second, after: 14 * time.Second},
		"no relay":      {joins: time.Hour, want: context.DeadlineExceeded, after: listenTimeout},
		"cannot ping":   {fails: broken, want: broken},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				ping := func(ctx context.Context) (tailcat.PingResult, error) {
					if tc.fails != nil {
						return tailcat.PingResult{}, tc.fails
					}
					ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
					defer cancel()
					return tailcat.PingResult{}, retry.Sleep(ctx, tc.joins-time.Since(start))
				}
				ctx, cancel := context.WithTimeout(t.Context(), listenTimeout)
				defer cancel()
				if err := pingRelay(ctx, ping); !errors.Is(err, tc.want) {
					t.Errorf("pingRelay = %v, want %v", err, tc.want)
				}
				if d := time.Since(start); d != tc.after {
					t.Errorf("ended after %s, want %s", d, tc.after)
				}
			})
		})
	}
}

func TestBootGateAddr(t *testing.T) {
	t.Parallel()
	one, err := bootGateAddr(bootTopicFor("00112233445566778899aabbccddeeff", "bc-1"))
	if err != nil || !tailcatAddrRe.MatchString(one) {
		t.Fatalf("gate %q, %v", one, err)
	}
	if two, _ := bootGateAddr(bootTopicFor("00112233445566778899aabbccddeeff", "bc-2")); two == one {
		t.Error("two agents share a gate")
	}
}

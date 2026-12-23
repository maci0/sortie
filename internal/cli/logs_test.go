package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/sshtest"
	"github.com/maci0/sortie/internal/vm"
)

// logs() is tail -F over streamCmd and ends only on cancel (Ctrl-C): it
// must propagate context.Canceled (Main maps it to exit 130), never nil
// (exit 0). streamCmd runs the remote command on the caller's ctx, so a
// long-running remote command and a cancellable ctx reach the cancel
// branch hermetically.

// streamCmdFixture starts an in-process SSH server and returns an app writing to out, plus a
// session on that server.
func streamCmdFixture(t *testing.T) (app *App, s *session.Session, out *bytes.Buffer) {
	t.Helper()
	vm.SetDialSleep(nil) // as in newFixture
	client, server := t.TempDir(), t.TempDir()
	t.Setenv("HOME", client)
	t.Setenv("SORTIE_SSH_KEY", "")
	t.Setenv("SSH_AUTH_SOCK", "")
	srv := sshtest.Start(t, client, server)
	s = &session.Session{ID: "1207-150000", Backend: "ssh", Transport: session.TransportSSH, Addr: srv.Addr, User: "tester"}
	out = &bytes.Buffer{}
	app = &App{Out: out, Err: &bytes.Buffer{}, Store: session.Store{Dir: t.TempDir()}}
	return app, s, out
}

// A command that finishes normally returns through streamCmd's done
// channel (not the cancel branch), its output lands on the app writers,
// and a nonzero remote exit surfaces as an error.
func TestStreamCmdRunsToCompletion(t *testing.T) {
	app, s, out := streamCmdFixture(t)
	if err := app.streamCmd(context.Background(), s, "echo hello-stream"); err != nil {
		t.Fatalf("streamCmd echo = %v", err)
	}
	if out.String() != "hello-stream\n" {
		t.Errorf("streamCmd out = %q, want %q", out.String(), "hello-stream\n")
	}
	if err := app.streamCmd(context.Background(), s, "exit 5"); err == nil || !strings.Contains(err.Error(), "5") {
		t.Errorf("streamCmd exit 5 = %v, want an error naming status 5", err)
	}
}

// Cancelling the ctx mid-stream returns promptly with context.Canceled, neither
// blocked on the remote command nor swallowed to nil (logs
// delegates to streamCmd, so this is its propagation path). The remote command
// sleeps far past the cancel, so only the ctx-close teardown ends it; `exec`
// makes the server process the sleep itself, so the test server's
// kill-on-hangup reaps it instead of orphaning a grandchild holding the output
// pipe.
func TestStreamCmdCancel(t *testing.T) {
	app, s, _ := streamCmdFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(200 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	if err := app.streamCmd(ctx, s, "exec sleep 60"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled streamCmd = %v, want context.Canceled", err)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Fatalf("cancelled streamCmd took %v; cancel must unblock promptly, not wait out the remote sleep", d)
	}
}

func TestLogSnapshot(t *testing.T) {
	app, s, out := streamCmdFixture(t)
	s.Profile = "bench"
	if err := app.Store.Save(s); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	dir := qSessionDir(s)
	if err := app.streamCmd(ctx, s, "mkdir -p "+dir+" && printf 'first\\nlast\\n' > "+dir+"/run.log"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ tail, want string }{{"1", "last\n"}, {"0", ""}, {"all", "first\nlast\n"}} {
		out.Reset()
		if err := app.dispatch(ctx, []string{"logs", "--tail", tc.tail, "--follow=false", s.ID}); err != nil || out.String() != tc.want {
			t.Fatalf("tail %s: %q, %v", tc.tail, out, err)
		}
	}
	for _, bad := range []string{"-1", "1;exit", "1.2"} {
		var usage usageError
		if err := app.dispatch(ctx, []string{"logs", "--tail", bad, s.ID}); !errors.As(err, &usage) {
			t.Errorf("tail %q: %v", bad, err)
		}
	}
}

// In `while read id; do sortie logs --follow=false $id; done < list`, logs shares the list as its stdin
// and must not read it. exec forwards it.
func TestOnlyExecReadsStdin(t *testing.T) {
	app, s, out := streamCmdFixture(t)
	s.Profile = "bench"
	if err := app.Store.Save(s); err != nil {
		t.Fatal(err)
	}
	dir := qSessionDir(s)
	if err := app.streamCmd(t.Context(), s, "mkdir -p "+dir+"/artifacts && echo log > "+dir+"/run.log"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ args, left, out string }{
		{"logs --follow=false " + s.ID, "next\n", "log\n"},
		{"top " + s.ID, "next\n", ""},
		{"artifacts ls " + s.ID, "next\n", ""},
		{"exec " + s.ID + " cat", "", "next\n"},
	} {
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.WriteString("next\n"); err != nil {
			t.Fatal(err)
		}
		w.Close()
		out.Reset()
		stdin := os.Stdin
		os.Stdin = r
		err = app.dispatch(t.Context(), strings.Fields(tc.args))
		os.Stdin = stdin
		noSort := strings.HasPrefix(tc.args, "top ") && runtime.GOOS != "linux" // top needs the Linux ps
		if err != nil && !errors.Is(err, exitCode(0)) && !noSort {
			t.Errorf("%s: %v", tc.args, err)
		}
		if tc.out != "" && out.String() != tc.out {
			t.Errorf("%s printed %q, want %q", tc.args, out, tc.out)
		}
		if left, err := io.ReadAll(r); err != nil || string(left) != tc.left {
			t.Errorf("%s left %q of its stdin (%v), want %q", tc.args, left, err, tc.left)
		}
		r.Close()
	}
}

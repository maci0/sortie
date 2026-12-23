//go:build unix

package backend

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/session"
)

func fakeProvider(t *testing.T, body string) providerBackend {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ProviderBinary("fake")), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return providerBackend{name: "fake"}
}

const providerAnswer = `echo '{"handle":"h1","addr":"192.0.2.1"}'` + "\n"

// However much a provider writes to stderr, it runs to its end and its last line names the error.
func TestProviderNoisyStderr(t *testing.T) {
	flood := "head -c 700000 /dev/zero | tr '\\0' x >&2; echo >&2; yes progress | head -n 60000 >&2\n"
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	s := &session.Session{ID: "1207-150000"}
	if err := fakeProvider(t, flood+providerAnswer).Provision(ctx, s, Env{}); err != nil || s.Agent != "h1" || s.Addr == "" {
		t.Fatalf("provision = %v, session %+v", err, s)
	}
	done := filepath.Join(t.TempDir(), "done")
	if err := fakeProvider(t, flood+"touch "+done+"\n").Release(ctx, s); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(done); err != nil {
		t.Error("release was killed before it finished")
	}
	err := fakeProvider(t, flood+"echo quota exhausted >&2; exit 1\n").Provision(ctx, &session.Session{ID: "1207-150001"}, Env{})
	if err == nil || !strings.Contains(err.Error(), "quota exhausted") {
		t.Errorf("err = %v, want the last stderr line", err)
	}
}

// Programs on Windows end their lines with CR LF.
func TestProviderStderrCRLF(t *testing.T) {
	var log strings.Builder
	err := fakeProvider(t, `printf 'ordering\r\n\r\nquota exhausted\r\n' >&2; exit 1`+"\n").
		Provision(t.Context(), &session.Session{ID: "1207-150000"}, Env{Log: &log})
	if err == nil || !strings.Contains(err.Error(), "quota exhausted (exit status 1)") {
		t.Errorf("err = %q, want the last stderr line", err)
	}
	if want := "==> fake: ordering\n==> fake: quota exhausted\n"; log.String() != want {
		t.Errorf("log = %q, want %q", log.String(), want)
	}
}

// A VM or tunnel left running keeps the pipes open after the provider exits.
func TestProviderBackgroundChild(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	s := &session.Session{ID: "1207-150000"}
	pid := filepath.Join(t.TempDir(), "pid")
	err := fakeProvider(t, "sleep 60 & echo $! > "+pid+"\n"+providerAnswer).Provision(ctx, s, Env{})
	if err != nil || s.Agent != "h1" {
		t.Fatalf("provision = %v, agent %q", err, s.Agent)
	}
	b, err := os.ReadFile(pid)
	if err != nil {
		t.Fatal(err)
	}
	child, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(child, syscall.SIGKILL); err != nil {
		t.Errorf("the background child did not survive: %v", err)
	}
}

// Failures before anything could start leave nothing to reconcile.
func TestProvisionNotStartedBeforeLaunch(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	s := &session.Session{ID: "1207-150000", Dir: "/r"}
	for name, err := range map[string]error{
		"provider": providerBackend{name: "fake"}.Provision(t.Context(), s, Env{}),
		"agy":      agy{}.launch(t.Context(), s, "prompt"),
	} {
		if _, ok := errors.AsType[*ProvisionNotStarted](err); !ok || s.Agent != "" {
			t.Errorf("%s: %v, agent %q", name, err, s.Agent)
		}
	}
}

func TestTrustLockWaitStopsOnCancel(t *testing.T) {
	target := filepath.Join(t.TempDir(), "x")
	held, err := acquireTrustLock(t.Context(), target)
	if err != nil {
		t.Fatal(err)
	}
	defer held.release()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := acquireTrustLock(ctx, target); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

// A provider that breaks the protocol may still name its machine. Without the handle rollback
// releases nothing and the machine runs on.
func TestProviderHandleSurvivesProtocolError(t *testing.T) {
	for name, body := range map[string]string{
		"stray line before":  "echo creating machine\n" + providerAnswer,
		"mistyped field":     `echo '{"handle":"h1","addr":42}'` + "\n",
		"bad address before": `echo '{"addr":"user@192.0.2.1"}'` + "\n" + providerAnswer,
	} {
		t.Run(name, func(t *testing.T) {
			s := &session.Session{ID: "1207-150000"}
			persisted := ""
			err := fakeProvider(t, body).Provision(t.Context(), s, Env{Persist: func(s *session.Session) error {
				persisted = s.Agent
				return nil
			}})
			if err == nil || s.Addr != "" {
				t.Errorf("provision = %v, address %q; want the protocol error", err, s.Addr)
			}
			if s.Agent != "h1" || persisted != "h1" {
				t.Errorf("agent %q, persisted %q; want h1", s.Agent, persisted)
			}
		})
	}
}

// Cancelling kills the child, whose own error is only "signal: killed". The context's error must
// come with it: it maps Ctrl-C to exit 130 and names a timeout.
func TestCancelledCommandsReportTheContext(t *testing.T) {
	for name, run := range map[string]func(context.Context, providerBackend) error{
		"provision": func(ctx context.Context, b providerBackend) error {
			return b.Provision(ctx, &session.Session{ID: "1207-150000"}, Env{})
		},
		"status": func(ctx context.Context, b providerBackend) error {
			_, err := b.StatusErr(ctx, &session.Session{Agent: "h1"})
			return err
		},
		"release": func(ctx context.Context, b providerBackend) error {
			return b.Release(ctx, &session.Session{Agent: "h1"})
		},
		"tmux": func(ctx context.Context, _ providerBackend) error {
			return tmux(ctx, &session.Session{}, "has-session")
		},
		"agy launch": func(ctx context.Context, _ providerBackend) error {
			return agy{}.launch(ctx, &session.Session{ID: "1207-150000", Dir: t.TempDir()}, "prompt")
		},
	} {
		t.Run(name, func(t *testing.T) {
			started := filepath.Join(t.TempDir(), "started")
			body := "touch " + started + "\nsleep 30\n"
			b := fakeProvider(t, body)
			dir := t.TempDir()
			for _, bin := range []string{"tmux", "agy"} {
				if err := os.WriteFile(filepath.Join(dir, bin), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Setenv("HOME", t.TempDir())
			t.Setenv("XDG_CACHE_HOME", t.TempDir())
			writeHomeFile(t, ".gemini/antigravity-cli/settings.json", "{}")
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			go func() {
				for ctx.Err() == nil {
					if _, err := os.Stat(started); err == nil {
						cancel()
					}
					time.Sleep(5 * time.Millisecond)
				}
			}()
			if err := run(ctx, b); !errors.Is(err, context.Canceled) {
				t.Errorf("err = %v; want context.Canceled", err)
			}
		})
	}
}

// rm and the TTL monitor call Release without a deadline. A provider that never answers must not
// hold them, and the session's operation lock, forever.
func TestProviderReleaseIsBounded(t *testing.T) {
	old := providerReleaseLimit
	providerReleaseLimit = 200 * time.Millisecond
	t.Cleanup(func() { providerReleaseLimit = old })
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	err := fakeProvider(t, "sleep 30\n").Release(ctx, &session.Session{Agent: "h1"})
	if !errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
		t.Errorf("release = %v, caller context %v; want its own deadline", err, ctx.Err())
	}
}

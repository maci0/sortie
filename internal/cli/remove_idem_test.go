package cli

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maci0/sortie/internal/session"
)

// A previous rm wiped the machine and saved the log, then died before
// forgetting the session (crash or Ctrl-C). A rerun succeeds (the gone session
// dir is the wiped state) without truncating the saved log, now the only copy,
// with an empty save.
func TestRemoveRerunAfterWipe(t *testing.T) {
	f := newFixture(t)
	// First rm drains the log, checks work, wipes; the pull lets it proceed.
	if err := f.run("pull", f.s.ID); err != nil {
		t.Fatalf("pull: %v", err)
	}
	if err := f.run("rm", f.s.ID); err != nil {
		t.Fatalf("first rm: %v", err)
	}
	// Crash window: machine wiped and log saved, session file survived.
	if err := f.app.Store.Save(f.s); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(f.app.Store.Dir, "logs", f.s.ID+".log")
	if b, _ := os.ReadFile(logPath); string(b) != "review log\n" {
		t.Fatalf("log after first rm = %q, want saved log", b)
	}
	if err := f.run("rm", f.s.ID); err != nil {
		t.Fatalf("second rm (rerun after wipe): %v", err)
	}
	if f.app.Store.Exists(f.s.ID) {
		t.Error("second rm kept the session; rerun must converge to removed")
	}
	if b, _ := os.ReadFile(logPath); !strings.Contains(string(b), "review log") {
		t.Errorf("rerun truncated the only saved log: %q", b)
	}
	// Third rm: no session anywhere; the log is neither resurrected nor destroyed.
	_ = f.run("rm", f.s.ID)
	if b, _ := os.ReadFile(logPath); !strings.Contains(string(b), "review log") {
		t.Errorf("third rm damaged the saved log: %q", b)
	}
}

// Ctrl-C says nothing about the machine: rm --force must not take it for an unreachable one and forget
// the session, whose log, work and secrets are still there.
func TestInterruptedForceRemoveKeepsSession(t *testing.T) {
	for _, name := range []string{"before the probe", "during the probe", "shell session, never probed"} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			switch name {
			case "before the probe":
				cancel()
			case "shell session, never probed":
				cancel()
				f.s = &session.Session{ID: f.s.ID, Backend: "ssh", Transport: f.s.Transport, Addr: f.s.Addr, User: f.s.User, Profile: "shell"}
				if err := f.app.Store.Save(f.s); err != nil {
					t.Fatal(err)
				}
			default:
				l, err := net.Listen("tcp", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				defer l.Close()
				go func() {
					if c, err := l.Accept(); err == nil {
						defer c.Close()
						cancel()
						<-t.Context().Done()
					}
				}()
				f.s.Addr = l.Addr().String()
				if err := f.app.Store.Save(f.s); err != nil {
					t.Fatal(err)
				}
			}
			if err := f.app.dispatch(ctx, []string{"rm", "--force", f.s.ID}); !errors.Is(err, context.Canceled) {
				t.Errorf("rm = %v, want the interrupt", err)
			}
			if !f.app.Store.Exists(f.s.ID) {
				t.Error("an interrupted rm --force forgot the session")
			}
			if _, err := os.Stat(filepath.Join(f.app.Store.Dir, "logs", f.s.ID+".dropped")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("an interrupt was recorded as dropped work: %v", err)
			}
		})
	}
}

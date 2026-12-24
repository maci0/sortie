package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/retry"
	"github.com/maci0/sortie/internal/vm"
)

// A rerun whose machine log is now empty (session dir partly wiped, or run.log
// truncated) must not erase the only saved log, and plain rm refuses.
func TestRemoveDoesNotTruncateSavedLogOnEmptyMachineLog(t *testing.T) {
	f := newFixture(t)
	if err := f.run("pull", f.s.ID); err != nil {
		t.Fatalf("pull: %v", err)
	}
	if err := f.run("rm", f.s.ID); err != nil {
		t.Fatalf("first rm: %v", err)
	}
	// Session dir present but its log empty; session file survived.
	if err := f.app.Store.Save(f.s); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(f.remoteD, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.remoteD, "run.log"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(f.app.Store.Dir, "logs", f.s.ID+".log")
	if err := f.run("rm", f.s.ID); err == nil {
		t.Fatalf("plain rm with empty machine log = nil, want refusal keeping the saved log")
	}
	if b, _ := os.ReadFile(logPath); string(b) != "review log\n" {
		t.Fatalf("saved log erased by empty-rerun rm: %q", b)
	}
	if !f.app.Store.Exists(f.s.ID) {
		t.Fatal("refused rm forgot the session")
	}
}

// rm --force on an unreachable ssh server forgets the session unchecked;
// durable evidence of that destruction outlives the session file.
func TestRemoveForceUnreachableRecordsEvidence(t *testing.T) {
	f := newFixture(t)
	oldDial := vm.DialRetry
	vm.DialRetry = retry.Policy{Attempts: 1, Base: time.Millisecond, Max: time.Millisecond}
	defer func() { vm.DialRetry = oldDial }()
	f.s.Addr = "127.0.0.1:1"
	if err := f.app.Store.Save(f.s); err != nil {
		t.Fatal(err)
	}
	if err := f.run("rm", "--force", f.s.ID); err != nil {
		t.Fatalf("rm --force unreachable: %v", err)
	}
	if f.app.Store.Exists(f.s.ID) {
		t.Error("rm --force kept the session")
	}
	if b := f.droppedEvidence(t); !strings.Contains(b, "unreachable") {
		t.Errorf("evidence = %q, want an unreachable note", b)
	}
	fi, err := os.Stat(filepath.Join(f.app.Store.Dir, "logs"))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o700 {
		t.Errorf("logs dir mode = %o, want 700 (evidence must not sit in a wider dir)", fi.Mode().Perm())
	}
}

// When the unpushed-work check fails (checkout not a repo), rm --force wipes
// and records durable evidence.
func TestRemoveForceUncheckedRecordsEvidence(t *testing.T) {
	f := newFixture(t)
	repo := filepath.Join(f.remoteD, "repo")
	if err := os.RemoveAll(repo); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(repo, []byte("not a repo\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := f.run("rm", "--force", f.s.ID); err != nil {
		t.Fatalf("rm --force unchecked: %v", err)
	}
	if b := f.droppedEvidence(t); !strings.Contains(b, "unchecked") {
		t.Errorf("evidence = %q, want an unchecked note", b)
	}
	if _, err := os.Stat(f.remoteD); err == nil {
		t.Error("rm --force left the session directory on the server")
	}
}

// rm --force on an unreachable cloud session archives the agent without
// inspecting the checkout; durable evidence outlives the session file, as for
// ssh.
func TestRemoveForceUnreachableCloudRecordsEvidence(t *testing.T) {
	f := newFixture(t)
	f.s.Backend = "grok"
	f.s.Workdir = "/workspace"
	f.s.Transport = "tailcat"
	f.s.Agent = ""
	f.s.Addr = "tc12345678901234567890"
	if err := f.app.Store.Save(f.s); err != nil {
		t.Fatal(err)
	}
	if err := f.run("rm", f.s.ID); err == nil || !strings.Contains(err.Error(), "cannot be inspected") || !f.app.Store.Exists(f.s.ID) {
		t.Fatalf("plain rm on an unreachable VM = %v; want refusal and a saved session", err)
	}
	if err := f.run("rm", "--force", f.s.ID); err != nil {
		t.Fatalf("rm --force unreachable cloud: %v", err)
	}
	if f.app.Store.Exists(f.s.ID) {
		t.Error("rm --force kept the session")
	}
	if b := f.droppedEvidence(t); !strings.Contains(b, "unreachable") {
		t.Errorf("evidence = %q, want an unreachable note", b)
	}
}

func TestRemoveKeepsSessionWhenMachineLogCannotBeRead(t *testing.T) {
	f := newFixture(t)
	logPath := filepath.Join(f.remoteD, "run.log")
	if err := os.Remove(logPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(logPath, 0o700); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir() // the macOS tail exits 0 here
	if err := os.WriteFile(filepath.Join(bin, "tail"), []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := f.run("rm", f.s.ID); err == nil || !strings.Contains(err.Error(), "log transfer failed") {
		t.Fatalf("rm with unreadable log = %v", err)
	}
	if !f.app.Store.Exists(f.s.ID) {
		t.Fatal("rm forgot the session after log transfer failed")
	}
	if _, err := os.Stat(logPath); err != nil {
		t.Fatalf("rm wiped remote data after log transfer failed: %v", err)
	}
}

// Plain rm does not release a cloud VM whose checkout it could not inspect
// (dial failed or no address recorded); only --force drops it unchecked.
func TestRemoveUnreachableCloudRefuses(t *testing.T) {
	for _, tc := range []struct{ name, agent, addr string }{
		{"dial fails", "", "tc12345678901234567890"},
		{"no address", "agent-1", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.s.Backend = "grok"
			f.s.Workdir = "/workspace"
			f.s.Transport = "tailcat"
			f.s.Agent = tc.agent
			f.s.Addr = tc.addr
			if err := f.app.Store.Save(f.s); err != nil {
				t.Fatal(err)
			}
			if err := f.run("rm", f.s.ID); err == nil || !strings.Contains(err.Error(), "--force") {
				t.Errorf("plain rm = %v, want a refusal naming --force", err)
			}
			if !f.app.Store.Exists(f.s.ID) {
				t.Error("refused rm forgot the session")
			}
		})
	}
}

// recover must not name a saved log when the machine had none to save.
func TestRecoverWithoutMachineLog(t *testing.T) {
	f := newFixture(t)
	if err := os.Remove(filepath.Join(f.remoteD, "run.log")); err != nil {
		t.Fatal(err)
	}
	if err := f.run("recover", f.s.ID); err == nil || !strings.Contains(err.Error(), "no run log") || f.out.Len() != 0 {
		t.Errorf("recover = %v, output %q, want an error", err, f.out)
	}
}

// A log over the cap must not keep the session: rm saves its end, where the result is, and says so.
func TestRemoveSavesEndOfOversizedLog(t *testing.T) {
	old := maxLogBytes
	maxLogBytes = 16
	defer func() { maxLogBytes = old }()
	for _, args := range [][]string{{"rm"}, {"rm", "--force"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			f := newFixture(t)
			if err := f.run("pull", f.s.ID); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(f.remoteD, "run.log"), []byte("started\n"+strings.Repeat("step\n", 20)+"all tests passed"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := f.run(append(args, f.s.ID)...); err != nil {
				t.Fatalf("%v with an oversized log: %v", args, err)
			}
			if b, err := os.ReadFile(filepath.Join(f.app.Store.Dir, "logs", f.s.ID+".log")); err != nil || string(b) != "all tests passed" {
				t.Errorf("saved log = %q, %v; want its last 16 bytes", b, err)
			}
			if !strings.Contains(f.err.String(), "only its last") {
				t.Errorf("stderr %q does not say that the log was cut", f.err)
			}
		})
	}
}

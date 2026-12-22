package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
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

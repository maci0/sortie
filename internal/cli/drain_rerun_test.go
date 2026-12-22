package cli

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/maci0/sortie/internal/vm"
)

// A previous rm saved the log, then died before wiping, so the saved copy may
// be the only one. A rerun must not truncate it before the new remote read
// succeeds: a failed second save refuses (non-force) and leaves the copy
// intact.
func TestDrainRerunKeepsLogOnFailedSave(t *testing.T) {
	f := newFixture(t)
	logDir := filepath.Join(f.app.Store.Dir, "logs")
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(logDir, f.s.ID+".log")
	if err := os.WriteFile(logPath, []byte("only copy\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A cancelled context fails drain's remote log read at once, like a
	// dead VM.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	v, err := vm.Dial(context.Background(), connOf(f.s))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.app.drain(ctx, v, f.s, false, false); err == nil {
		t.Fatal("drain with cancelled ctx succeeded; want refusal before wipe")
	}
	// Close before dispatching rm: v's keepalive goroutine reads
	// vm.DialSleep each tick and dispatch rewrites it (Close joins
	// keepalive via kaDone).
	v.Close()
	if b, err := os.ReadFile(logPath); err != nil || string(b) != "only copy\n" {
		t.Fatalf("failed rerun destroyed saved log: %q, %v", b, err)
	}
	if _, err := os.Stat(f.remoteD); err != nil {
		t.Fatalf("refused drain wiped the machine: %v", err)
	}
	// A successful rerun saves and proceeds to the work check/wipe.
	if err := f.run("pull", f.s.ID); err != nil {
		t.Fatalf("pull: %v", err)
	}
	if err := f.run("rm", f.s.ID); err != nil {
		t.Fatalf("rm: %v", err)
	}
	if b, _ := os.ReadFile(logPath); string(b) != "review log\n" {
		t.Errorf("successful rm log = %q, want machine log", b)
	}
}

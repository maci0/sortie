package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// --force may drop machine-only commits, but durable evidence of what was
// destroyed outlives the session file, and the wipe happens.
func TestRemoveForceRecordsDroppedWork(t *testing.T) {
	f := newFixture(t)
	if err := f.run("rm", "--force", f.s.ID); err != nil {
		t.Fatalf("rm --force: %v\n%s%s", err, f.out, f.err)
	}
	if f.app.Store.Exists(f.s.ID) {
		t.Error("rm --force kept the session")
	}
	if _, err := os.Stat(f.remoteD); err == nil {
		t.Error("rm --force left the session directory on the server")
	}
	if b := f.droppedEvidence(t); !strings.Contains(b, "made on the machine") {
		t.Errorf("dropped evidence = %q, want the machine commit subject", b)
	}
	if !strings.Contains(f.err.String(), "dropping work") {
		t.Errorf("rm --force was silent about dropped work: %q", f.err)
	}
	// A plain rm after pull drops nothing and writes no evidence file.
	f2 := newFixture(t)
	if err := f2.run("pull", f2.s.ID); err != nil {
		t.Fatalf("pull: %v", err)
	}
	if err := f2.run("rm", f2.s.ID); err != nil {
		t.Fatalf("rm after pull: %v", err)
	}
	if _, err := os.Stat(filepath.Join(f2.app.Store.Dir, "logs", f2.s.ID+".dropped")); err == nil {
		t.Error("rm without dropped work wrote a .dropped file")
	}
}

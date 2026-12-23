package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maci0/sortie/internal/session"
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

// A wipe that failed halfway leaves a machine the retry cannot check, so the first list of SHAs is
// the only record of the work it destroyed.
func TestRetriedForceRemoveKeepsDroppedSHAs(t *testing.T) {
	f := newFixture(t)
	sha := git(t, filepath.Join(f.remoteD, "repo"), "rev-parse", "HEAD")
	bin := t.TempDir()
	for name, body := range map[string]string{"rm": "[ \"$1\" = -rf ] || exec /bin/rm \"$@\"\n/bin/rm -rf \"$HOME\"/.sortie/*/repo\n", "sudo": ""} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body+"exit 1\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	path := os.Getenv("PATH")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+path)
	if err := f.run("rm", "--force", f.s.ID); err == nil || !strings.Contains(f.droppedEvidence(t), sha) {
		t.Fatalf("rm --force = %v, want a failed wipe after recording %s", err, sha)
	}
	t.Setenv("PATH", path)
	for range 2 {
		if err := f.run("rm", "--force", f.s.ID); err != nil && !errors.As(err, new(session.NotFoundError)) {
			t.Fatal(err)
		}
	}
	if got := f.droppedEvidence(t); !strings.Contains(got, sha) || strings.Count(got, "unchecked: ") != 1 {
		t.Errorf("evidence after the retry = %q, want %s and one unchecked note", got, sha)
	}
}

package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// When docker cannot list the session's container, plain rm refuses with
// nothing removed, and rm --force removes the session anyway.
func TestRemoveImageSessionWithDockerDown(t *testing.T) {
	f := newFixture(t)
	f.s.Profile = "k0s"
	f.s.Image = "ghcr.io/o/img:1"
	f.s.Workdir = ""
	if err := f.app.Store.Save(f.s); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	for _, name := range []string{"docker", "sudo"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := f.run("rm", f.s.ID); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("plain rm with docker down = %v, want a refusal naming --force", err)
	}
	if !f.app.Store.Exists(f.s.ID) {
		t.Fatal("refused rm forgot the session")
	}
	if _, err := os.Stat(f.remoteD); err != nil {
		t.Fatalf("refused rm wiped the machine dir: %v", err)
	}
	if err := f.run("rm", "--force", f.s.ID); err != nil {
		t.Fatalf("rm --force with docker down = %v", err)
	}
	if f.app.Store.Exists(f.s.ID) {
		t.Error("rm --force kept the session")
	}
	if _, err := os.Stat(f.remoteD); err == nil {
		t.Error("rm --force left the machine dir")
	}
}

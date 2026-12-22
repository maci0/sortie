package cli

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// TestSyncFetchedRefs checks pull durability per docs/recovery.md:
// after a fetch, syncFetchedRefs syncs the pack and ref files git wrote (a
// missing pack dir or ref namespace is skipped, not an error), so a power
// loss cannot roll back an acked pull after rm wiped the machine copy.
// fsync is unobservable without a crash, so this pins the walk: no error
// on an empty .git (the missing-path skip) or a populated one.
func TestSyncFetchedRefs(t *testing.T) {
	empty := t.TempDir()
	if err := syncFetchedRefs(empty, "refs/remotes/sortie-1"); err != nil {
		t.Errorf("syncFetchedRefs(empty gitdir) = %v, want nil (missing paths skip)", err)
	}
	// Populated by a real pull fixture.
	f := newFixture(t)
	gitDir := filepath.Join(f.local, ".git")
	ns := "refs/remotes/sortie-" + f.s.ID
	if err := f.run("pull", f.s.ID); err != nil {
		t.Fatalf("pull: %v", err)
	}
	if _, err := os.Stat(filepath.Join(gitDir, filepath.FromSlash(ns), "main")); err != nil {
		t.Fatalf("pulled ref file missing (walk would skip it): %v", err)
	}
	if err := syncFetchedRefs(gitDir, ns); err != nil {
		t.Errorf("syncFetchedRefs(populated) = %v, want nil", err)
	}
	if err := syncFetchedRefs(filepath.Join(t.TempDir(), "nope"), ns); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Errorf("syncFetchedRefs(nonexistent gitdir) = %v, want nil-or-NotExist skip", err)
	}
}

// The walk includes loose objects under objects/??/ and every ref dir between
// gitDir and the fetched namespace, so a first pull (creating
// refs/remotes/sortie-ID/) cannot ack a namespace whose parent entry was never
// synced. syncFetchedRefs must succeed over a planted loose object and
// intermediate dirs (fsync is unobservable without a crash).
func TestSyncFetchedRefsLooseAndAncestors(t *testing.T) {
	gitDir := t.TempDir()
	looseDir := filepath.Join(gitDir, "objects", "ab")
	if err := os.MkdirAll(looseDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(looseDir, "cdef0123456789"), []byte("loose object"), 0o444); err != nil {
		t.Fatal(err)
	}
	ns := "refs/remotes/sortie-1"
	refDir := filepath.Join(gitDir, filepath.FromSlash(ns))
	if err := os.MkdirAll(refDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(refDir, "main"), []byte("0123456789abcdef0123456789abcdef01234567\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := syncFetchedRefs(gitDir, ns); err != nil {
		t.Errorf("syncFetchedRefs(loose+ancestors) = %v, want nil", err)
	}
}

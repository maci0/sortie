package textbound

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestWriteFileAtomicReplaceAndOptions(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested")
	target := filepath.Join(dir, "state.json")
	if err := WriteFileAtomic(target, []byte("first"), AtomicWriteOptions{
		Pattern: ".state-*",
		Perm:    0o600,
		DirPerm: 0o700,
		SyncDir: true,
	}); err != nil {
		t.Fatalf("initial write: %v", err)
	}
	got, err := os.ReadFile(target)
	if err != nil || string(got) != "first" {
		t.Fatalf("ReadFile = %q, %v; want first", got, err)
	}
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(target)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Errorf("file perm = %o, want 0600", fi.Mode().Perm())
		}
	}
	// Replace existing file.
	if err := WriteFileAtomic(target, []byte("second"), AtomicWriteOptions{SkipSyncFile: true}); err != nil {
		t.Fatalf("replace write: %v", err)
	}
	got, err = os.ReadFile(target)
	if err != nil || string(got) != "second" {
		t.Fatalf("ReadFile after replace = %q, %v; want second", got, err)
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(ents) != 1 || ents[0].Name() != "state.json" {
		t.Fatalf("leftover entries in %s: %v", dir, ents)
	}
}

func TestWriteFileAtomicExclusiveNoClobber(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "claim.json")
	if err := WriteFileAtomic(target, []byte("owner"), AtomicWriteOptions{
		Perm:      0o600,
		SyncDir:   true,
		Exclusive: true,
	}); err != nil {
		t.Fatalf("first exclusive write: %v", err)
	}
	err := WriteFileAtomic(target, []byte("intruder"), AtomicWriteOptions{
		Exclusive: true,
	})
	if !errors.Is(err, os.ErrExist) {
		t.Fatalf("second exclusive write err = %v, want os.ErrExist", err)
	}
	got, err := os.ReadFile(target)
	if err != nil || string(got) != "owner" {
		t.Fatalf("target content = %q, %v; want owner", got, err)
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(ents) != 1 || ents[0].Name() != "claim.json" {
		t.Fatalf("leftover temp after exclusive collision: %v", ents)
	}
}

func TestWriteFileAtomicMissingParentWithoutDirPerm(t *testing.T) {
	target := filepath.Join(t.TempDir(), "missing", "file")
	if err := WriteFileAtomic(target, []byte("x"), AtomicWriteOptions{}); err == nil {
		t.Fatal("expected error for missing parent without DirPerm")
	}
}

func TestWriteFileAtomicTargetIsDirCleansTemp(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "occupied")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := WriteFileAtomic(target, []byte("x"), AtomicWriteOptions{}); err == nil {
		t.Fatal("expected error when target is a directory")
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(ents) != 1 || ents[0].Name() != "occupied" {
		t.Fatalf("leftover temp after failed rename: %v", ents)
	}
}

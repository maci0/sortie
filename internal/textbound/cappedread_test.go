package textbound

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// A read over the cap returns limit+1 bytes and ErrFileTooLarge without
// buffering the whole file; at-cap reads return all bytes; missing files
// return ErrNotExist.
func TestReadCappedFileBoundsReads(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(p, []byte("12345"), 0o600); err != nil {
		t.Fatal(err)
	}
	b, err := ReadCappedFile(p, 4)
	if !errors.Is(err, ErrFileTooLarge) || len(b) != 5 {
		t.Fatalf("oversized: b=%q err=%v, want ErrFileTooLarge with 5 bytes", b, err)
	}
	b, err = ReadCappedFile(p, 5)
	if err != nil || string(b) != "12345" {
		t.Fatalf("at-cap: b=%q err=%v", b, err)
	}
	if _, err := ReadCappedFile(p, -1); err == nil {
		t.Fatal("negative limit: want error")
	}
	if _, err := ReadCappedFile(filepath.Join(t.TempDir(), "absent"), 5); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("absent: err=%v, want ErrNotExist", err)
	}
}

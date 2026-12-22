//go:build unix

package cli

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Two concurrent updates of one binary must not interleave: the second would link dst after the
// first replaced it, leaving .prev holding the new release instead of the old one. replaceFileAt
// waits for the install dir's lock.
func TestReplaceFileWaitsForInstallDirLock(t *testing.T) {
	dir := t.TempDir()
	dst, src := filepath.Join(dir, "sortie"), filepath.Join(t.TempDir(), "new")
	if err := os.WriteFile(dst, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src, []byte("new"), 0o755); err != nil {
		t.Fatal(err)
	}
	unlock, err := lockInstallDir(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := replaceFileAt(t.Context(), src, dst, time.Time{})
		done <- err
	}()
	select {
	case err := <-done:
		unlock()
		t.Fatalf("replaceFileAt finished (%v) while another update held the install dir", err)
	case <-time.After(200 * time.Millisecond):
	}
	unlock()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("replaceFileAt still waiting after the lock was released")
	}
	if b, _ := os.ReadFile(dst + ".prev"); string(b) != "old" {
		t.Errorf(".prev = %q; want the replaced binary", b)
	}
}

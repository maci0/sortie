package cli

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCopyUploadKeepsModTime(t *testing.T) {
	requireSyncTools(t)
	a, s, _ := streamCmdFixture(t)
	if err := a.Store.SaveNew(s); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "source"), filepath.Join(dir, "upload")
	if err := os.Mkdir(src, 0700); err != nil {
		t.Fatal(err)
	}
	copyTestWrite(t, filepath.Join(src, "file"), "contents", 0600)
	want := time.Date(2020, 2, 3, 4, 5, 6, 0, time.UTC)
	for _, p := range []string{filepath.Join(src, "file"), src} {
		if err := os.Chtimes(p, want, want); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.dispatch(t.Context(), []string{"cp", "-r", src, s.ID + ":" + dst}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{dst, filepath.Join(dst, "file")} {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if !info.ModTime().Equal(want) {
			t.Errorf("%s modified %s, want %s", filepath.Base(p), info.ModTime().UTC(), want)
		}
	}
}

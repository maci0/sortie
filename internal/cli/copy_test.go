package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/remote"
	"github.com/maci0/sortie/internal/textbound"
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

func TestCopyReportsRemoteError(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires POSIX remote tools")
	}
	a, s, _ := streamCmdFixture(t)
	if err := a.Store.SaveNew(s); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "source")
	copyTestWrite(t, src, "contents", 0600)
	link := filepath.Join(dir, "link")
	if err := os.Symlink(src, link); err != nil {
		t.Fatal(err)
	}
	absent, download := filepath.Join(dir, "absent-file"), filepath.Join(dir, "download")
	missing, used := absent+": no such file on the machine", src+" already exists on the machine; the destination must be new"
	for _, tc := range []struct{ source, dest, want string }{
		{s.ID + ":" + absent, download, missing},
		{s.ID + ":" + filepath.Join(absent, "below"), download, filepath.Join(absent, "below") + ": no such file on the machine"},
		{src, s.ID + ":" + src, used},
		{src, s.ID + ":" + link, link + " already exists on the machine; the destination must be new"},
		{src, s.ID + ":" + filepath.Join(src, "below-a-file"), src},
		{absent, s.ID + ":" + download, textbound.DisplayPath(absent) + ": no such file"},
		{dir, s.ID + ":" + download, "use cp -r for a directory (see sortie cp --help)"},
		{link, s.ID + ":" + download, textbound.DisplayPath(link) + ": only regular files and directories can be copied"},
		{s.ID + ":" + src, src, textbound.DisplayPath(src) + " already exists; the destination must be new"},
	} {
		err := a.dispatch(t.Context(), []string{"cp", tc.source, tc.dest})
		if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "Process exited") {
			t.Errorf("cp %s %s: %v, want %q", tc.source, tc.dest, err, tc.want)
		}
	}
	for _, tc := range []struct{ source, dest, want string }{
		{s.ID + ":" + absent, download, missing},
		{s.ID + ":" + dir, download, dir + " is not a regular file on the machine"},
		{absent, s.ID + ":" + download, textbound.DisplayPath(absent) + ": no such file"},
	} {
		if err := a.dispatch(t.Context(), []string{"cp", "--resume", tc.source, tc.dest}); err == nil || err.Error() != tc.want {
			t.Errorf("cp --resume %s %s: %v, want %q", tc.source, tc.dest, err, tc.want)
		}
	}
}

// macOS tar puts a file's extended attributes in a "._" member before it, unless COPYFILE_DISABLE is set.
func TestCopyDownloadFromMacOSOmitsMetadata(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires POSIX remote tools")
	}
	a, s, _ := streamCmdFixture(t)
	if err := a.Store.SaveNew(s); err != nil {
		t.Fatal(err)
	}
	dir, bin := t.TempDir(), t.TempDir()
	tarTool := remote.Quote(copyTestTool(t, "tar"))
	copyTestWrite(t, filepath.Join(bin, "tar"), `#!/bin/sh
case $1 in --hard-dereference) exit 1 ;; esac
test -n "$COPYFILE_DISABLE" || touch "$4/._$6"
cd "$4" && if test -e "._$6"; then exec `+tarTool+` -cf - "._$6" "$6"; else exec `+tarTool+` -cf - "$6"; fi
`, 0700)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	copyTestWrite(t, filepath.Join(dir, "source"), "contents", 0600)
	dst := filepath.Join(dir, "download")
	if err := a.dispatch(t.Context(), []string{"cp", s.ID + ":" + filepath.Join(dir, "source"), dst}); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(dst); err != nil || string(got) != "contents" {
		t.Fatalf("download = %q, %v", got, err)
	}
}

func TestJoinStderr(t *testing.T) {
	const denied = "tar: /root: Cannot open: Permission denied"
	for in, want := range map[string]string{
		denied + "\ntar: Error is not recoverable: exiting now\n":                         denied,
		"tar: a: x\n\ntar: b: y\ntar: Exiting with failure status due to previous errors": "tar: a: x; tar: b: y",
		"": "",
	} {
		if got := joinStderr(in); got != want {
			t.Errorf("joinStderr(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestErrorHeadDropsExcess(t *testing.T) {
	var w errorHead
	chunk := bytes.Repeat([]byte("w"), textbound.ErrorSnippetBytes-1)
	for range 3 {
		if n, err := w.Write(chunk); n != len(chunk) || err != nil {
			t.Fatalf("write = %d, %v", n, err)
		}
	}
	if w.buf.Len() != textbound.ErrorSnippetBytes {
		t.Fatalf("kept %d bytes", w.buf.Len())
	}
}

// compose down compares a tree with the receipt of its download.
func TestCollectionKeyIgnoresModTimes(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "result")
	copyTestWrite(t, file, "contents", 0600)
	key := func() string {
		t.Helper()
		sum, err := collectionKey(t.Context(), []transfer{{local: dir, remote: "~/output"}})
		if err != nil {
			t.Fatal(err)
		}
		return sum
	}
	want, touched := key(), time.Date(2020, 2, 3, 4, 5, 6, 0, time.UTC)
	for _, p := range []string{file, dir} {
		if err := os.Chtimes(p, touched, touched); err != nil {
			t.Fatal(err)
		}
		if key() != want {
			t.Errorf("a new modification time of %s changed the receipt", filepath.Base(p))
		}
	}
}

func TestClaimCopyNeverReplacesAFile(t *testing.T) {
	dir := t.TempDir()
	staged, local := filepath.Join(dir, "staged"), filepath.Join(dir, "local")
	copyTestWrite(t, staged, "copy", 0600)
	copyTestWrite(t, local, "existing", 0600)
	if err := claimCopy(staged, local); !errors.Is(err, os.ErrExist) {
		t.Fatalf("claim of an existing name: %v", err)
	}
	if got, err := os.ReadFile(local); err != nil || string(got) != "existing" {
		t.Fatalf("existing file = %q, %v", got, err)
	}
	if err := os.Remove(local); err != nil {
		t.Fatal(err)
	}
	if err := claimCopy(staged, local); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(local); err != nil || string(got) != "copy" {
		t.Fatalf("published file = %q, %v", got, err)
	}
	if err := claimCopy(staged, filepath.Join(dir, "second")); err == nil {
		t.Fatal("published a missing file")
	}
	if _, err := os.Lstat(filepath.Join(dir, "second")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("placeholder after a failed claim: %v", err)
	}
}

// cancelWriter cancels its context at the first write and counts what still arrives.
type cancelWriter struct {
	cancel context.CancelFunc
	n      int64
}

func (w *cancelWriter) Write(p []byte) (int, error) {
	w.cancel()
	w.n += int64(len(p))
	return len(p), nil
}

// endingContext ends after checks calls of Err.
type endingContext struct {
	context.Context
	checks int
}

func (c *endingContext) Err() error {
	if c.checks--; c.checks < 0 {
		return context.Canceled
	}
	return nil
}

// One file can take minutes to read, and sortie ignores a second Ctrl-C.
func TestCopyStopsWithinALargeFile(t *testing.T) {
	const size = 8 << 20
	src := filepath.Join(t.TempDir(), "large")
	copyTestWrite(t, src, strings.Repeat("x", size), 0600)
	var archive bytes.Buffer
	if err := pack(t.Context(), &archive, src, false); err != nil {
		t.Fatal(err)
	}
	for name, run := range map[string]func(context.Context, *cancelWriter) error{
		"pack": func(ctx context.Context, w *cancelWriter) error { return pack(ctx, w, src, false) },
		"hash": func(ctx context.Context, w *cancelWriter) error {
			_, _, err := copyHash(ctx, io.TeeReader(bytes.NewReader(archive.Bytes()), w))
			return err
		},
		"unpack": func(ctx context.Context, w *cancelWriter) error {
			return unpack(ctx, io.TeeReader(bytes.NewReader(archive.Bytes()), w), t.TempDir(), "data", false, true)
		},
	} {
		ctx, cancel := context.WithCancel(t.Context())
		w := &cancelWriter{cancel: cancel}
		if err := run(ctx, w); !errors.Is(err, context.Canceled) {
			t.Errorf("%s: %v", name, err)
		}
		if w.n > size/2 {
			t.Errorf("%s went on for %d of %d bytes", name, w.n, size)
		}
	}
	// The first check comes before the file.
	if _, err := fileSums(&endingContext{t.Context(), 2}, src, nil); !errors.Is(err, context.Canceled) {
		t.Errorf("compare: %v", err)
	}
}

func TestUnpackNoSyncAndUploadCleanupInPublish(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires POSIX remote tools")
	}
	requireSyncTools(t)
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	if err := os.MkdirAll(filepath.Join(src, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	copyTestWrite(t, filepath.Join(src, "sub", "hello.txt"), "hello", 0o600)
	var archive bytes.Buffer
	if err := pack(t.Context(), &archive, src, true); err != nil {
		t.Fatal(err)
	}
	dst := t.TempDir()
	if err := unpack(t.Context(), &archive, dst, "data", true, false); err != nil {
		t.Fatalf("unpack without sync: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(dst, "data", "sub", "hello.txt")); err != nil || string(got) != "hello" {
		t.Fatalf("unpacked = %q, %v", got, err)
	}

	f := newFixture(t)
	remoteDst := filepath.Join(t.TempDir(), "uploaded")
	before := len(f.srv.Commands())
	if err := f.app.dispatch(t.Context(), []string{"cp", "-r", src, f.s.ID + ":" + remoteDst}); err != nil {
		t.Fatal(err)
	}
	for _, cmd := range f.srv.Commands()[before:] {
		if strings.Contains(cmd, "-gone") {
			t.Errorf("unexpected post-success cleanup SSH command: %s", cmd)
		}
	}
}

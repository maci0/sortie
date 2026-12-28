package cli

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/session"
)

func TestArchiveSaveListPrune(t *testing.T) {
	a, s, out := streamCmdFixture(t)
	s.Name = "worker"
	if err := a.Store.SaveNew(s); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if err := a.streamCmd(ctx, s, "mkdir -p "+qSessionDir(s)+"/artifacts && printf report > "+qSessionDir(s)+"/artifacts/report.txt"); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	a.Now = func() time.Time { return now }
	type output struct {
		Action string        `json:"action"`
		DryRun bool          `json:"dry_run"`
		Items  []archiveItem `json:"items"`
	}
	run := func(args ...string) output {
		t.Helper()
		out.Reset()
		if err := a.dispatch(ctx, append([]string{"-o", "json", "archive"}, args...)); err != nil {
			t.Fatal(err)
		}
		var data output
		if err := json.Unmarshal(out.Bytes(), &data); err != nil {
			t.Fatalf("archive output %s: %v", out, err)
		}
		return data
	}
	older := run("save", s.Name)
	now = now.Add(48 * time.Hour)
	newer := run("save", s.ID)
	if len(older.Items) != 1 || len(newer.Items) != 1 || older.Items[0].ID != s.ID || older.Items[0].Path == newer.Items[0].Path {
		t.Fatalf("snapshots = %+v, %+v", older, newer)
	}
	oldPath, newPath := older.Items[0].Path, newer.Items[0].Path
	f, err := os.Open(oldPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	tr := tar.NewReader(f)
	var report []byte
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if h.Name == "data/artifacts/report.txt" {
			report, err = io.ReadAll(tr)
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := f.Close(); err != nil || string(report) != "report" {
		t.Fatalf("archive contents = %q, close = %v", report, err)
	}
	// Preserve manual paths, renamed archive copies and lookalikes.
	dir := filepath.Join(a.Store.Dir, "archive")
	manual := filepath.Join(a.Store.Dir, "manual")
	manualCopy := filepath.Join(dir, s.ID+"-"+strings.Repeat("A", 26)+".tar")
	lookalike := filepath.Join(dir, s.ID+"-"+strings.Repeat("B", 26)+".tar")
	payload, err := os.ReadFile(oldPath)
	if err != nil {
		t.Fatal(err)
	}
	for path, body := range map[string][]byte{manual: payload, manualCopy: payload, lookalike: []byte("manual file")} {
		if err := os.WriteFile(path, body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.Store.Remove(s.ID); err != nil {
		t.Fatal(err)
	}
	if got := run("ls"); len(got.Items) != 2 || got.DryRun {
		t.Fatalf("listed archives = %+v", got)
	}
	if got := run("prune", "--older-than", "48h"); len(got.Items) != 0 {
		t.Fatalf("archive exactly at cutoff was eligible: %+v", got)
	}
	for _, confirm := range [][]string{nil, {"--yes"}} {
		got := run(append([]string{"prune", "--older-than", "24h"}, confirm...)...)
		if len(got.Items) != 1 || got.Items[0].Path != oldPath || got.DryRun != (len(confirm) == 0) {
			t.Fatalf("prune result = %+v", got)
		}
		_, err := os.Stat(oldPath)
		if len(confirm) == 0 && err != nil || len(confirm) != 0 && !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("old archive after prune %v: %v", confirm, err)
		}
	}
	for _, path := range []string{manual, manualCopy, lookalike, newPath} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("prune touched %s: %v", path, err)
		}
	}
}

func TestArchivePruneReportsRemovalsBeforeFailure(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("requires enforced file permissions")
	}
	a, s, out := streamCmdFixture(t)
	if err := a.Store.SaveNew(s); err != nil {
		t.Fatal(err)
	}
	if err := a.streamCmd(t.Context(), s, "mkdir -p "+qSessionDir(s)+"/artifacts"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := a.dispatch(t.Context(), []string{"archive", "save", s.ID}); err != nil {
			t.Fatal(err)
		}
	}
	paths, err := filepath.Glob(filepath.Join(a.Store.Dir, "archive", "*.tar"))
	if err != nil || len(paths) != 2 {
		t.Fatalf("snapshots = %v, %v", paths, err)
	}
	if err := os.Chmod(paths[1], 0); err != nil {
		t.Fatal(err)
	}
	a.Now = func() time.Time { return time.Now().Add(48 * time.Hour) }
	prune := []string{"archive", "prune", "--older-than", "1h"}
	out.Reset()
	if err := a.dispatch(t.Context(), prune); err == nil || out.Len() != 0 {
		t.Fatalf("preview = %q, %v", out, err)
	}
	if err := a.dispatch(t.Context(), append(prune, "--yes")); err == nil {
		t.Fatal("prune ignored an unreadable snapshot")
	}
	if _, err := os.Lstat(paths[0]); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("readable snapshot after prune: %v", err)
	}
	if !strings.HasPrefix(out.String(), "Removed from "+filepath.Dir(paths[0])+"\n\n") || !strings.Contains(out.String(), filepath.Base(paths[0])) || strings.Contains(out.String(), filepath.Base(paths[1])) {
		t.Fatalf("prune removed %s and printed %q", filepath.Base(paths[0]), out)
	}
}

func TestArchiveRejectsLinkedRoot(t *testing.T) {
	state, outside := t.TempDir(), t.TempDir()
	if err := os.Symlink(outside, filepath.Join(state, "archive")); err != nil {
		t.Skipf("cannot create symlink: %v", err)
	}
	a := &App{Out: &bytes.Buffer{}, Err: &bytes.Buffer{}, Store: session.Store{Dir: state}}
	if err := a.dispatch(t.Context(), []string{"archive", "prune", "--older-than=1h", "--yes"}); err == nil {
		t.Fatal("accepted symlink as archive root")
	}
}

func TestArchivePruneRequiresPositiveAge(t *testing.T) {
	a := &App{Out: &bytes.Buffer{}, Err: &bytes.Buffer{}, Store: session.Store{Dir: t.TempDir()}}
	for _, args := range [][]string{nil, {"--older-than=0s"}, {"--older-than=-1h"}, {"--older-than=1h", "manual"}} {
		var usage usageError
		if err := a.dispatch(t.Context(), append([]string{"archive", "prune"}, args...)); !errors.As(err, &usage) {
			t.Fatalf("%v: expected usage error, got %v", args, err)
		}
	}
	if _, err := os.Stat(filepath.Join(a.Store.Dir, "archive")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("invalid prune created archive root: %v", err)
	}
}

func TestArchiveFailedTransferIsInvisible(t *testing.T) {
	a, s, out := streamCmdFixture(t)
	if err := a.Store.SaveNew(s); err != nil {
		t.Fatal(err)
	}
	if err := a.dispatch(t.Context(), []string{"archive", "save", s.ID}); err == nil {
		t.Fatal("archive save succeeded without artifacts")
	}
	out.Reset()
	if err := a.dispatch(t.Context(), []string{"archive", "ls"}); err != nil || out.Len() != 0 {
		t.Fatalf("failed save appeared in archive list: %q, %v", out, err)
	}
}

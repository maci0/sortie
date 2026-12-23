package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maci0/sortie/internal/textbound"
)

// A stdout write failure (full disk, file-size limit) must not read as
// success: Main promotes it to exit 1 with a stderr note, covering
// commands whose Fprint errors go unchecked. A read-only file as stdout
// fails every write deterministically (EBADF, no SIGPIPE). Not parallel:
// it swaps the process stdout/stderr.
func TestMainReportsStdoutWriteFailure(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ro")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	ro, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	errFile, err := os.Create(filepath.Join(dir, "stderr"))
	if err != nil {
		t.Fatal(err)
	}
	defer errFile.Close()
	oldOut, oldErr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = ro, errFile
	code := Main("test", []string{"--version"})
	os.Stdout, os.Stderr = oldOut, oldErr
	if code != 1 {
		t.Errorf("Main(--version) with unwritable stdout = %d, want 1", code)
	}
	if _, err := errFile.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if _, err := buf.ReadFrom(errFile); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "write stdout:") {
		t.Errorf("stderr = %q, want write-stdout note", buf.String())
	}
	os.Stdout = errFile
	code = Main("test", []string{"--version"})
	os.Stdout = oldOut
	if code != 0 {
		t.Errorf("Main(--version) with writable stdout = %d, want 0", code)
	}
}

// The error envelope calls a failed stdout write io, as the schema does, also when the command returns
// the write's error itself.
func TestStdoutWriteFailureKind(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ro")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	ro, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	for _, args := range [][]string{{"version"}, {"profiles"}, {"help"}, {"completion", "bash"}} {
		var stderr bytes.Buffer
		out := textbound.NewOnceWriter(ro)
		a := &App{Version: "test", Out: out, Err: &stderr}
		code := a.exit(t.Context(), a.dispatch(t.Context(), append([]string{"-o", "json"}, args...)), out.Err())
		var envelope struct {
			Error struct{ Kind string }
		}
		if err := json.Unmarshal(stderr.Bytes(), &envelope); err != nil || envelope.Error.Kind != kindIO || code != 1 {
			t.Errorf("%q = exit %d, %s, want kind %s", args, code, stderr.String(), kindIO)
		}
	}
}

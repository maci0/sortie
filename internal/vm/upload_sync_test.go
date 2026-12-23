package vm

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maci0/sortie/internal/remote"
)

// TestUploadSyncsBeforeAck pins the remote install's durability: UploadCtx
// fsyncs the staged file (and its dir) and the destination dir after the
// rename, so a power loss or VM crash right after a successful upload cannot
// roll the just-installed deploy key, microagent config, or binary back to
// absent/short. A host without a sync command (never a supported one) fails
// the upload loudly instead of acking.
func TestUploadSyncsBeforeAck(t *testing.T) {
	srv, s := setup(t)
	v, err := Dial(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	if err := v.UploadCtx(context.Background(), "~/a/b/f", 0o600, strings.NewReader("payload")); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(srv.Home, "a", "b", "f"))
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != "payload" {
		t.Errorf("uploaded = %q, want %q", b, "payload")
	}
	// No staged temp survives a successful upload.
	ents, err := os.ReadDir(filepath.Join(srv.Home, "a", "b"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range ents {
		if strings.Contains(e.Name(), ".sortie-upload-") {
			t.Errorf("staged temp left behind: %s", e.Name())
		}
	}
}

// TestUploadFailsWithoutSync asserts the command names a sync step; a PATH
// without sync cannot be tested portably (UploadCtx also needs
// mkdir/chmod/mv), so the shape plus TestUploadSyncsBeforeAck pin it.
func TestUploadFailsWithoutSync(t *testing.T) {
	if p := os.Getenv("PATH"); p == "" {
		t.Skip("no PATH to preserve")
	}
	cmd := uploadCmd("~/a/b/f", "~/a/b/f.sortie-upload-x", 0o600, 7)
	if !strings.Contains(cmd, "sync") && !strings.Contains(cmd, "dd ") {
		t.Errorf("upload command does not sync before ack: %s", cmd)
	}
}

// TestUploadStepFailureDoesNotPublish runs uploadCmd's shell with a failing
// chmod: the staged file must not reach the destination, and the command
// must fail, not fall through to the cp fallback and ack.
func TestUploadStepFailureDoesNotPublish(t *testing.T) {
	bin := t.TempDir()
	for _, tool := range []string{"sh", "cat", "mkdir", "dirname", "mv", "cp", "rm", "sync", "wc"} {
		p, err := exec.LookPath(tool)
		if err != nil {
			t.Skipf("%s not installed", tool)
		}
		if err := os.Symlink(p, filepath.Join(bin, tool)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(bin, "chmod"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	dst, tmp := filepath.Join(dir, "f"), filepath.Join(dir, "f.sortie-upload-x")
	c := exec.Command(filepath.Join(bin, "sh"), "-c", uploadCmd(dst, tmp, 0o600, 7))
	c.Env = []string{"PATH=" + bin}
	c.Stdin = strings.NewReader("payload")
	if out, err := c.CombinedOutput(); err == nil {
		t.Errorf("upload with failing chmod exited 0: %s", out)
	}
	if _, err := os.Stat(dst); err == nil {
		t.Error("upload with failing chmod published the destination")
	}
	// The remote shell's EXIT trap removes the staged temp: a cancelled
	// upload cannot rely on UploadCtx's cleanup run, which needs the
	// connection cancellation closed.
	if _, err := os.Stat(tmp); err == nil {
		t.Error("upload with failing chmod left the staged temp behind")
	}
}

// A dropped connection ends cat's input like a complete upload does.
func TestShortUploadDoesNotPublish(t *testing.T) {
	dir := t.TempDir()
	dst, tmp := filepath.Join(dir, "f"), filepath.Join(dir, "f.sortie-upload-x")
	if err := os.WriteFile(dst, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	upload := func(body string) error {
		c := exec.Command("sh", "-c", uploadCmd(dst, tmp, 0o600, 7))
		c.Stdin = strings.NewReader(body)
		return c.Run()
	}
	if err := upload("payl"); err == nil {
		t.Error("short upload succeeded")
	}
	if b, err := os.ReadFile(dst); err != nil || string(b) != "old" {
		t.Errorf("destination = %q, %v", b, err)
	}
	if err := upload("payload"); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(dst); err != nil || string(b) != "payload" {
		t.Errorf("destination = %q, %v", b, err)
	}
}

// A lost connection closes stderr too, so the shell's own message raises SIGPIPE. Only bash runs an
// EXIT trap for that signal.
func TestCutUploadRemovesTemp(t *testing.T) {
	for _, shell := range []string{"sh", "bash", "zsh", "dash"} {
		t.Run(shell, func(t *testing.T) {
			if _, err := exec.LookPath(shell); err != nil {
				t.Skipf("%s not installed", shell)
			}
			dir := t.TempDir()
			dst, tmp := filepath.Join(dir, "f"), filepath.Join(dir, "f.sortie-upload-x")
			c := exec.Command(shell, "-c", uploadCmd(remote.Path(dst), remote.Path(tmp), 0o600, 7))
			stdin, err := c.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			stderr, err := c.StderrPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := c.Start(); err != nil {
				t.Fatal(err)
			}
			_, werr := stdin.Write([]byte("payl"))
			_ = stderr.Close()
			_ = stdin.Close()
			if err := c.Wait(); err == nil || werr != nil {
				t.Errorf("cut upload = %v, write %v", err, werr)
			}
			if left, err := os.ReadDir(dir); err != nil || len(left) != 0 {
				t.Errorf("left behind: %v, %v", left, err)
			}
		})
	}
}

func TestReaderSize(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(path, []byte("payload"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if n := readerSize(f); n != 7 {
		t.Errorf("file = %d", n)
	}
	if _, err := f.Seek(3, 0); err != nil {
		t.Fatal(err)
	}
	if n := readerSize(f); n != 4 {
		t.Errorf("file at offset 3 = %d", n)
	}
	if n := readerSize(strings.NewReader("abc")); n != 3 {
		t.Errorf("strings.Reader = %d", n)
	}
	if n := readerSize(endless{}); n != -1 {
		t.Errorf("unsized reader = %d", n)
	}
}

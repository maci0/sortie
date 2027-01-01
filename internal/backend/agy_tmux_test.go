package backend

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/textbound"
)

// stubTmux writes an executable `tmux` stub honouring exit codes: an existing session exits 0, an
// absent one 1, any other failure 2 with stderr text.
func stubTmux(t *testing.T, exit int) {
	t.Helper()
	dir := t.TempDir()
	script := "#!/bin/sh\n"
	switch exit {
	case 0:
		script += "exit 0\n"
	case 1:
		script += "exit 1\n"
	default:
		script += "echo 'no server running' >&2\nexit 2\n"
	}
	if err := os.WriteFile(filepath.Join(dir, "tmux"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
}

func TestAgyStatusAbsentSessionVsMissingTmux(t *testing.T) {
	s := &session.Session{ID: "1207-150000"}
	a := agy{}
	stubTmux(t, 1)
	if got := a.Status(context.Background(), s); got != Stopped {
		t.Errorf("Status with no tmux session = %q, want stopped", got)
	}
	stubTmux(t, 2)
	if got := a.Status(context.Background(), s); got != Unknown {
		t.Errorf("Status with broken tmux = %q, want unknown (not stopped)", got)
	}
	t.Setenv("PATH", t.TempDir())
	if got := a.Status(context.Background(), s); got != Unknown {
		t.Errorf("Status with no tmux binary = %q, want unknown (not stopped)", got)
	}
}

func TestAgyReleaseReportsBrokenTmux(t *testing.T) {
	s := &session.Session{ID: "1207-150000"}
	a := agy{}
	stubTmux(t, 1)
	if err := a.Release(context.Background(), s); err != nil {
		t.Errorf("Release with no session = %v, want nil", err)
	}
	stubTmux(t, 2)
	if err := a.Release(context.Background(), s); err == nil {
		t.Error("Release with broken tmux succeeded; want the tmux error surfaced")
	}
}

func runStub(t *testing.T, exit string) error {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "tmux"), []byte("#!/bin/sh\nexit "+exit+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := exec.Command(filepath.Join(dir, "tmux")).Output()
	return err
}

func TestTmuxAbsentIsNotOtherErrors(t *testing.T) {
	if !tmuxAbsent(runStub(t, "1")) {
		t.Error("tmuxAbsent(exit 1) = false")
	}
	if tmuxAbsent(runStub(t, "2")) {
		t.Error("tmuxAbsent(exit 2) = true")
	}
	if tmuxAbsent(nil) {
		t.Error("tmuxAbsent(nil) = true")
	}
	if tmuxAbsent(errors.New("exit status 1")) {
		t.Error("tmuxAbsent(string error) = true; want typed ExitError only")
	}
	if tmuxAbsent(errors.Join(runStub(t, "1"), textbound.ErrOverflow)) {
		t.Error("tmuxAbsent(exit 1 + ErrOverflow) = true; want false")
	}
	if tmuxAbsent(errors.Join(runStub(t, "1"), context.Canceled)) {
		t.Error("tmuxAbsent(exit 1 + Canceled) = true; want false")
	}
	if tmuxAbsent(errors.Join(runStub(t, "1"), context.DeadlineExceeded)) {
		t.Error("tmuxAbsent(exit 1 + DeadlineExceeded) = true; want false")
	}
}

// launch, Status and Release must agree on the tmux session name. Driven
// against a real tmux server on a private socket: a stub accepts any name.
func TestAgyLaunchedSessionIsFound(t *testing.T) {
	tmuxBin, err := exec.LookPath("tmux")
	if err != nil {
		t.Skip("tmux not installed")
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte("#!/bin/sh\nexec sleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(tmuxBin, filepath.Join(bin, "tmux")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	t.Setenv("HOME", t.TempDir())
	writeHomeFile(t, ".gemini/antigravity-cli/settings.json", "{}")
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	sock, err := os.MkdirTemp("", "tmx")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMUX_TMPDIR", sock)
	// tmux prefers $TMUX's socket over TMUX_TMPDIR: inside a pane (a gauntlet run on a machine)
	// the kill-server below would end the server running the tests.
	t.Setenv("TMUX", "")
	if err := os.Unsetenv("TMUX"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = exec.Command("tmux", "kill-server").Run()
		_ = os.RemoveAll(sock)
	})
	s := &session.Session{ID: "1207-150000", Dir: t.TempDir()}
	ctx := context.Background()
	if err := (agy{}).launch(ctx, s, "prompt"); err != nil {
		t.Fatalf("launch: %v", err)
	}
	if st, err := (agy{}).StatusErr(ctx, s); st == Stopped {
		t.Fatalf("Status right after launch = stopped (%v); the session name launch used is not the one Status looks up", err)
	}
	if err := (agy{}).Release(ctx, s); err != nil {
		t.Fatalf("Release: %v", err)
	}
	if out, err := exec.Command("tmux", "list-sessions", "-F", "#{session_name}").CombinedOutput(); err == nil && len(out) > 0 { // a server about to exit lists none
		t.Errorf("Release left tmux sessions: %s", out)
	}
}

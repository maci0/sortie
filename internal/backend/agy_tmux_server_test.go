//go:build unix

package backend

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/session"
)

// realTmux points tmux at a private socket directory and stubs agy with script.
func realTmux(t *testing.T, script string) (sockets string) {
	t.Helper()
	tmuxBin, err := exec.LookPath("tmux")
	if err != nil {
		t.Skip("tmux not installed")
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(tmuxBin, filepath.Join(bin, "tmux")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	writeHomeFile(t, ".gemini/antigravity-cli/settings.json", "{}")
	sockets, err = os.MkdirTemp("", "tmx") // short: a socket path is limited to about 100 bytes
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMUX_TMPDIR", sockets)
	t.Setenv("TMUX", "") // restored after the test
	if err := os.Unsetenv("TMUX"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		socks, _ := filepath.Glob(filepath.Join(sockets, "tmux-*", "*"))
		for _, s := range socks {
			_ = exec.Command(tmuxBin, "-S", s, "kill-server").Run()
		}
		_ = os.RemoveAll(sockets)
	})
	return sockets
}

// tmux expands formats in -c, so #S in a directory name became the session name. The directory did
// not exist and agy started in $HOME, which nobody trusted, with permission prompts off.
func TestAgyStartsInTheSessionDir(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out")
	realTmux(t, `printf %s "$PWD" > "`+out+`.tmp" && mv "`+out+`.tmp" "`+out+`"; exec sleep 30`+"\n")
	real := filepath.Join(t.TempDir(), "C#Samples #[x] ##{y}")
	if err := os.Mkdir(real, 0o755); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "link#H")
	if err := os.Symlink(real, dir); err != nil {
		t.Fatal(err)
	}
	s := &session.Session{ID: "1207-150000", Dir: dir}
	if err := (agy{}).launch(t.Context(), s, "prompt"); err != nil {
		t.Fatal(err)
	}
	var got []byte
	for deadline := time.Now().Add(10 * time.Second); got == nil && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		got, _ = os.ReadFile(out)
	}
	if string(got) != dir {
		t.Errorf("agy started in %q, want %q", got, dir)
	}
}

// $TMUX names the server of the pane sortie runs in. A launch there must be visible from any other
// terminal: status reported it stopped, and rm forgot it with the CLI still running.
func TestAgyUsesTheDefaultTmuxServer(t *testing.T) {
	sockets := realTmux(t, "exec sleep 30\n")
	other := filepath.Join(sockets, "other")
	if out, err := exec.Command("tmux", "-S", other, "new-session", "-d", "sleep 30").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	t.Cleanup(func() { _ = exec.Command("tmux", "-S", other, "kill-server").Run() })
	s := &session.Session{ID: "1207-150000", Dir: t.TempDir()}
	t.Setenv("TMUX", other+",1,0")
	if err := (agy{}).launch(t.Context(), s, "prompt"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMUX", "")
	if st, err := (agy{}).StatusErr(t.Context(), s); st == Stopped {
		t.Errorf("status outside that pane = %s, %v", st, err)
	}
	t.Setenv("TMUX", other+",1,0")
	if err := (agy{}).Release(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	out, _ := exec.Command("tmux", "-S", other, "list-sessions", "-F", "#{session_name}").CombinedOutput()
	if strings.Contains(string(out), s.ID) {
		t.Errorf("the session is still on the pane's server: %s", out)
	}
}

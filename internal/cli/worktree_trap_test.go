package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maci0/sortie/internal/session"
)

// The scratch-index path reaches the EXIT trap through a variable, never
// spliced into the trap string: q is single-quoted (or "$HOME"/'…'), so
// embedding it breaks quoting for paths containing a single quote.
func TestWorktreeCmdTrapVar(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}
	s := &session.Session{ID: "0101-000000", Workdir: "~/repo"}
	cmd := worktreeCmd(s)
	if !strings.Contains(cmd, "trap 'rm -f \"$WIP_IDX\" \"$WIP_IDX.lock\"' EXIT") {
		t.Fatalf("trap does not reference $WIP_IDX: %s", cmd)
	}
	// The whole command parses under bash.
	c := exec.Command("bash", "-n", "-c", cmd+" && { t=x; echo \"$t\"; }")
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("worktreeCmd fails bash -n: %v\n%s\n%s", err, cmd, out)
	}
}

// The signals of a lost connection leave no scratch index, whatever the login shell.
func TestWorktreeCmdAfterLostConnection(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".sortie", "0101-000000")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "init", "-q", filepath.Join(home, "repo")).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	for _, shell := range []string{"bash", "zsh", "dash"} {
		for _, sig := range []string{"HUP", "PIPE", "TERM"} {
			t.Run(shell+" "+sig, func(t *testing.T) {
				if _, err := exec.LookPath(shell); err != nil {
					t.Skipf("%s not installed", shell)
				}
				cmd := worktreeCmd(&session.Session{ID: "0101-000000", Workdir: "~/repo"})
				c := exec.Command(shell, "-c", cmd+` && : > "$WIP_IDX" && echo built && kill -`+sig+` $$ && sleep 1`)
				c.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH")}
				if out, err := c.Output(); err == nil || string(out) != "built\n" {
					t.Errorf("command = %v, output %q", err, out)
				}
				left, err := filepath.Glob(filepath.Join(dir, "*"))
				if err != nil || len(left) != 0 {
					t.Errorf("left behind: %v, %v", left, err)
				}
			})
		}
	}
}

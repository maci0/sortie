package remote

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A clone killed halfway leaves a non-empty $WORKDIR with no complete
// .git (or a partial one): git clone refuses a non-empty target, so a
// setup.sh rerun must clear the incomplete checkout and re-clone to
// converge, instead of failing forever on "already exists and is not
// an empty directory". A complete clone (valid origin) is kept.
func TestSetupScriptRerunAfterPartialClone(t *testing.T) {
	machineOnly(t)
	home := t.TempDir()
	d := filepath.Join(home, ".sortie", "idp")
	work := filepath.Join(home, ".sortie", "idp", "r")
	if err := os.MkdirAll(filepath.Join(d, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Partial clone debris: directory exists, no .git.
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "stale-file"), []byte("partial"), 0o644); err != nil {
		t.Fatal(err)
	}
	stubLog := filepath.Join(home, "calls")
	gitStub := `#!/bin/bash
echo "git $*" >> "$HOME/calls"
# clone simulates git: fails on a non-empty target without .git, succeeds
# (creating .git) once the target is empty/absent. Other verbs succeed;
# remote get-url prints a matching origin for the guard below.
case "$1" in
  clone)
    last="${@: -1}"
    if [ -d "$last" ] && [ -n "$(ls -A "$last" 2>/dev/null)" ] && [ ! -d "$last/.git" ]; then
      echo "fatal: destination path '$last' already exists and is not an empty directory." >&2
      exit 128
    fi
    mkdir -p "$last/.git"
    echo rules > "$last/ZRULES.md"
    ln -s ZRULES.md "$last/CLAUDE.md"
    echo rules > "$last/AGENTS.md"
    ln -s AGENTS.md "$last/GEMINI.md"
    ln -s missing "$last/broken"
    exit 0 ;;
  remote)
    if [ "$2" = get-url ]; then echo "https://github.com/o/r.git"; fi
    exit 0 ;;
  *) exit 0 ;;
esac
`
	tmuxStub := "#!/bin/bash\necho \"tmux $*\" >> \"$HOME/calls\"\nif [ \"$1\" = has-session ]; then exit 1; fi\nexit 0\n"
	okStub := "#!/bin/bash\nexit 0\n"
	for name, body := range map[string][]byte{
		"bin/git": []byte(gitStub), "bin/tmux": []byte(tmuxStub),
		"bin/curl": []byte(okStub), "bin/sha256sum": []byte(okStub),
		"setup.sh": Setup(),
		"vars":     Vars{ID: "idp", Dir: d, Repo: "o/r", Branch: "main", Workdir: "~/.sortie/idp/r"}.Render(),
	} {
		if err := os.WriteFile(filepath.Join(d, name), body, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("bash", filepath.Join(d, "setup.sh"))
	cmd.Env = []string{"HOME=" + home, "PATH=" + filepath.Join(d, "bin") + ":/usr/bin:/bin"}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("setup.sh rerun after partial clone: %v\n%s (must clear incomplete checkout and converge)", err, out)
	}
	if _, serr := os.Stat(filepath.Join(work, ".git")); serr != nil {
		t.Fatalf("rerun did not produce a checkout (.git missing): %v", serr)
	}
	// Links move whether their target moved first, moves later or never existed.
	for link, target := range map[string]string{"CLAUDE.md": "ZRULES.md", "GEMINI.md": "AGENTS.md", "broken": "missing"} {
		if got, err := os.Readlink(filepath.Join(work, link)); err != nil || got != target {
			t.Errorf("symlink %s = %q, %v", link, got, err)
		}
	}
	b, _ := os.ReadFile(stubLog)
	if !strings.Contains(string(b), "clone") {
		t.Fatalf("rerun never cloned:\n%s", b)
	}
	if !strings.Contains(string(b), "new-session") {
		t.Fatalf("rerun never launched:\n%s", b)
	}
	// The provider's global config signs with its own key; GitHub shows that as Unverified.
	for _, want := range []string{"git config commit.gpgsign false", "git config tag.gpgsign false"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("setup did not run %q:\n%s", want, b)
		}
	}
}

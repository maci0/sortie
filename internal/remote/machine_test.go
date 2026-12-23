package remote

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// waitLimit bounds a wait for something that takes milliseconds on an idle host. A run on a busy one has
// needed more than 10 s, and a passing test never waits it out.
const waitLimit = time.Minute

// machineOnly skips a test that runs a machine script on this host: machines run Linux (bash 4.4+,
// GNU tools), and stock macOS has bash 3.2 and BSD tools, so a failure there says nothing about a
// machine.
func machineOnly(t testing.TB) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skipf("machine scripts run on Linux, not %s", runtime.GOOS)
	}
}

// setupSession writes one session's setup.sh and vars under home/.sortie/id, with the dir/bin the
// script installs into, and returns a func running setup.sh with HOME=home and binDir first on PATH.
func setupSession(t *testing.T, home, binDir, id string, v Vars) (dir string, setup func() error) {
	t.Helper()
	dir = filepath.Join(home, ".sortie", id)
	if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	v.ID, v.Dir = id, dir
	for name, body := range map[string][]byte{"setup.sh": Setup(), "vars": v.Render()} {
		if err := os.WriteFile(filepath.Join(dir, name), body, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return dir, func() error {
		cmd := exec.Command("bash", filepath.Join(dir, "setup.sh"))
		cmd.Env = []string{"HOME=" + home, "PATH=" + binDir + ":/usr/bin:/bin"}
		_, err := cmd.CombinedOutput()
		return err
	}
}

// sourceRepo makes a git repo at home/src, with a committed pkg/file, for a git stub to clone in
// place of GitHub, and returns home and the repo path.
func sourceRepo(t *testing.T) (home, src string) {
	t.Helper()
	home = t.TempDir()
	src = filepath.Join(home, "src")
	if err := os.MkdirAll(filepath.Join(src, "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-C", src}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(src, "pkg", "file"), []byte("content\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", ".")
	git("commit", "-q", "-m", "base")
	return home, src
}

// noCloneTemp fails if the session dir still holds a clone temp.
func noCloneTemp(t *testing.T, dir string) {
	t.Helper()
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "clone-") {
			t.Errorf("leftover clone temp %q in session dir", e.Name())
		}
	}
}

// racing runs f in two goroutines at once and returns both results.
func racing(f func() error) [2]error {
	errs := make(chan error, 2)
	go func() { errs <- f() }()
	go func() { errs <- f() }()
	return [2]error{<-errs, <-errs}
}

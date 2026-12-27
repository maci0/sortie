package remote

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

// profileRun is one run of a profile script: its exit code, output, and the temp $HOME and
// session dir ($HOME/.sortie/sess1, the cwd) it ran with.
type profileRun struct {
	code           int
	stdout, stderr string
	home, d        string
}

// profileGuarded are the host tools a profile test must never reach: privilege, the real
// agents, the network, and package installs.
var profileGuarded = []string{"sudo", "k0s", "nomad", "podman", "curl", "apt-get"}

// runProfile runs `bash <script> args...` (python3 for a .py script) from session dir
// $HOME/.sortie/sess1 with only env, HOME and PATH set, so no variable of the test process
// leaks in. PATH is stub (a test's own stubs), then guard stubs for profileGuarded that
// log and exit 99, then the host PATH; any guard hit fails the test.
func runProfile(t *testing.T, script, stub, home string, env, args []string) profileRun {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell script test needs a POSIX shell")
	}
	interp := "bash"
	if strings.HasSuffix(script, ".py") {
		interp = "python3"
	}
	if _, err := exec.LookPath(interp); err != nil {
		t.Skipf("%s not on PATH", interp)
	}
	abs, err := filepath.Abs(script)
	if err != nil {
		t.Fatal(err)
	}
	d := filepath.Join(home, ".sortie", "sess1")
	if err := os.MkdirAll(d, 0o700); err != nil {
		t.Fatal(err)
	}
	guards := map[string]string{}
	for _, name := range profileGuarded {
		guards[name] = "echo \"$0 $*\" >>\"$SORTIE_TEST_GUARD_LOG\"\nexit 99\n"
	}
	guard := stubDir(t, guards)
	guardLog := filepath.Join(guard, "guard.log")
	ctx, cancel := context.WithTimeout(context.Background(), waitLimit)
	defer cancel()
	cmd := exec.CommandContext(ctx, interp, append([]string{abs}, args...)...)
	cmd.Dir = d
	path := guard + string(os.PathListSeparator) + os.Getenv("PATH")
	if stub != "" {
		path = stub + string(os.PathListSeparator) + path
	}
	cmd.Env = append([]string{"HOME=" + home, "PWD=" + d, "PATH=" + path, "SORTIE_TEST_GUARD_LOG=" + guardLog}, env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	r := profileRun{home: home, d: d}
	err = cmd.Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &exit):
		r.code = exit.ExitCode()
	default:
		t.Fatal(err)
	}
	if ctx.Err() != nil {
		t.Fatalf("%s did not finish within %v", script, waitLimit)
	}
	if hits, err := os.ReadFile(guardLog); err == nil {
		t.Errorf("%s reached guarded host tools:\n%s", script, hits)
	}
	r.stdout, r.stderr = stdout.String(), stderr.String()
	return r
}

// stubDir writes executable shell stubs (name -> body) into a temp dir for PATH.
func stubDir(t *testing.T, stubs map[string]string) string {
	return stubDirWith(t, "#!/bin/sh\n", stubs)
}

// bashStubDir is stubDir for a body that needs bash (${@: -1}, arrays).
func bashStubDir(t *testing.T, stubs map[string]string) string {
	return stubDirWith(t, "#!/bin/bash\n", stubs)
}

func stubDirWith(t *testing.T, shebang string, stubs map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range stubs {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(shebang+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// assertOnlySessionDir fails if the run left anything under $HOME besides the empty
// session dir it started with.
func assertOnlySessionDir(t *testing.T, r profileRun) {
	t.Helper()
	err := filepath.WalkDir(r.home, func(p string, _ os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		switch p {
		case r.home, filepath.Dir(r.d), r.d:
			return nil
		default:
			t.Errorf("profile created %s before failing", p)
			return nil
		}
	})
	if err != nil {
		t.Fatal(err)
	}
}

// pinnedVersion reads NAME=value from a profile script, so tests follow a version bump.
func pinnedVersion(t *testing.T, script, name string) string {
	t.Helper()
	src, err := os.ReadFile(script)
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^` + name + `=(\S+)$`).FindSubmatch(src)
	if m == nil {
		t.Fatalf("%s: no %s= line", script, name)
	}
	return string(m[1])
}

// seedBinary installs a fake tool at the profile's shared install path, so the script
// skips the download and execs the fake, which prints its argv.
func seedBinary(t *testing.T, home, tool, version string) {
	t.Helper()
	dir := filepath.Join(home, ".sortie", tool, version)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, tool), []byte("#!/bin/sh\nprintf 'ARGV %s\\n' \"$*\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestBlenderFrameRange(t *testing.T) {
	home := t.TempDir()
	scene := filepath.Join(home, "my shot.blend")
	if err := os.WriteFile(scene, nil, 0600); err != nil {
		t.Fatal(err)
	}
	// Stub GPU probes as absent so host GPUs do not alter the CPU-only baseline check.
	stub := stubDir(t, map[string]string{
		"blender":    `printf '%s\n' "$@"`,
		"nvidia-smi": `exit 1`,
		"rocm-smi":   `exit 1`,
	})
	args := []string{scene, filepath.Join(home, "my frames"), "3", "5"}
	r := runProfile(t, "profile_blender.sh", stub, home, nil, args)
	want := strings.Join([]string{"--background", "--disable-autoexec", scene, "-o", filepath.Join(args[1], "frame-######"), "-F", "PNG", "-x", "1", "-f", "3..5", ""}, "\n")
	if r.code != 0 || r.stdout != want {
		t.Fatalf("render = %d, %q, %s", r.code, r.stdout, r.stderr)
	}
	args[3] = "2"
	if r := runProfile(t, "profile_blender.sh", stub, home, nil, args); r.code != 2 {
		t.Fatalf("reversed range exited %d", r.code)
	}
	args[3] = "5"
	r = runProfile(t, "profile_blender.sh", stub, home, []string{"BLENDER_CYCLES_DEVICE=OPTIX"}, args)
	wantOptix := want + "--\n--cycles-device\nOPTIX\n"
	if r.code != 0 || r.stdout != wantOptix {
		t.Fatalf("optix render = %d, %q, %s", r.code, r.stdout, r.stderr)
	}
	// Auto-detect selects OPTIX when nvidia-smi and cuInit succeed.
	gpuStub := stubDir(t, map[string]string{
		"blender":    `printf '%s\n' "$@"`,
		"nvidia-smi": `echo "GPU 0: NVIDIA GeForce RTX 4090"`,
		"rocm-smi":   `exit 1`,
		"python3":    `exit 0`,
	})
	r = runProfile(t, "profile_blender.sh", gpuStub, home, nil, args)
	if r.code != 0 || r.stdout != wantOptix {
		t.Fatalf("auto nvidia render = %d, %q, %s", r.code, r.stdout, r.stderr)
	}
	// Broken CUDA driver (cuInit != 0) must fail loudly instead of silently rendering on CPU.
	brokenStub := stubDir(t, map[string]string{
		"blender":    `printf '%s\n' "$@"`,
		"nvidia-smi": `echo "GPU 0: NVIDIA GeForce RTX 4090"`,
		"rocm-smi":   `exit 1`,
		"python3":    `echo "cuInit(0) returned 999"; exit 1`,
	})
	r = runProfile(t, "profile_blender.sh", brokenStub, home, nil, args)
	if r.code == 0 || !strings.Contains(r.stderr, "CUDA initialization failed") {
		t.Fatalf("broken cuda render = %d, stderr=%q, want non-zero with CUDA failure", r.code, r.stderr)
	}
}

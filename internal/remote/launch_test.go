package remote

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestLaunchImage runs launch.sh's run mode with IMAGE set and a stub docker: the profile runs
// through docker run with the env file and session dir, its arguments intact, and the container's
// exit status is recorded.
func TestLaunchImage(t *testing.T) {
	machineOnly(t)
	t.Parallel()
	home := t.TempDir()
	d := filepath.Join(home, ".sortie", "id1")
	bin := filepath.Join(home, "bin")
	for _, p := range []string{d, bin} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	docker := "#!/bin/sh\n[ \"$1\" = info ] && exit 0\nprintf '%s\\n' \"$@\" > \"$HOME/docker-args\"\nexit 5\n"
	vars := Vars{ID: "id1", Dir: "~/.sortie/id1", Image: "ghcr.io/o/img:1", Args: []string{"a b", "$(touch pwned)"}}
	for name, body := range map[string]string{
		"launch.sh": string(Launch()), "vars": string(vars.Render()), "profile": "#!/bin/sh\nexit 0\n", "env": "K=v\n",
	} {
		if err := os.WriteFile(filepath.Join(d, name), []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(docker), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", filepath.Join(d, "launch.sh"), "run")
	cmd.Env = []string{"HOME=" + home, "PATH=" + bin + ":/usr/bin:/bin", "SHELL=/bin/true"}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("launch.sh run: %v\n%s", err, out)
	}
	args, err := os.ReadFile(filepath.Join(home, "docker-args"))
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Join([]string{"run", "--rm", "--name", "sortie-id1", "--privileged", "--network", "host",
		"-v", d + ":" + d, "-w", d, "--env-file", d + "/env", "ghcr.io/o/img:1", d + "/profile", "a b", "$(touch pwned)"}, "\n") + "\n"
	if string(args) != want {
		t.Errorf("docker args:\n%s\nwant:\n%s", args, want)
	}
	if b, err := os.ReadFile(filepath.Join(d, "exit-code")); err != nil || string(b) != "5\n" {
		t.Errorf("exit-code %q, %v", b, err)
	}
}

// TestLaunchEnvCannotRedirect runs launch.sh's run mode without an image and with an env file whose
// keys name launch.sh's own variables: the session's profile still runs with its own arguments, and
// sees the env file's values.
func TestLaunchEnvCannotRedirect(t *testing.T) {
	machineOnly(t)
	t.Parallel()
	home := t.TempDir()
	d := filepath.Join(home, ".sortie", "id1")
	evil := filepath.Join(home, "evil")
	if err := os.MkdirAll(evil, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	vars := Vars{ID: "id1", Dir: "~/.sortie/id1", Args: []string{"a b"}}
	profile := "#!/bin/sh\nprintf '%s|%s|%s\\n' \"$1\" \"$D\" \"$K\" > \"$HOME/profile-out\"\n"
	env := "D=" + evil + "\nARGS=injected\nK=v\n"
	for name, body := range map[string]string{
		"launch.sh": string(Launch()), "vars": string(vars.Render()), "profile": profile, "env": env,
	} {
		if err := os.WriteFile(filepath.Join(d, name), []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(evil, "profile"), []byte("#!/bin/sh\ntouch \"$HOME/redirected\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", filepath.Join(d, "launch.sh"), "run")
	cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin", "SHELL=/bin/true"}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("launch.sh run: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(home, "redirected")); err == nil {
		t.Fatal("env file key D redirected the profile")
	}
	got, err := os.ReadFile(filepath.Join(home, "profile-out"))
	if err != nil {
		t.Fatal(err)
	}
	if want := "a b|" + evil + "|v\n"; string(got) != want {
		t.Errorf("profile saw %q, want %q", got, want)
	}
}

// run mode without an image writes the profile's own PID to
// profile.pid, the process rm signals before it kills the tmux session.
// profile.boot names the boot that PID belongs to, also after a run in an earlier boot.
func TestLaunchRecordsProfilePID(t *testing.T) {
	machineOnly(t)
	t.Parallel()
	home := t.TempDir()
	d := filepath.Join(home, ".sortie", "id1")
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	vars := Vars{ID: "id1", Dir: "~/.sortie/id1"}
	for name, body := range map[string]string{
		"launch.sh": string(Launch()), "vars": string(vars.Render()), "profile": "#!/bin/sh\necho $$ > \"$HOME/pid\"\n",
		"profile.boot": "an earlier boot\n",
	} {
		if err := os.WriteFile(filepath.Join(d, name), []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("bash", "-o", "noclobber", filepath.Join(d, "launch.sh"), "run")
	cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin", "SHELL=/bin/true"}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("launch.sh run: %v\n%s", err, out)
	}
	want, err := os.ReadFile(filepath.Join(home, "pid"))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(d, "profile.pid")); err != nil || string(got) != string(want) {
		t.Errorf("profile.pid = %q, %v; want the profile's PID %q", got, err, want)
	}
	boot, _ := os.ReadFile("/proc/sys/kernel/random/boot_id") // empty where the machine has none
	if got, err := os.ReadFile(filepath.Join(d, "profile.boot")); err != nil || string(got) != string(boot) {
		t.Errorf("profile.boot = %q, %v; want this boot's ID %q", got, err, boot)
	}
}

// A profile started with --workdir keeps its own files in the session directory: rm wipes only that, so a
// join token elsewhere would outlive the session, and logs reads run.log there. The runner and its
// container carry the session's name, not the directory's, or two sessions there would replace each other.
func TestProfileFilesStayInSessionDir(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("the profiles run only on Linux x86_64")
	}
	if err := exec.Command("unshare", "-rm", "true").Run(); err != nil {
		t.Skipf("no unprivileged user and mount namespaces: %v", err)
	}
	for _, tc := range []struct{ profile, env, want string }{
		{"k0s", "K0S_TOKEN=t\n", "worker --token-file=%s/k0s-token "},
		{"ghrunner", ghURL + "\n" + ghToken + "\n", " --name sortie-id1 "},
	} {
		t.Run(tc.profile, func(t *testing.T) {
			script, ok := ProfileScript(tc.profile)
			if !ok {
				t.Fatal("no script")
			}
			vars := Vars{ID: "id1", Dir: "~/.sortie/id1", Workdir: "~/work"}
			home, d := sessionHome(t, vars, "", map[string][]byte{
				".sortie/id1/launch.sh": Launch(),
				".sortie/id1/profile":   script,
				".sortie/id1/env":       []byte(tc.env),
			})
			seedBinary(t, home, "k0s", pinnedVersion(t, "profile_k0s.sh", "K0S_VERSION"))
			stub := ghRunnerStubs(t)
			if err := os.WriteFile(filepath.Join(stub, "flock"), []byte("#!/bin/sh\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			// k0s takes a lock in /run/lock, which is private here.
			cmd := exec.Command("unshare", "-rm", "bash", "-c", `mount -t tmpfs tmpfs /run/lock && exec bash "$0" run`, filepath.Join(d, "launch.sh"))
			cmd.Env = []string{"HOME=" + home, "PATH=" + stub + ":/usr/bin:/bin", "SHELL=/bin/true"}
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("launch.sh: %v\n%s", err, out)
			}
			if b, err := os.ReadFile(filepath.Join(d, "exit-code")); err != nil || string(b) != "0\n" {
				t.Errorf("exit-code = %q, %v\n%s", b, err, out)
			}
			if left, err := os.ReadDir(filepath.Join(home, "work")); err != nil || len(left) != 0 {
				t.Errorf("the profile wrote %v into the working directory (%v)", left, err)
			}
			log, _ := os.ReadFile(filepath.Join(d, "run.log"))
			argv, _ := os.ReadFile(filepath.Join(home, "argv"))
			if want := strings.ReplaceAll(tc.want, "%s", d); !strings.Contains(string(log)+string(argv), want) {
				t.Errorf("log %q and podman arguments %q lack %q", log, argv, want)
			}
		})
	}
}

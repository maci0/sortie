//go:build !windows

package remote

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Ctrl-C in the attached pane signals the whole foreground process group. The profile ends, and the
// script must still record its status, keep its last output and release the cloud VM: without them
// wait reports no run and the VM stays up.
func TestInterruptRecordsStatusAndReleases(t *testing.T) {
	machineOnly(t)
	// The workload prints after the signal, so a log pipe that died with it would lose the line.
	const workload = "#!/bin/bash\ntrap 'sleep 0.2; echo cleaned; trap - INT; kill -INT $$' INT\n: > \"$HOME/up\"\nwhile :; do sleep 0.05; done\n"
	for _, tc := range []struct {
		name, image string
		argv        []string
	}{
		{name: "gauntlet", argv: []string{"run.sh"}},
		{name: "profile", argv: []string{"launch.sh", "run"}},
		{name: "profile in an image", argv: []string{"launch.sh", "run"}, image: "img"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vars := Vars{ID: "id1", Dir: "~/.sortie/id1", Workdir: "~/work", Image: tc.image, Cloud: true, Release: "~/.sortie-release"}
			home, d := sessionHome(t, vars, workload, map[string][]byte{
				".sortie/id1/launch.sh":     Launch(),
				".sortie/id1/profile":       []byte(workload),
				".sortie/id1/toolchains.sh": []byte("exit 0\n"),
				// The log pipe is still starting when the signal arrives.
				"stub/tee":    []byte("#!/bin/bash\nuntil [ -e \"$HOME/signalled\" ]; do sleep 0.05; done\nexec /usr/bin/tee \"$@\"\n"),
				"stub/docker": []byte("#!/bin/sh\n[ \"$1\" = info ] || exec \"$HOME/.sortie/id1/profile\"\n"),
				"stub/shell":  []byte("#!/bin/bash\ntrap 'echo shell interrupted' INT\nkill -INT $$\n"),
			})
			out := interruptScript(t, home, append([]string{filepath.Join(d, tc.argv[0])}, tc.argv[1:]...)...)
			assertInterrupted(t, home, d, out)
			if !strings.Contains(out, "cleaned") {
				t.Errorf("output after the interrupt was lost: %q", out)
			}
			if !strings.Contains(out, "shell interrupted") {
				t.Errorf("Ctrl-C is ignored in the shell the pane ends in: %q", out)
			}
		})
	}
}

// Ctrl-C during the toolchain install ends the run there: gauntlet commits and pushes, so it must not
// start after the user interrupted, whether the install dies of the signal or handles it and fails.
func TestInterruptedInstallDoesNotStartGauntlet(t *testing.T) {
	machineOnly(t)
	for name, install := range map[string]string{
		"install dies":   ": > \"$HOME/up\"\nsleep 300\n",
		"install fails":  "trap 'exit 1' INT\n: > \"$HOME/up\"\nwhile :; do sleep 0.05; done\n",
		"install passes": "trap 'exit 0' INT\n: > \"$HOME/up\"\nwhile :; do sleep 0.05; done\n",
	} {
		t.Run(name, func(t *testing.T) {
			vars := Vars{ID: "id1", Dir: "~/.sortie/id1", Workdir: "~/work", Cloud: true, Release: "~/.sortie-release"}
			home, d := sessionHome(t, vars, "#!/bin/sh\n: > \"$HOME/started\"\n", map[string][]byte{
				".sortie/id1/toolchains.sh": []byte(install),
			})
			out := interruptScript(t, home, filepath.Join(d, "run.sh"))
			assertInterrupted(t, home, d, out)
			if _, err := os.Stat(filepath.Join(home, "started")); err == nil {
				t.Error("gauntlet started after the interrupt")
			}
			if strings.Contains(out, "starting gauntlet") || !strings.Contains(out, "interrupted before gauntlet started") {
				t.Errorf("output does not say the run ended before gauntlet: %q", out)
			}
		})
	}
}

// An install that fails by itself is reported and gauntlet still runs and sets the exit status. The
// install gets no terminal on stdin: sudo would run apt on one of its own, and Ctrl-C would end only apt.
func TestFailedInstallStartsGauntlet(t *testing.T) {
	machineOnly(t)
	terminal, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer terminal.Close()
	vars := Vars{ID: "id1", Dir: "~/.sortie/id1", Workdir: "~/work", Cloud: true, Release: "~/.sortie-release"}
	home, d := sessionHome(t, vars, "#!/bin/bash\n[ -t 0 ] && echo gauntlet has the terminal\nexit 7\n", map[string][]byte{
		".sortie/id1/toolchains.sh": []byte("[ -t 0 ] && echo install has the terminal\nexit 1\n"),
	})
	cmd := exec.Command("bash", filepath.Join(d, "run.sh"))
	cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin", "SHELL=/bin/true"}
	cmd.Stdin = terminal
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("run.sh: %v\n%s", err, out)
	}
	if b, err := os.ReadFile(filepath.Join(d, "exit-code")); err != nil || string(b) != "7\n" {
		t.Errorf("exit-code = %q, %v, want gauntlet's 7", b, err)
	}
	for text, want := range map[string]bool{
		"starting gauntlet anyway": true, "gauntlet has the terminal": true, "install has the terminal": false,
	} {
		if strings.Contains(string(out), text) != want {
			t.Errorf("output has %q = %v, want %v:\n%s", text, !want, want, out)
		}
	}
}

// Ctrl-C while the script still writes its running marker to disk must not end it there: the marker stays,
// so nothing starts the run again, and without an exit status or a release the VM stays up.
func TestInterruptedMarkerSyncReleases(t *testing.T) {
	machineOnly(t)
	for name, argv := range map[string][]string{"gauntlet": {"run.sh"}, "profile": {"launch.sh", "run"}} {
		t.Run(name, func(t *testing.T) {
			vars := Vars{ID: "id1", Dir: "~/.sortie/id1", Workdir: "~/work", Cloud: true, Release: "~/.sortie-release"}
			home, d := sessionHome(t, vars, "", map[string][]byte{
				".sortie/id1/launch.sh":     Launch(),
				".sortie/id1/profile":       []byte("#!/bin/sh\nexit 130\n"),
				".sortie/id1/toolchains.sh": []byte("exit 0\n"),
				// The first sync is the marker's.
				"stub/sync":  []byte("#!/bin/bash\n[ -e \"$HOME/up\" ] && exit 0\n: > \"$HOME/up\"\nuntil [ -e \"$HOME/signalled\" ]; do sleep 0.05; done\n"),
				"stub/shell": []byte("#!/bin/sh\n"),
			})
			out := interruptScript(t, home, append([]string{filepath.Join(d, argv[0])}, argv[1:]...)...)
			assertInterrupted(t, home, d, out)
		})
	}
}

// Ctrl-C pressed again while the script writes the exit status to disk must not lose it.
func TestRepeatedInterruptKeepsStatus(t *testing.T) {
	machineOnly(t)
	for name, argv := range map[string][]string{"gauntlet": {"run.sh"}, "profile": {"launch.sh", "run"}} {
		t.Run(name, func(t *testing.T) {
			const workload = "#!/bin/sh\n: > \"$HOME/ended\"\nexit 130\n"
			vars := Vars{ID: "id1", Dir: "~/.sortie/id1", Workdir: "~/work", Cloud: true, Release: "~/.sortie-release"}
			home, d := sessionHome(t, vars, workload, map[string][]byte{
				".sortie/id1/launch.sh":     Launch(),
				".sortie/id1/profile":       []byte(workload),
				".sortie/id1/toolchains.sh": []byte("exit 0\n"),
				// Every sync after the workload gets a Ctrl-C.
				"stub/sync":  []byte("#!/bin/bash\n[ -e \"$HOME/ended\" ] || exit 0\n: > \"$HOME/up\"\nuntil [ -e \"$HOME/signalled\" ]; do sleep 0.05; done\nkill -INT 0\n"),
				"stub/shell": []byte("#!/bin/sh\n"),
			})
			out := interruptScript(t, home, append([]string{filepath.Join(d, argv[0])}, argv[1:]...)...)
			assertInterrupted(t, home, d, out)
			if !strings.Contains(out, "VM release requested") {
				t.Errorf("the release request was cut short: %q", out)
			}
		})
	}
}

// interruptScript runs a session script in its own process group, signals the group as Ctrl-C does once
// the script's child has created ~/up, creates ~/signalled and returns the output after the script ends.
// Commands in ~/stub come first on PATH, and ~/stub/shell is the login shell the script ends in.
func interruptScript(t *testing.T, home string, argv ...string) string {
	t.Helper()
	cmd := exec.Command("bash", argv...)
	cmd.Env = []string{"HOME=" + home, "PATH=" + filepath.Join(home, "stub") + ":/usr/bin:/bin", "SHELL=" + filepath.Join(home, "stub", "shell")}
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = 10 * time.Second
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) })
	waitForFile(t, filepath.Join(home, "up"))
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "signalled"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("%s: %v", argv[0], err)
		}
	case <-time.After(waitLimit):
		t.Fatalf("%s did not end after the interrupt", argv[0])
	}
	return out.String()
}

// assertInterrupted checks the session recorded 130 and asked for the VM's release.
func assertInterrupted(t *testing.T, home, d, out string) {
	t.Helper()
	if b, err := os.ReadFile(filepath.Join(d, "exit-code")); err != nil || string(b) != "130\n" {
		t.Errorf("exit-code = %q, %v, want 130\n%s", b, err, out)
	}
	if _, err := os.Stat(filepath.Join(home, ".sortie-release")); err != nil {
		t.Errorf("VM not released: %v", err)
	}
}

// waitForFile polls for path, failing the test after waitLimit.
func waitForFile(t *testing.T, path string) {
	t.Helper()
	for deadline := time.Now().Add(waitLimit); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(path); err == nil {
			return
		}
	}
	t.Fatalf("%s never appeared", path)
}

// stop and restart end the profile first and the tmux session next, under the session's control lock, and
// keep the machine. A script that sees the profile end in between must not ask for the VM's release: the
// provider would recycle the VM with the files, and with the new run of a restart.
func TestStopKeepsCloudVM(t *testing.T) {
	machineOnly(t)
	if _, err := exec.LookPath("flock"); err != nil {
		t.Skip("no flock")
	}
	for name, stopped := range map[string]bool{"session killed": true, "lock freed": false} {
		t.Run(name, func(t *testing.T) {
			vars := Vars{ID: "id1", Dir: "~/.sortie/id1", Cloud: true, Release: "~/.sortie-release"}
			home, d := sessionHome(t, vars, "", map[string][]byte{
				".sortie/id1/launch.sh": Launch(),
				".sortie/id1/profile":   []byte("#!/bin/sh\nexit 143\n"),
				"stub/flock":            []byte("#!/bin/sh\n: > \"$HOME/waiting\"\nPATH=/usr/bin:/bin exec flock \"$@\"\n"),
				"stub/shell":            []byte("#!/bin/sh\n: > \"$HOME/waiting\"\n"),
			})
			lock := exec.Command("flock", filepath.Join(d, ".control.lock"), "sh", "-c", "echo held; read _")
			free, err := lock.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			held, err := lock.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := lock.Start(); err != nil {
				t.Fatal(err)
			}
			unlock := func() { _ = free.Close(); _ = lock.Wait() }
			defer unlock()
			if _, err := held.Read(make([]byte, 1)); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command("bash", filepath.Join(d, "launch.sh"), "run")
			cmd.Env = []string{"HOME=" + home, "PATH=" + filepath.Join(home, "stub") + ":/usr/bin:/bin", "SHELL=" + filepath.Join(home, "stub", "shell")}
			cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			t.Cleanup(func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) })
			waitForFile(t, filepath.Join(home, "waiting"))
			release := filepath.Join(home, ".sortie-release")
			if _, err := os.Stat(release); err == nil {
				t.Fatal("VM released while a stop holds the control lock")
			}
			if stopped {
				_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGHUP) // as tmux kill-session
			} else {
				unlock()
			}
			select {
			case <-done:
			case <-time.After(waitLimit):
				t.Fatal("launch.sh did not end")
			}
			if _, err := os.Stat(release); (err != nil) != stopped {
				t.Errorf("release file: %v, want it only after a run that no stop ended", err)
			}
		})
	}
}

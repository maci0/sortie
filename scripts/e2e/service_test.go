//go:build darwin || windows

package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"
)

// TestService installs the keepalive service for the current account, so it runs only on a disposable machine
// without one.
func TestService(t *testing.T) {
	if os.Getenv("SORTIE_SERVICE_E2E") != "1" {
		t.Skip("set SORTIE_SERVICE_E2E=1 on a disposable machine to opt in")
	}
	const image = "sortie-service-e2e.exe"
	dir := filepath.Join(t.TempDir(), "with space & 100%")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(dir, image)
	build := exec.CommandContext(t.Context(), "go", "build", "-mod=readonly", "-o", binary, "./cmd/sortie")
	build.Dir = "../.."
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	run := func(name string, args ...string) (string, error) {
		out, err := exec.Command(name, args...).CombinedOutput()
		return string(out), err
	}
	service := func(args ...string) string {
		t.Helper()
		out, err := run(binary, append([]string{"service"}, args...)...)
		if err != nil {
			t.Fatalf("service %v: %v\n%s", args, err, out)
		}
		t.Logf("service %v: %s", args, out)
		return out
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(home, ".local", "state", "sortie", "keepalive.log")
	if runtime.GOOS == "darwin" {
		log = filepath.Join(home, "Library", "Logs", "sortie-keepalive.log")
	}
	t.Cleanup(func() {
		b, err := os.ReadFile(log)
		t.Logf("log %v: %s", err, b)
	})
	logged := func(text string, count int, limit time.Duration) {
		t.Helper()
		for end := time.Now().Add(limit); ; time.Sleep(time.Second) {
			b, _ := os.ReadFile(log)
			if strings.Count(string(b), text) >= count {
				return
			}
			if time.Now().After(end) {
				t.Fatalf("log lacks %q %d times after %s: %s", text, count, limit, b)
			}
		}
	}
	// processes waits until want copies of the service run: a replaced or removed one ends shortly after.
	processes := func(want int) {
		t.Helper()
		for end := time.Now().Add(15 * time.Second); ; time.Sleep(time.Second) {
			var got int
			if runtime.GOOS == "windows" {
				out, err := run("tasklist", "/FO", "CSV", "/FI", "IMAGENAME eq "+image)
				if err != nil {
					t.Fatalf("tasklist: %v %s", err, out)
				}
				got = strings.Count(out, `"`+image+`"`)
			} else {
				out, err := run("ps", "-axww", "-o", "command")
				if err != nil {
					t.Fatalf("ps: %v %s", err, out)
				}
				got = strings.Count(out, image+" service run")
			}
			if got == want {
				return
			}
			if time.Now().After(end) {
				t.Fatalf("%d copies of the service run, want %d", got, want)
			}
		}
	}

	if out := service("status"); !strings.Contains(out, "not installed") {
		t.Fatal("the machine already has the service")
	}
	t.Cleanup(func() { _, _ = run(binary, "service", "uninstall") })
	if out := service("install"); !strings.Contains(out, "service active") {
		t.Error("the service is not active after install")
	}
	logged("polled every 5m0s", 1, 30*time.Second)
	service("install", "--interval=3m")
	logged("polled every 3m0s", 1, 30*time.Second)
	processes(1)

	if runtime.GOOS == "windows" {
		if out, err := run("taskkill", "/F", "/IM", image); err != nil {
			t.Fatalf("kill: %v %s", err, out)
		}
	} else {
		out, _ := run("launchctl", "list", "com.maci0.sortie.keepalive")
		pid := regexp.MustCompile(`"PID" = ([0-9]+);`).FindStringSubmatch(out)
		if pid == nil {
			t.Fatalf("no process: %s", out)
		}
		if out, err := run("kill", "-9", pid[1]); err != nil {
			t.Fatalf("kill: %v %s", err, out)
		}
	}
	logged("polled every 3m0s", 2, 2*time.Minute)

	if out := service("uninstall"); !strings.Contains(out, "not installed") {
		t.Error("still installed")
	}
	processes(0)
}

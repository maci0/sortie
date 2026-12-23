//go:build !windows

package cli

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A closed terminal rolls the launch back, as Ctrl-C does. Under nohup the launch goes on.
func TestLaunchHangup(t *testing.T) {
	const helper = "SORTIE_TEST_HANGUP"
	if os.Getenv(helper) != "" {
		os.Exit(Main("test", []string{"run", "-d", "--backend=provider", "--provider=fake", "--connect-attempts=" + os.Getenv(helper), "shell"}))
	}
	// A child inherits an ignored SIGHUP, as under nohup go test, but not a handled one.
	hangup := make(chan os.Signal, 1)
	signal.Notify(hangup, syscall.SIGHUP)
	defer signal.Stop(hangup)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name, trap, attempts string
		code                 int
	}{
		{"terminal", "", "20", 130},
		{"nohup", "trap '' HUP; ", "2", 1}, // no SSH server answers
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			priv, pub, err := newDeployKey("1207-150000")
			if err != nil {
				t.Fatal(err)
			}
			key, calls := filepath.Join(dir, "key"), filepath.Join(dir, "calls")
			copyTestWrite(t, key, string(priv), 0600)
			hostKey := strings.Join(strings.Fields(pub)[:2], " ")
			copyTestWrite(t, filepath.Join(dir, "sortie-provider-fake"), "#!/bin/sh\necho \"$@\" >>"+calls+"\n"+
				`[ "$1" != provision ] || echo '{"handle":"vm-1","addr":"127.0.0.1:1","user":"u","host_key":"`+hostKey+`"}'`+"\n", 0700)
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			cmd := exec.CommandContext(ctx, "/bin/sh", "-c", tt.trap+`exec "$0" "$@"`, exe, "-test.run=^TestLaunchHangup$")
			cmd.Env = append(os.Environ(), helper+"="+tt.attempts, "HOME="+dir, "XDG_STATE_HOME="+dir, "XDG_CACHE_HOME="+dir, "XDG_CONFIG_HOME="+dir,
				"SORTIE_SSH_KEY="+key, "SSH_AUTH_SOCK=", "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			stderr, err := cmd.StderrPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			var output strings.Builder
			for lines := bufio.NewScanner(stderr); lines.Scan(); {
				output.WriteString(lines.Text() + "\n")
				if strings.Contains(lines.Text(), "connecting to the machine") {
					if err := cmd.Process.Signal(syscall.SIGHUP); err != nil {
						t.Error(err)
					}
				}
			}
			_ = cmd.Wait()
			if code := cmd.ProcessState.ExitCode(); code != tt.code {
				t.Errorf("exit code %d, want %d:\n%s", code, tt.code, output.String())
			}
			if data, err := os.ReadFile(calls); err != nil || string(data) != "provision\nrelease vm-1\n" {
				t.Errorf("provider calls = %q, %v, want the machine released", data, err)
			}
		})
	}
}

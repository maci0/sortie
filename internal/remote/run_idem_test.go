package remote

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestRunScriptRerun checks run.sh independently of its usual tmux launcher.
// Direct retries after ambiguous launches must do nothing, preserving the
// first exit-code without rerunning gauntlet.
func TestRunScriptRerun(t *testing.T) {
	t.Parallel()
	stub := "#!/bin/bash\necho ran >> \"$HOME/calls\"\nexit 0\n"
	vars := Vars{ID: "id7", Dir: "~/.sortie/id7", Workdir: "~/work", Args: []string{"review"}}
	home, d := sessionHome(t, vars, stub, nil)
	run := func() {
		t.Helper()
		if out, err := runRunScript(t, home, d); err != nil {
			t.Fatalf("run.sh: %v\n%s", err, out)
		}
	}
	run()
	if b, _ := os.ReadFile(filepath.Join(home, "calls")); string(b) != "ran\n" {
		t.Fatalf("first run.sh calls=%q, want one gauntlet run", b)
	}
	run()
	if b, _ := os.ReadFile(filepath.Join(home, "calls")); string(b) != "ran\n" {
		t.Errorf("second run.sh re-ran gauntlet: calls=%q, want exactly one run", b)
	}
	if b, _ := os.ReadFile(filepath.Join(d, "exit-code")); string(b) != "0\n" {
		t.Errorf("exit-code after rerun = %q, want untouched %q", b, "0\n")
	}
	// A rerun while the first run is still going is also a no-op: the
	// in-progress marker appears before gauntlet starts.
	if err := os.Remove(filepath.Join(d, "exit-code")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d, "running"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	run()
	if b, _ := os.ReadFile(filepath.Join(home, "calls")); strings.Count(string(b), "ran") != 1 {
		t.Errorf("run.sh re-ran gauntlet during a live run: calls=%q", b)
	}
}

// TestRunScriptNoShellFallback pins the pane-keepalive exec: with SHELL
// unset or stale, run.sh must exec the running bash ($BASH), never $0
// (the script path: re-running it hits the one-shot guard and the pane
// dies over the exit message).
func TestRunScriptNoShellFallback(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script test needs a POSIX shell")
	}
	src, err := os.ReadFile("run.sh")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(src), "${SHELL:-$0}") {
		t.Error("run.sh falls back to $0 (the script path); exec must use $BASH")
	}
	if !strings.Contains(string(src), "${BASH") {
		t.Error("run.sh lacks the $BASH pane-keepalive fallback")
	}
}

func TestRunScriptReleaseMarkerFailure(t *testing.T) {
	vars := Vars{ID: "id7", Dir: "~/.sortie/id7", Workdir: "~/work", Cloud: true, Release: "~/.sortie-release", Args: []string{"review"}}
	files := map[string][]byte{
		".sortie/id7/toolchains.sh": []byte("#!/bin/sh\nexit 0\n"),
		".sortie/id7/bin/sync": []byte(`#!/bin/sh
printf '%s\n' "$*" >> "$HOME/sync.log"
[ "$#" -gt 0 ] && [ "$1" != "$HOME/.sortie-release" ]
`),
	}
	home, d := sessionHome(t, vars, "#!/bin/sh\nexit 0\n", files)
	out, err := runRunScript(t, home, d, "SHELL=/bin/true")
	if err == nil || !strings.Contains(string(out), "failed to record the VM release request") || strings.Contains(string(out), "VM release requested") {
		t.Fatalf("release failure: %v, %s", err, out)
	}
	log, err := os.ReadFile(filepath.Join(home, "sync.log"))
	if err != nil || !strings.HasPrefix(string(log), d+"/running "+d+" "+d+"/.. "+home+"\n"+d+"/.exit-code.tmp.") || !strings.HasSuffix(string(log), "\n"+d+"\n"+home+"/.sortie-release "+home+"\n\n") {
		t.Fatalf("marker syncs: %q, %v", log, err)
	}
}

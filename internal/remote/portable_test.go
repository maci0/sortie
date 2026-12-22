package remote

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
)

// setup.sh must probe the machine architecture/OS instead of hardcoding the
// x86_64-linux Zig index key, and accept a BSD shasum fallback when
// sha256sum is absent. Pinned here because CI runs only on Linux. The
// remote is gated to Linux x86_64 above the Zig probe, so no macOS/aarch64
// key is reachable: the probe fails loudly on anything else rather than
// carrying dead branches.
func TestSetupShPortableProbes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script test needs a POSIX shell")
	}
	src, err := os.ReadFile("setup.sh")
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	for _, banned := range []string{`["x86_64-linux"]`, `"x86_64-linux"`} {
		if strings.Contains(s, banned) {
			t.Errorf("setup.sh hardcodes Zig index key %s; use the uname probe", banned)
		}
	}
	for _, want := range []string{"uname -m", "uname -s", "shasum -a 256"} {
		if !strings.Contains(s, want) {
			t.Errorf("setup.sh lacks portable probe %q", want)
		}
	}
	// Syntax must parse under bash.
	cmd := exec.Command("bash", "-n", "setup.sh")
	cmd.Dir = "."
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("bash -n setup.sh: %v: %s", err, out)
	}
}

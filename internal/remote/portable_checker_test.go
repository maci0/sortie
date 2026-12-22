package remote

import (
	"os"
	"runtime"
	"strings"
	"testing"
)

// setup.sh must not pass GNU-only checker options through its BSD-capable
// sha256 wrapper: `shasum -c --quiet -` exits "unknown option" on stock
// macOS, failing the Zig install there. Pin the portable invocation, and
// the idempotent-rerun guard ahead of the tool probes: a converged retry
// must exit 0 even when PATH lost git/curl since the first launch.
func TestSetupShCheckerPortable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script test needs a POSIX shell")
	}
	src, err := os.ReadFile("setup.sh")
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	if strings.Contains(s, "-c --quiet") {
		t.Error("setup.sh passes GNU --quiet through the shasum fallback; BSD shasum rejects it")
	}
	guard := strings.Index(s, "exit-code")
	probes := strings.Index(s, "for t in git tmux curl")
	if guard < 0 || probes < 0 || guard > probes {
		t.Errorf("setup.sh rerun guard (byte %d) must precede tool probes (byte %d)", guard, probes)
	}
	if !strings.Contains(s, `sha256 -c -`) {
		t.Error("setup.sh checker invocation missing portable form `sha256 -c -`")
	}
	// BSD mktemp requires the Xs at the end of the template; a suffixed
	// template works on GNU mktemp only.
	if strings.Contains(s, "XXXXXX.tar.xz") {
		t.Error("setup.sh mktemp template has a suffix after XXXXXX; BSD mktemp rejects it")
	}
	// The ziglang.org index is remote input: the tarball URL must stay on
	// ziglang.org over https and the shasum must be 64 lowercase hex, or a
	// poisoned entry would steer curl/sha256sum -c/tar wherever it likes.
	for _, want := range []string{"https://ziglang.org/*", "*[!0-9a-f]*"} {
		if !strings.Contains(s, want) {
			t.Errorf("setup.sh lacks index validation %q", want)
		}
	}
}

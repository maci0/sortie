package backend

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// scripts/grok-headscale-forward.sh reads the relay address from a file. The tailcat stub records
// its arguments and ends the script, whose restart loop never returns by itself.
func TestGrokHeadscaleForwardAddress(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the script is bash and the relay is Linux")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not on PATH")
	}
	script, err := filepath.Abs(filepath.Join("..", "..", "scripts", "grok-headscale-forward.sh"))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, address, want string }{
		{"final newline", "100.64.0.1\n", "forward --key=new 100.64.0.1 17080\n"},
		{"no final newline", "100.64.0.1", "forward --key=new 100.64.0.1 17080\n"},
		{"empty file", "", ""},
		{"blank line", "\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			address, calls := filepath.Join(dir, "address"), filepath.Join(dir, "calls")
			if err := os.WriteFile(address, []byte(tc.address), 0o600); err != nil {
				t.Fatal(err)
			}
			writeStub(t, filepath.Join(dir, "tailcat"), "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$CALLS\"\nkill \"$PPID\"\n")
			writeStub(t, filepath.Join(dir, "curl"), "#!/bin/sh\nexit 0\n")
			writeStub(t, filepath.Join(dir, "sleep"), "#!/bin/sh\nexec /bin/sleep 0.1\n")
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, bash, script, filepath.Join(dir, "tailcat"), address)
			cmd.Env = []string{"PATH=" + dir + ":/usr/bin:/bin", "CALLS=" + calls}
			out, err := cmd.CombinedOutput()
			got, _ := os.ReadFile(calls)
			if string(got) != tc.want {
				t.Fatalf("tailcat calls = %q, want %q (%v)\n%s", got, tc.want, err, out)
			}
			if tc.want == "" && !strings.Contains(string(out), "no relay address in "+address) {
				t.Fatalf("output %q does not name the empty address file", out)
			}
		})
	}
}

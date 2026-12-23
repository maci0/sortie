package remote

import (
	"os"
	"path/filepath"
	"testing"
)

// Older zig init templates carry minimum_zig_version commented out. Setup must not install that version
// over the machine's own zig, nor read it beside the real field.
func TestSetupIgnoresCommentedZigVersion(t *testing.T) {
	machineOnly(t)
	const commented = "    //.minimum_zig_version = \"0.11.0\",\n"
	for name, tc := range map[string]struct{ zon, want string }{
		"commented only":       {commented, ""},
		"commented beside set": {commented + "    .minimum_zig_version = \"0.15.1\",\n", "0.15.1"},
	} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			bin := bashStubDir(t, map[string]string{
				"git":  "[ \"$1\" = remote ] && echo https://github.com/o/r.git\nexit 0\n",
				"tmux": "[ \"$1\" != has-session ]\n",
				"curl": "echo \"$*\" >> \"$HOME/downloads\"\nexit 1\n",
			})
			d, setup := setupSession(t, home, bin, "idv", Vars{Repo: "o/r", Branch: "main", Workdir: "~/.sortie/idv/r"})
			work := filepath.Join(d, "r")
			if err := os.MkdirAll(filepath.Join(work, ".git"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(work, "build.zig.zon"), []byte(".{\n"+tc.zon+"}\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			// A version already installed needs no download.
			if tc.want != "" {
				seedBinary(t, home, "zig", tc.want)
			}
			if err := setup(); err != nil {
				t.Errorf("setup.sh: %v", err)
			}
			if b, err := os.ReadFile(filepath.Join(home, "downloads")); err == nil {
				t.Errorf("setup downloaded a commented-out version: %s", b)
			}
			link, _ := os.Readlink(filepath.Join(d, "bin", "zig"))
			want := ""
			if tc.want != "" {
				want = filepath.Join(home, ".sortie", "zig", tc.want, "zig")
			}
			if link != want {
				t.Errorf("session zig -> %q, want %q", link, want)
			}
		})
	}
}

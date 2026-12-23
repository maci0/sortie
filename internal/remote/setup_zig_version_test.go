package remote

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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

// minimum_zig_version is a minimum. Projects that follow Zig's master name a development build, which
// ziglang.org deletes later, and refusing those failed every launch for them.
func TestSetupZigMinimum(t *testing.T) {
	machineOnly(t)
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("jq not on PATH")
	}
	const master = "0.18.0-dev.1936+475c4cee8"
	index := `{"master":{"version":"` + master + `","x86_64-linux":{"tarball":"https://ziglang.org/builds/master","shasum":""}}`
	for _, v := range []string{"0.9.1", "0.14.1", "0.15.2", "0.15.1", "0.17.10", "0.17.0"} {
		index += `,"` + v + `":{"x86_64-linux":{"tarball":"https://ziglang.org/download/` + v + `","shasum":""}}`
	}
	index = strings.ReplaceAll(index, `"shasum":""`, `"shasum":"`+strings.Repeat("0", 64)+`"`) + "}"
	for _, tc := range []struct{ pin, installed, want string }{
		{"0.14.1", "", "download/0.14.1"},
		{"0.15.0", "", "download/0.15.1"},
		{"0.17.0-dev.657+2faf8debf", "", "download/0.17.0"},
		{"0.17.1", "", "download/0.17.10"},
		{"0.17.0-dev.657+2faf8debf", "0.17.0", ""},
		{"0.18.0-dev.5+abc123", "", "builds/master"},
		{"0.18.0-dev.5+abc123", master, ""},
		{"0.19.0-dev.5+abc123", "", "none"},
		{"0.16.0", "", "none"},
		{"master", "", "none"},
		{"0.17.0-dev.1+$(id)", "", "none"},
	} {
		home := t.TempDir()
		bin := bashStubDir(t, map[string]string{
			"git":  "[ \"$1\" = remote ] && echo https://github.com/o/r.git\nexit 0\n",
			"tmux": "[ \"$1\" != has-session ]\n",
			"curl": "for url; do :; done\ncase $url in */index.json) cat \"$HOME/index\" ;; *) echo \"$url\" >> \"$HOME/downloads\"; exit 1 ;; esac\n",
		})
		d, setup := setupSession(t, home, bin, "idm", Vars{Repo: "o/r", Branch: "main", Workdir: "~/.sortie/idm/r"})
		if err := os.MkdirAll(filepath.Join(d, "r", ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		for path, body := range map[string]string{
			filepath.Join(home, "index"):           index,
			filepath.Join(d, "r", "build.zig.zon"): ".{\n    .minimum_zig_version = \"" + tc.pin + "\",\n}\n",
		} {
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if tc.installed != "" {
			seedBinary(t, home, "zig", tc.installed)
		}
		err := setup()
		got, _ := os.ReadFile(filepath.Join(home, "downloads"))
		want := ""
		if tc.want != "" && tc.want != "none" {
			want = "https://ziglang.org/" + tc.want + "\n"
		}
		if string(got) != want || (err == nil) != (tc.installed != "") {
			t.Errorf("pin %s, installed %q: fetched %q, %v, want %q", tc.pin, tc.installed, got, err, want)
		}
		if tc.installed != "" {
			if link, _ := os.Readlink(filepath.Join(d, "bin", "zig")); link != filepath.Join(home, ".sortie", "zig", tc.installed, "zig") {
				t.Errorf("pin %s: session zig -> %q, want the installed %s", tc.pin, link, tc.installed)
			}
		}
	}
}

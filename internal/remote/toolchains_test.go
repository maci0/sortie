package remote

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// toolchainsEnv returns a home, a repo dir and a PATH holding only the host tools toolchains.sh
// uses plus stubs, so a host go or uv cannot stand in for an install.
func toolchainsEnv(t *testing.T, repo, stubs map[string]string) (home, dir, path string) {
	t.Helper()
	home, dir = t.TempDir(), t.TempDir()
	bin := filepath.Join(t.TempDir(), "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, tool := range []string{"bash", "sed", "head", "cut", "awk", "grep", "jq", "sha256sum", "mktemp", "tar", "rm", "ln", "mkdir", "uname", "cat", "install", "env", "git", "chmod", "gzip", "cp", "sort", "tail"} {
		p, err := exec.LookPath(tool)
		if err != nil {
			t.Skipf("%s not installed", tool)
		}
		if err := os.Symlink(p, filepath.Join(bin, tool)); err != nil {
			t.Fatal(err)
		}
	}
	for name, body := range stubs {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for rel, body := range repo {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return home, dir, bin
}

func runToolchains(t *testing.T, home, dir, path string) (string, error) {
	t.Helper()
	script := filepath.Join(t.TempDir(), "toolchains.sh")
	if err := os.WriteFile(script, Toolchains(), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(filepath.Join(path, "bash"), script)
	cmd.Dir = dir
	cmd.Env = []string{"HOME=" + home, "PATH=" + path}
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// A repository's .sortie/install.sh replaces detection: go.mod present, nothing else runs.
func TestToolchainsRunsRepoHook(t *testing.T) {
	t.Parallel()
	home, dir, path := toolchainsEnv(t, map[string]string{
		".sortie/install.sh": "echo hook > \"$HOME/hook\"\n",
		"go.mod":             "module x\n\ngo 1.27.4\n",
	}, map[string]string{"go": "#!/bin/sh\necho \"$@\" >> \"$HOME/go-calls\"\n"})
	if out, err := runToolchains(t, home, dir, path); err != nil {
		t.Fatalf("toolchains.sh: %v\n%s", err, out)
	}
	if b, _ := os.ReadFile(filepath.Join(home, "hook")); string(b) != "hook\n" {
		t.Errorf("hook did not run: %q", b)
	}
	if _, err := os.Stat(filepath.Join(home, "go-calls")); err == nil {
		t.Error("detection ran beside the repository's hook")
	}
}

// A go already on PATH is kept and only warms the module cache; ~/.profile gets the PATH line once
// over two runs.
func TestToolchainsKeepsPresentGo(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("toolchains.sh runs only on Linux x86_64")
	}
	t.Parallel()
	home, dir, path := toolchainsEnv(t, map[string]string{"go.mod": "module x\n\ngo 1.27.4\n"},
		map[string]string{"go": "#!/bin/sh\necho \"$@\" >> \"$HOME/go-calls\"\n"})
	for range 2 {
		if out, err := runToolchains(t, home, dir, path); err != nil {
			t.Fatalf("toolchains.sh: %v\n%s", err, out)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(home, "go-calls")); string(b) != "mod download\nmod download\n" {
		t.Errorf("go calls = %q, want two mod downloads", b)
	}
	profile, _ := os.ReadFile(filepath.Join(home, ".profile"))
	if n := strings.Count(string(profile), "# sortie toolchains"); n != 1 {
		t.Errorf(".profile has the PATH block %d times:\n%s", n, profile)
	}
}

// A download whose digest differs from the publisher's list installs nothing and fails the run,
// naming the tool.
func TestToolchainsRefusesBadChecksum(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("toolchains.sh runs only on Linux x86_64")
	}
	t.Parallel()
	zeros := strings.Repeat("0", 64)
	curl := `#!/bin/bash
out=
while [ $# -gt 0 ]; do case $1 in -o) out=$2; shift 2 ;; -*) shift ;; *) url=$1; shift ;; esac; done
case $url in
  *mode=json*) echo '[{"files":[{"filename":"go1.27.4.linux-amd64.tar.gz","sha256":"` + zeros + `"}]}]' ;;
  *) src=$(mktemp -d); mkdir -p "$src/go/bin"; printf "#!/bin/sh\n" > "$src/go/bin/go"; cp "$src/go/bin/go" "$src/go/bin/gofmt"; tar -czf "$out" -C "$src" go ;;
esac
`
	home, dir, path := toolchainsEnv(t, map[string]string{"go.mod": "module x\n\ngo 1.27.4\n"}, map[string]string{"curl": curl})
	out, err := runToolchains(t, home, dir, path)
	if err == nil || !strings.Contains(out, "toolchains: go FAILED") {
		t.Fatalf("want a go failure, got err=%v:\n%s", err, out)
	}
	if _, err := os.Lstat(filepath.Join(home, ".local", "bin", "go")); err == nil {
		t.Error("go installed despite the checksum mismatch")
	}
}

// go.mod may name only a language version (go 1.22), which any newer Go builds. The newest release is fetched
// then: refusing it left the VM without Go and failed every Build of the repository.
func TestToolchainsGoLanguageVersion(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("toolchains.sh runs only on Linux x86_64")
	}
	t.Parallel()
	const curl = `#!/bin/bash
for url; do :; done
case $url in
  *mode=json*) echo '[{"version":"go1.27.5","stable":true,"files":[]},{"version":"go1.26.12","stable":true,"files":[]}]' ;;
  *) echo "$url" >> "$HOME/downloads"; exit 1 ;;
esac
`
	for mod, want := range map[string]string{
		"module x\n\ngo 1.22\n":                       "go1.27.5",
		"module x\n":                                  "go1.27.5",
		"module x\n\ngo 1.26.1\n":                     "go1.26.1",
		"module x\n\ngo 1.22\n\ntoolchain go1.26.3\n": "go1.26.3",
		// Go before 1.21 reads only two-part versions, so 1.20.5 refuses "go 1.20.5" and there is no 1.20.0.
		"module x\n\ngo 1.20.5\n": "go1.27.5",
		"module x\n\ngo 1.9.0\n":  "go1.27.5",
		"module x\n\ngo 1.21.0\n": "go1.21.0",
	} {
		home, dir, path := toolchainsEnv(t, map[string]string{"go.mod": mod}, map[string]string{"curl": curl})
		out, _ := runToolchains(t, home, dir, path)
		got, _ := os.ReadFile(filepath.Join(home, "downloads"))
		if url := "https://dl.google.com/go/" + want + ".linux-amd64.tar.gz\n"; string(got) != url {
			t.Errorf("%q: fetched %q, want %s%s", mod, got, url, out)
		}
	}
}

// A workspace can have go.work at its root and every go.mod in a subdirectory. No Go was installed for it, and
// nothing said so.
func TestToolchainsGoWorkspace(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("toolchains.sh runs only on Linux x86_64")
	}
	t.Parallel()
	const curl = `#!/bin/bash
for url; do :; done
case $url in
  *mode=json*) echo '[{"version":"go1.27.5","stable":true,"files":[]}]' ;;
  *) echo "$url" >> "$HOME/downloads"; exit 1 ;;
esac
`
	for _, tc := range []struct{ work, mod, want string }{
		{"go 1.26.1\n\nuse ./a\n", "", "go1.26.1"},
		{"go 1.26\n\ntoolchain go1.26.3\n\nuse ./a\n", "", "go1.26.3"},
		{"go 1.22\n\nuse ./a\n", "", "go1.27.5"},
		// The workspace's version is at least that of each of its modules.
		{"go 1.26.1\n\nuse .\n", "module x\n\ngo 1.25.0\n", "go1.26.1"},
	} {
		repo := map[string]string{"go.work": tc.work, "a/go.mod": "module x/a\n\ngo 1.22\n"}
		if tc.mod != "" {
			repo["go.mod"] = tc.mod
		}
		home, dir, path := toolchainsEnv(t, repo, map[string]string{"curl": curl})
		out, _ := runToolchains(t, home, dir, path)
		got, _ := os.ReadFile(filepath.Join(home, "downloads"))
		if url := "https://dl.google.com/go/" + tc.want + ".linux-amd64.tar.gz\n"; string(got) != url {
			t.Errorf("go.work %q, go.mod %q: fetched %q, want %s%s", tc.work, tc.mod, got, url, out)
		}
	}
	// A present go warms the workspace's module cache.
	home, dir, path := toolchainsEnv(t, map[string]string{"go.work": "go 1.26.1\n"},
		map[string]string{"go": "#!/bin/sh\necho \"$@\" >> \"$HOME/go-calls\"\n"})
	if out, err := runToolchains(t, home, dir, path); err != nil {
		t.Errorf("toolchains.sh: %v\n%s", err, out)
	}
	if b, _ := os.ReadFile(filepath.Join(home, "go-calls")); string(b) != "mod download\n" {
		t.Errorf("go calls = %q, want one mod download", b)
	}
}

// A fresh VM's apt has no package lists: shellcheck installs only after apt-get update. Builds
// failed with "Unable to locate package shellcheck" before toolchains.sh refreshed them.
func TestToolchainsUpdatesAptLists(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("toolchains.sh runs only on Linux x86_64")
	}
	t.Parallel()
	apt := "#!/bin/sh\necho \"$*\" >> \"$HOME/apt-calls\"\ncase \"$*\" in *update*) : > \"$HOME/lists\";; *install*) [ -e \"$HOME/lists\" ] || exit 100;; esac\n"
	home, dir, path := toolchainsEnv(t, map[string]string{"x.sh": "true\n"}, map[string]string{
		"sudo":    "#!/bin/sh\n[ \"$1\" = -n ] && shift\nexec \"$@\"\n",
		"apt-get": apt,
	})
	if out, err := exec.Command("git", "-C", dir, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	if out, err := exec.Command("git", "-C", dir, "add", "x.sh").CombinedOutput(); err != nil {
		t.Fatalf("git add: %v %s", err, out)
	}
	if out, err := runToolchains(t, home, dir, path); err != nil {
		t.Fatalf("toolchains.sh: %v\n%s", err, out)
	}
	if b, _ := os.ReadFile(filepath.Join(home, "apt-calls")); !strings.Contains(string(b), "update") {
		t.Errorf("apt calls = %q, want an update before the install", b)
	}
}

func TestBunPin(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("Linux x86_64 only")
	}
	for _, pin := range []string{"1.4.5", "1.4.6", "bad"} {
		home, dir, path := toolchainsEnv(t, map[string]string{".bun-version": pin + "\n", "bun.lock": ""}, map[string]string{
			"bun":  "#!/bin/sh\nif [ \"$1\" = --version ]; then echo 1.4.5; else echo \"$@\"; fi\n",
			"curl": "#!/bin/sh\necho \"$@\" >&2; exit 1\n",
		})
		out, err := runToolchains(t, home, dir, path)
		if (err == nil) != (pin == "1.4.5") || strings.Contains(out, "install --frozen-lockfile") != (pin == "1.4.5") || strings.Contains(out, "/download/bun-v1.4.6/") != (pin == "1.4.6") {
			t.Fatalf("%s: %v %s", pin, err, out)
		}
	}
}

// setup-bun also takes a leading v, a release line and latest. Refusing those failed every Build too.
func TestToolchainsBunReleaseLine(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("toolchains.sh runs only on Linux x86_64")
	}
	t.Parallel()
	const curl = `#!/bin/bash
for url; do :; done
case $url in
  */info/refs*) printf '003f%s refs/%s\n' 1 heads/bun-v1.2.99 2 tags/bun-v1.2.9 3 tags/bun-v1.2.23 4 'tags/bun-v1.2.23^{}' 5 tags/bun-v1.2.30-canary 6 tags/bun-v1.5.0 7 tags/bun-v11.2.0 ;;
  *) echo "$url" >> "$HOME/downloads"; exit 1 ;;
esac
`
	for _, tc := range []struct{ pin, bun, want string }{
		{"v1.4.5\r", "1.4.5", ""},
		{"v1.4.6", "1.4.5", "download/bun-v1.4.6"},
		{"1.4", "1.4.5", ""},
		{"1.2 # for CI", "1.4.5", "download/bun-v1.2.23"},
		{"1.x", "", "download/bun-v1.5.0"},
		{"latest", "1.4.5", ""},
		{"latest", "", "latest/download"},
		{"9", "1.4.5", "none"},
		{"1.4.5/../x", "1.4.5", "none"},
		{"\ufeff1.4.5", "1.4.5", ""},
		{">=1.2", "1.4.5", ""},
		{"^1.2.3", "", "download/bun-v1.5.0"},
		{"~1.2.3", "1.4.5", "download/bun-v1.2.23"},
		{">=12", "1.4.5", "none"},
		{"canary", "1.4.5", "download/canary"},
		{"canary", "1.4.6-canary.1+abc123", ""},
	} {
		stubs := map[string]string{"curl": curl}
		if tc.bun != "" {
			// Like bun, --version leaves out what only --revision shows.
			version, _, _ := strings.Cut(tc.bun, "-")
			stubs["bun"] = "#!/bin/sh\ncase $1 in --version) echo " + version + " ;; --revision) echo " + tc.bun + " ;; esac\n"
		}
		home, dir, path := toolchainsEnv(t, map[string]string{".bun-version": tc.pin + "\n"}, stubs)
		out, err := runToolchains(t, home, dir, path)
		got, _ := os.ReadFile(filepath.Join(home, "downloads"))
		first, _, _ := strings.Cut(string(got), "\n")
		want := ""
		if tc.want != "" && tc.want != "none" {
			want = "https://github.com/oven-sh/bun/releases/" + tc.want + "/bun-linux-x64.zip"
		}
		if first != want || (err == nil) != (tc.want == "") {
			t.Errorf("pin %q, bun %q: fetched %q, %v, want %q\n%s", tc.pin, tc.bun, first, err, want, out)
		}
		if tc.want == "none" && !strings.Contains(out, "got: "+tc.pin) {
			t.Errorf("pin %q is not named in the refusal:\n%s", tc.pin, out)
		}
	}
}

func TestToolchainsKeepsPinnedNode(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("toolchains.sh runs only on Linux x86_64")
	}
	t.Parallel()
	for version, want := range map[string]bool{"v22.11.0": false, "v20.0.0": true} {
		home, dir, path := toolchainsEnv(t, map[string]string{".nvmrc": "v22.11.0\n"}, map[string]string{
			"node": "#!/bin/sh\necho " + version + "\n",
			"curl": "#!/bin/sh\necho \"$@\" >> \"$HOME/downloads\"\nexit 1\n",
		})
		out, err := runToolchains(t, home, dir, path)
		_, statErr := os.Stat(filepath.Join(home, "downloads"))
		if downloaded := statErr == nil; downloaded != want || (err != nil) != want {
			t.Errorf("node %s: downloaded = %v, %v\n%s", version, downloaded, err, out)
		}
	}
}

// A pin often names a release line, not one release. A present node of that line is kept, else the line's
// newest release is fetched. Refusing the pin failed every Build of the repository.
func TestToolchainsNodeReleaseLine(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("toolchains.sh runs only on Linux x86_64")
	}
	t.Parallel()
	const curl = `#!/bin/bash
for url; do :; done
case $url in
  */index.json) echo '[{"version":"v27.0.0-alpha.0.5.0","lts":false},{"version":"v26.2.0","lts":false},{"version":"v24.12.0","lts":"Krypton"},{"version":"v22.21.0","lts":"Jod"},{"version":"v22.11.0","lts":"Jod"},{"version":"v22.1.0","lts":false}]' ;;
  *) echo "$url" >> "$HOME/downloads"; exit 1 ;;
esac
`
	for _, tc := range []struct{ pin, node, want string }{
		{"22", "v22.11.0", ""},
		{"v22", "v22.11.0", ""},
		{"22.11", "v22.11.0", ""},
		{"22.1", "v22.11.0", "v22.1.0"},
		{"22", "", "v22.21.0"},
		{"24", "v22.11.0", "v24.12.0"},
		{"lts/*", "v22.11.0", "v24.12.0"},
		{"lts/jod", "", "v22.21.0"},
		{"node", "v22.11.0", "v26.2.0"},
		{"lts/*", "v24.12.0", ""},
		{"node", "v26.2.0", ""},
		{"99", "v22.11.0", "none"},
		{"lts/nosuch", "v22.11.0", "none"},
		{"../22", "v22.11.0", "none"},
		// nvm skips comments, blank lines, blank space and settings.
		{"# latest lts version\r\n\r\nlts/*\r", "v22.11.0", "v24.12.0"},
		{"22.11.0 # as in CI", "v22.11.0", ""},
		{"  v22\t", "v22.11.0", ""},
		{"NVM_NODEJS_ORG_MIRROR=https://example.com\n22.1.0", "v22.11.0", "v22.1.0"},
		// setup-node and fnm take these too.
		{"22.x", "v22.11.0", ""},
		{"v24.x.x", "v22.11.0", "v24.12.0"},
		{"latest", "v22.11.0", "v26.2.0"},
		{"lts-latest", "v22.11.0", "v24.12.0"},
		{"lts-jod", "", "v22.21.0"},
		{"current", "v22.11.0", "v26.2.0"},
		{"jod", "", "v22.21.0"},
		{"\ufeff22", "v22.11.0", ""},
		{">=20", "v22.11.0", ""},
		{">=20 <23", "", "v22.21.0"},
		{"^22.12.0", "v22.11.0", "v22.21.0"},
		{"~22.11.0 || ^24", "", "v24.12.0"},
		{">=27", "v22.11.0", "none"},
		{"22.11.0-rc.1", "v22.11.0", "none"},
	} {
		stubs := map[string]string{"curl": curl}
		if tc.node != "" {
			stubs["node"] = "#!/bin/sh\necho " + tc.node + "\n"
		}
		home, dir, path := toolchainsEnv(t, map[string]string{".nvmrc": tc.pin + "\n"}, stubs)
		out, err := runToolchains(t, home, dir, path)
		got, _ := os.ReadFile(filepath.Join(home, "downloads"))
		first, _, _ := strings.Cut(string(got), "\n")
		switch tc.want {
		case "":
			if err != nil || first != "" {
				t.Errorf("pin %s, node %s: fetched %q, %v, want the present node kept\n%s", tc.pin, tc.node, first, err, out)
			}
		case "none":
			if err == nil || first != "" || !strings.Contains(out, "got: "+tc.pin) {
				t.Errorf("pin %s: fetched %q, %v, want it refused by name\n%s", tc.pin, first, err, out)
			}
		default:
			if want := "https://nodejs.org/dist/" + tc.want + "/node-" + tc.want + "-linux-x64.tar.xz"; first != want {
				t.Errorf("pin %s, node %q: fetched %q, want %s\n%s", tc.pin, tc.node, first, want, out)
			}
		}
	}
}

// A Grok Build pipes the script into bash, and npm and bun hand their input to the repository's own install
// scripts. One that reads it took the rest of the script: later tools were skipped and the Build passed.
func TestToolchainsPipedStepReadsNoScript(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("toolchains.sh runs only on Linux x86_64")
	}
	t.Parallel()
	for name, repo := range map[string]map[string]string{
		"step": {"package-lock.json": "{}", "Cargo.toml": "[package]\n"},
		"hook": {".sortie/install.sh": "cat > \"$HOME/input\"\n"},
	} {
		home, dir, path := toolchainsEnv(t, repo, map[string]string{
			"npm":    "#!/bin/sh\ncat > \"$HOME/input\"\n",
			"rustup": "#!/bin/sh\n",
			"cargo":  "#!/bin/sh\n: > \"$HOME/later-step\"\nexit 1\n",
		})
		cmd := exec.Command(filepath.Join(path, "bash"))
		cmd.Dir = dir
		cmd.Env = []string{"HOME=" + home, "PATH=" + path}
		cmd.Stdin = bytes.NewReader(Toolchains())
		out, err := cmd.CombinedOutput()
		if input, readErr := os.ReadFile(filepath.Join(home, "input")); readErr != nil || len(input) > 0 {
			t.Errorf("%s: the install read %d bytes of the script, %v", name, len(input), readErr)
		}
		if name == "hook" {
			if err != nil {
				t.Errorf("hook: %v\n%s", err, out)
			}
			continue
		}
		if _, statErr := os.Stat(filepath.Join(home, "later-step")); statErr != nil || err == nil {
			t.Errorf("the step after npm: %v, exit %v, want it run and its failure reported\n%s", statErr, err, out)
		}
	}
}

// A repository whose files name no channel or path pins no toolchain: rustup needs a default then, or
// every cargo call fails.
func TestToolchainsRustDefault(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("toolchains.sh runs only on Linux x86_64")
	}
	t.Parallel()
	// Stands in for rustup-init: installs a cargo that, like rustup's, needs a pin or a default.
	init := `#!/bin/bash
while [ $# -gt 0 ]; do [ "$1" = --default-toolchain ] && default=$2; shift; done
mkdir -p "$HOME/.cargo/bin"
printf '#!/bin/bash\ngrep -qs 1.90.0 rust-toolchain rust-toolchain.toml || [ %s != none ] || { echo "no default is configured" >&2; exit 1; }\n' "$default" > "$HOME/.cargo/bin/cargo"
chmod +x "$HOME/.cargo/bin/cargo"
echo "$default" > "$HOME/default"
`
	curl := `#!/bin/bash
out=/dev/stdout
while [ $# -gt 0 ]; do case $1 in -o) out=$2; shift 2 ;; --proto | --proto-redir | --connect-timeout | --speed-*) shift 2 ;; -*) shift ;; *) url=$1; shift ;; esac; done
case $url in
  */rustup-init) cat "$HOME/rustup-init" > "$out" ;;
  */rustup-init.sha256) sha256sum "$HOME/rustup-init" ;;
  *) exit 1 ;;
esac
`
	for _, tc := range []struct{ file, body, want string }{
		{"", "", "stable"},
		{"rust-toolchain", "1.90.0\n", "none"},
		{"rust-toolchain", "[toolchain]\nchannel = \"1.90.0\"\n", "none"},
		{"rust-toolchain.toml", "[toolchain]\nchannel = \"1.90.0\"\n", "none"},
		{"rust-toolchain.toml", "[toolchain]\ncomponents = [\n  \"clippy\",\n]\n", "stable"},
	} {
		repo := map[string]string{"Cargo.toml": "[package]\n"}
		if tc.file != "" {
			repo[tc.file] = tc.body
		}
		home, dir, path := toolchainsEnv(t, repo, map[string]string{"curl": curl})
		if err := os.WriteFile(filepath.Join(home, "rustup-init"), []byte(init), 0o755); err != nil {
			t.Fatal(err)
		}
		out, err := runToolchains(t, home, dir, path)
		if err != nil {
			t.Errorf("%s %q: %v\n%s", tc.file, tc.body, err, out)
		}
		if b, _ := os.ReadFile(filepath.Join(home, "default")); string(b) != tc.want+"\n" {
			t.Errorf("%s %q: rustup-init got default toolchain %q, want %s", tc.file, tc.body, b, tc.want)
		}
	}
}

// A repository can pin Rust at its root and keep its crates in subdirectories. cargo fetch finds no manifest
// there, and its failure failed every Build of that repository. The pin still installs.
func TestToolchainsRustPinWithoutManifest(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("toolchains.sh runs only on Linux x86_64")
	}
	t.Parallel()
	for _, pin := range []string{"rust-toolchain", "rust-toolchain.toml"} {
		home, dir, path := toolchainsEnv(t, map[string]string{
			pin:               "[toolchain]\nchannel = \"1.90.0\"\n",
			"core/Cargo.toml": "[package]\n",
		}, map[string]string{
			"rustup": "#!/bin/sh\n",
			// Like rustup's proxy: any call installs the pin first.
			"cargo": "#!/bin/sh\n: > \"$HOME/pin-installed\"\n[ \"$1\" != fetch ] || [ -f Cargo.toml ] || { echo 'could not find Cargo.toml' >&2; exit 101; }\n",
		})
		if out, err := runToolchains(t, home, dir, path); err != nil {
			t.Errorf("%s: %v\n%s", pin, err, out)
		}
		if _, err := os.Stat(filepath.Join(home, "pin-installed")); err != nil {
			t.Errorf("%s: the pinned toolchain was not installed: %v", pin, err)
		}
	}
}

// uv refuses every command in a repository whose required-version it does not meet. The newest uv was installed
// whatever the repository required, and a present uv kept.
func TestToolchainsUvRequiredVersion(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("toolchains.sh runs only on Linux x86_64")
	}
	t.Parallel()
	const curl = `#!/bin/bash
for url; do :; done
case $url in
  */info/refs*) printf '003f%s refs/%s\n' 1 heads/0.9.99 2 tags/0.4.30 3 tags/0.8.2 4 tags/0.8.24 5 'tags/0.8.24^{}' 6 tags/0.9.5 7 tags/0.9.10 8 tags/0.14.0 9 tags/v0.0.5 ;;
  *) echo "$url" >> "$HOME/downloads"; exit 1 ;;
esac
`
	tool := func(spec string) string {
		return "[tool.black]\nrequired-version = \"24\"\n\n[tool.uv]\npackage = false\nrequired-version = \"" + spec + "\"\n\n[tool.ruff]\nrequired-version = \"1\"\n"
	}
	for _, tc := range []struct{ pyproject, toml, uv, want string }{
		{"", "", "", "latest/download"},
		{"", "", "0.4.30", ""},
		{"[tool.black]\nrequired-version = \"24\"\n", "", "0.4.30", ""},
		{tool("==0.9.5"), "", "", "download/0.9.5"},
		{tool("==0.9.5"), "", "0.14.0", "download/0.9.5"},
		{tool("==0.9.5"), "", "0.9.5", ""},
		{tool("0.9.5"), "", "0.14.0", "download/0.9.5"},
		{tool(">=0.5.0"), "", "0.4.30", "download/0.14.0"},
		{tool(">=0.5.0"), "", "0.9.5", ""},
		{tool("~=0.8.0"), "", "0.14.0", "download/0.8.24"},
		{tool("~=0.8"), "", "", "download/0.14.0"},
		{tool(">= 0.5, <0.9"), "", "0.14.0", "download/0.8.24"},
		{tool(">=0.5,!=0.14.0"), "", "0.14.0", "download/0.9.10"},
		{tool("==0.8.*"), "", "0.14.0", "download/0.8.24"},
		{strings.ReplaceAll(tool("==0.9.5"), "\n", "\r\n"), "", "0.14.0", "download/0.9.5"},
		// uv.toml replaces the [tool.uv] table beside it.
		{tool("==0.9.5"), "required-version = '==0.8.2'", "0.9.5", "download/0.8.2"},
		{tool("==0.9.5"), "offline = false\n", "0.14.0", ""},
		// No release meets it: the latest uv names the mismatch itself.
		{tool("==0.99.0"), "", "", "latest/download"},
	} {
		repo := map[string]string{"pyproject.toml": "[project]\nname = \"x\"\n\n" + tc.pyproject}
		if tc.toml != "" {
			repo["uv.toml"] = tc.toml
		}
		stubs := map[string]string{"curl": curl}
		if tc.uv != "" {
			stubs["uv"] = "#!/bin/sh\necho 'uv " + tc.uv + " (x86_64-unknown-linux-gnu)'\n"
		}
		home, dir, path := toolchainsEnv(t, repo, stubs)
		out, err := runToolchains(t, home, dir, path)
		got, _ := os.ReadFile(filepath.Join(home, "downloads"))
		first, _, _ := strings.Cut(string(got), "\n")
		want := ""
		if tc.want != "" {
			want = "https://github.com/astral-sh/uv/releases/" + tc.want + "/uv-x86_64-unknown-linux-gnu.tar.gz"
		}
		if first != want || (err == nil) != (tc.want == "") {
			t.Errorf("pyproject %q, uv.toml %q, uv %q: fetched %q, %v, want %q\n%s", tc.pyproject, tc.toml, tc.uv, first, err, want, out)
		}
	}
}

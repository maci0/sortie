package remote

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestSetupZigTarGate drives the real setup.sh Zig block end-to-end (stub
// git/tmux, stub curl serving a crafted tarball + index) and proves the
// pre-extraction listing gate: a good tarball (including the internal
// relative symlinks a real Zig tarball carries) installs, while tarballs
// with a ../ member, an escaping symlink or an absolute symlink target are
// refused before extraction and nothing escapes the staging dir. The installed
// tree is compared entry by entry against an independent extraction of the same
// archive, with a working xz and a failing one (the -J fallback). With a
// working xz it also counts decompression: one `xz -dc` and no tar pass with
// -J, which a build reading the .tar.xz on every pass fails even though it
// installs the same tree.
func TestSetupZigTarGate(t *testing.T) {
	machineOnly(t)
	if runtime.GOOS == "windows" {
		t.Skip("shell script test needs a POSIX shell")
	}
	for _, tool := range []string{"bash", "tar", "xz", "jq", "sha256sum"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not on PATH", tool)
		}
	}
	// Resolved before setup.sh runs with a PATH of stubs: the counting wrappers
	// below hand the work to the real tools.
	realXZ, err := exec.LookPath("xz")
	if err != nil {
		t.Skipf("xz not on PATH: %v", err)
	}
	realTar, err := exec.LookPath("tar")
	if err != nil {
		t.Skipf("tar not on PATH: %v", err)
	}
	type member struct {
		name string
		typ  byte
		link string
		body string
	}
	top := "zig-linux-x86_64-0.13.0"
	good := []member{
		{top + "/", tar.TypeDir, "", ""},
		{top + "/zig", tar.TypeReg, "", "#!/bin/sh\necho zig\n"},
		{top + "/lib/libzig.a", tar.TypeReg, "", "lib\n"},
		{top + "/lib/zig-link", tar.TypeSymlink, "libzig.a", ""},
		{top + "/sub/up", tar.TypeSymlink, "../lib/libzig.a", ""},
	}
	evilLink := []member{
		{top + "/", tar.TypeDir, "", ""},
		{top + "/zig", tar.TypeReg, "", "x\n"},
		{top + "/evil", tar.TypeSymlink, "../../../outside", ""},
		{top + "/evil/victim.txt", tar.TypeReg, "", "PWNED\n"},
	}
	evilPath := []member{
		{top + "/", tar.TypeDir, "", ""},
		{top + "/zig", tar.TypeReg, "", "x\n"},
		{"../outside/victim.txt", tar.TypeReg, "", "PWNED\n"},
	}
	evilAbs := []member{
		{top + "/", tar.TypeDir, "", ""},
		{top + "/zig", tar.TypeReg, "", "x\n"},
		{top + "/abs", tar.TypeSymlink, "/etc", ""},
	}
	evilHardlink := []member{
		{top + "/", tar.TypeDir, "", ""},
		{top + "/zig", tar.TypeReg, "", "x\n"},
		{top + "/hard", tar.TypeLink, "../../outside/victim.txt", ""},
	}
	evilDotLink := []member{
		{top + "/", tar.TypeDir, "", ""},
		{top + "/zig", tar.TypeReg, "", "x\n"},
		{top + "/./././evil", tar.TypeSymlink, "../../../outside", ""},
	}
	// setup.sh un-xz's the tarball once with `xz -dc`, so it must be xz.
	// github.com/klauspost/compress is not a dependency and python3 xz would
	// couple CI to it, so use the system xz binary (skipped above if absent).
	buildXZ := func(t *testing.T, members []member) (tarPath, plainPath, sha string) {
		t.Helper()
		dir := t.TempDir()
		tarPath = filepath.Join(dir, "zig.tar.xz")
		plain := filepath.Join(dir, "zig.tar")
		f, err := os.Create(plain)
		if err != nil {
			t.Fatal(err)
		}
		tw := tar.NewWriter(f)
		for _, m := range members {
			hdr := &tar.Header{Name: m.name, Typeflag: m.typ, Linkname: m.link, Mode: 0o755}
			if m.typ == tar.TypeReg {
				hdr.Size = int64(len(m.body))
			}
			if err := tw.WriteHeader(hdr); err != nil {
				t.Fatal(err)
			}
			if m.typ == tar.TypeReg {
				if _, err := tw.Write([]byte(m.body)); err != nil {
					t.Fatal(err)
				}
			}
		}
		if err := tw.Close(); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		out, err := exec.Command("xz", "-kf", plain).CombinedOutput()
		if err != nil {
			t.Fatalf("xz: %v\n%s", err, out)
		}
		// xz -k keeps plain; setup.sh expects the .tar.xz path.
		if err := os.Rename(plain+".xz", tarPath); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(tarPath)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(b)
		return tarPath, plain, hex.EncodeToString(sum[:])
	}
	runCase := func(t *testing.T, name string, members []member, wantOK, xzFails, countPasses bool) {
		t.Helper()
		tarPath, plain, sha := buildXZ(t, members)
		home := t.TempDir()
		d := filepath.Join(home, ".sortie", "idz")
		outside := filepath.Join(home, "outside")
		if err := os.MkdirAll(outside, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(outside, "victim.txt"), []byte("original\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(d, "bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		work := filepath.Join(home, ".sortie", "idz", "r")
		if err := os.MkdirAll(work, 0o755); err != nil {
			t.Fatal(err)
		}
		gitStub := "#!/bin/bash\necho \"git $*\" >> \"$HOME/calls\"\ncase \"$1\" in\n remote) if [ \"$2\" = get-url ]; then echo \"https://github.com/o/r.git\"; fi ;;\nesac\nexit 0\n"
		tmuxStub := "#!/bin/bash\necho \"tmux $*\" >> \"$HOME/calls\"\nif [ \"$1\" = has-session ]; then exit 1; fi\nexit 0\n"
		// curl stub: index fetch prints JSON naming the crafted tarball;
		// tarball fetch copies it. The URL in the index is the https
		// ziglang.org form setup.sh requires; the stub ignores host.
		curlStub := fmt.Sprintf(`#!/bin/bash
for a in "$@"; do case "$a" in -o) out=1;; https://ziglang.org/download/index.json) mode=index;; esac; done
if [ "$mode" = index ]; then
  printf '{"0.13.0":{"x86_64-linux":{"tarball":"https://ziglang.org/download/0.13.0/t.tar.xz","shasum":"%s"}}}'
  exit 0
fi
prev=""
for a in "$@"; do if [ "$prev" = -o ]; then cp %q "$a"; fi; prev="$a"; done
exit 0
`, sha, tarPath)
		// sha256sum must consume stdin: setup pipes the check line into
		// `sha256 -c -`; a stub that exits without reading can SIGPIPE the
		// echo under pipefail and kill setup before the gate, flakily.
		okStub := "#!/bin/bash\ncat >/dev/null\nexit 0\n"
		// build.zig.zon lives in $WORKDIR (setup cd's there before the Zig block).
		if err := os.WriteFile(filepath.Join(work, "build.zig.zon"), []byte(`.minimum_zig_version = "0.13.0",`), 0o644); err != nil {
			t.Fatal(err)
		}
		stubs := map[string]string{
			"bin/git": gitStub, "bin/tmux": tmuxStub, "bin/curl": curlStub,
			"bin/sha256sum": okStub,
		}
		if xzFails {
			// Fail the spool command while allowing GNU tar to invoke xz itself.
			stubs["bin/xz"] = "#!/bin/sh\n[ \"$1\" = -dc ] && exit 1\nexec " + Quote(realXZ) + " \"$@\"\n"
		}
		if countPasses {
			// Log every decompression and hand it to the real tool: the install
			// may un-xz the tarball once and must not leave tar to decompress it
			// again on each of its three passes.
			stubs["bin/xz"] = fmt.Sprintf("#!/bin/bash\necho \"$*\" >> \"$HOME/xz-calls\"\nexec %q \"$@\"\n", realXZ)
			stubs["bin/tar"] = fmt.Sprintf("#!/bin/bash\necho \"$*\" >> \"$HOME/tar-calls\"\nexec %q \"$@\"\n", realTar)
		}
		for fileName, body := range stubs {
			if err := os.WriteFile(filepath.Join(d, fileName), []byte(body), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(d, "setup.sh"), Setup(), 0o755); err != nil {
			t.Fatal(err)
		}
		// Workdir keeps its .git so setup skips cloning (the git stub only
		// echoes).
		if err := os.MkdirAll(filepath.Join(work, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		vars := Vars{ID: "idz", Dir: d, Repo: "o/r", Branch: "main", Workdir: "~/.sortie/idz/r"}
		if err := os.WriteFile(filepath.Join(d, "vars"), vars.Render(), 0o600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("bash", filepath.Join(d, "setup.sh"))
		cmd.Env = []string{
			"HOME=" + home,
			"PATH=" + filepath.Join(d, "bin") + ":/usr/bin:/bin",
		}
		out, err := cmd.CombinedOutput()
		victim, _ := os.ReadFile(filepath.Join(outside, "victim.txt"))
		if string(victim) != "original\n" {
			t.Fatalf("%s: victim.txt escaped: %q\nsetup: %s", name, victim, out)
		}
		if wantOK {
			if err != nil {
				t.Fatalf("%s: setup.sh failed, want install:\n%s", name, out)
			}
			zigDir := filepath.Join(home, ".sortie", "zig", "0.13.0")
			if _, serr := os.Stat(filepath.Join(zigDir, "zig")); serr != nil {
				t.Fatalf("%s: zig not installed: %v\nsetup: %s", name, serr, out)
			}
			if left, _ := filepath.Glob(filepath.Join(d, "zig-*")); len(left) != 0 {
				t.Errorf("%s: install left temp files in the session dir: %v", name, left)
			}
			if left, _ := filepath.Glob(filepath.Join(home, ".sortie", "zig", ".raw-*")); len(left) != 0 {
				t.Errorf("%s: install left the un-xz'd spool behind: %v", name, left)
			}
			// The un-xz'd spool (or the -J fallback) must feed tar the same tree:
			// extract the same members from the plain archive independently and
			// compare every entry, its bytes and its link target.
			ref := t.TempDir()
			if rout, rerr := exec.Command("tar", "-xf", plain, "-C", ref, "--strip-components=1",
				"--no-same-owner", "--no-same-permissions").CombinedOutput(); rerr != nil {
				t.Fatalf("%s: reference extraction: %v\n%s", name, rerr, rout)
			}
			if diff := treeDiff(ref, zigDir); diff != "" {
				t.Errorf("%s: installed tree differs from the archive:\n%s", name, diff)
			}
			if xzFails && !strings.Contains(string(out), "unpacking the Zig tarball with tar -J") {
				t.Errorf("%s: the failing xz stub did not reach the -J fallback:\n%s", name, out)
			}
			if countPasses {
				// The archive is un-xz'd once and each tar pass reads the plain
				// file. A build that leaves tar to decompress installs the same
				// tree and fails nothing else.
				xzCalls := callLines(t, filepath.Join(home, "xz-calls"))
				if len(xzCalls) != 1 || !strings.HasPrefix(xzCalls[0], "-dc") {
					t.Errorf("%s: xz ran %q, want one -dc pass over the tarball", name, xzCalls)
				}
				for _, call := range callLines(t, filepath.Join(home, "tar-calls")) {
					flags, _, _ := strings.Cut(call, " ")
					if strings.Contains(flags, "J") {
						t.Errorf("%s: tar pass %q decompresses the tarball again", name, call)
					}
				}
			}
			return
		}
		if err == nil {
			t.Fatalf("%s: setup.sh succeeded, want gate refusal:\n%s", name, out)
		}
		if _, serr := os.Stat(filepath.Join(home, ".sortie", "zig", "0.13.0", "zig")); serr == nil {
			t.Errorf("%s: zig published despite gate refusal", name)
		}
		if !strings.Contains(string(out), "unsafe entry") && !strings.Contains(string(out), "escaping link") {
			t.Errorf("%s: refusal did not name the gate:\n%s", name, out)
		}
	}
	runCase(t, "good", good, true, false, true)
	runCase(t, "good-spool-failure", good, true, true, false)
	runCase(t, "evil-link", evilLink, false, false, false)
	runCase(t, "evil-path", evilPath, false, false, false)
	runCase(t, "evil-abslink", evilAbs, false, false, false)
	runCase(t, "evil-hardlink", evilHardlink, false, false, false)
	runCase(t, "evil-dot-link", evilDotLink, false, false, false)
}

// callLines is what a counting stub logged, one entry per invocation. A missing
// log means the tool never ran, which is the count's business, not a read error.
func callLines(t *testing.T, path string) []string {
	t.Helper()
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
}

// treeDiff compares two extracted trees by relative path: the same entries, the same bytes
// for a file and the same target for a symlink. Empty when equal.
func treeDiff(want, got string) string {
	var diffs []string
	seen := map[string]bool{}
	walk := func(root string, wantSide bool) error {
		return filepath.Walk(root, func(p string, fi os.FileInfo, err error) error {
			if err != nil {
				return err
			}
			rel, rerr := filepath.Rel(root, p)
			if rerr != nil {
				return rerr
			}
			if rel == "." {
				return nil
			}
			if !wantSide {
				if !seen[rel] {
					diffs = append(diffs, rel+": unexpected")
				}
				return nil
			}
			seen[rel] = true
			other := filepath.Join(got, rel)
			gfi, gerr := os.Lstat(other)
			if gerr != nil {
				diffs = append(diffs, rel+": missing")
				return nil
			}
			if fi.IsDir() != gfi.IsDir() || (fi.Mode()&os.ModeSymlink != 0) != (gfi.Mode()&os.ModeSymlink != 0) {
				diffs = append(diffs, rel+": type differs")
				return nil
			}
			if fi.Mode()&os.ModeSymlink != 0 {
				wantLink, lerr := os.Readlink(p)
				gotLink, gerr := os.Readlink(other)
				if lerr != nil || gerr != nil || wantLink != gotLink {
					diffs = append(diffs, fmt.Sprintf("%s: link %q, got %q", rel, wantLink, gotLink))
				}
				return nil
			}
			if !fi.Mode().IsRegular() {
				return nil
			}
			wantBody, berr := os.ReadFile(p)
			gotBody, gerr := os.ReadFile(other)
			if berr != nil || gerr != nil || !bytes.Equal(wantBody, gotBody) {
				diffs = append(diffs, fmt.Sprintf("%s: %d bytes, got %d", rel, len(wantBody), len(gotBody)))
			}
			return nil
		})
	}
	if err := walk(want, true); err != nil {
		return fmt.Sprintf("walk %s: %v", want, err)
	}
	if err := walk(got, false); err != nil {
		return fmt.Sprintf("walk %s: %v", got, err)
	}
	return strings.Join(diffs, "\n")
}

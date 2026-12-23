package gitrepo

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// FuzzDriverOverrides fuzzes the git config-listing parser behind
// driverOverrides. The listing comes from a crafted repo's local config
// (filter.<name>.clean, diff.<name>.textconv, merge.<name>.driver name shell
// commands git runs on status/diff/add), so every dangerous local entry must
// yield a concrete neutral pin with the subsection's exact spelling (git
// subsection names are case-sensitive and may contain dots: filter.a.b.clean
// is driver "a.b"), and no pin may be invented for a non-local scope or an
// unknown family/suffix.
// Pins are `-c family.name.suffix=<neutral>` argv pairs, except names
// containing "=" (filter.a=b.clean), which a -c key cannot express (git
// splits at the first "=") and which pin through the GIT_CONFIG env tier.
func FuzzDriverOverrides(f *testing.F) {
	f.Setenv("GIT_CONFIG_GLOBAL", os.DevNull) // the user's own core.sshCommand is an override too
	f.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, c := range [][]string{
		{"filter.EvilDrv.clean", "evil-cmd"},
		{"filter.evil.smudge", "evil-cmd"},
		{"diff.MyDiff.textconv", "evil-cmd"},
		{"diff.MyDiff.command", "evil-cmd"},
		{"merge.mymerge.driver", "evil-cmd"},
		{"filter.a.b.clean", "evil-cmd"},
		{"filter.a=b.clean", "evil-cmd"},
		{"diff.a.b.c.textconv", "evil-cmd"},
		{"filter.lfs.process", "evil-cmd"},
		{"filter.lfs.process", "git-lfs filter-process"},
		{"filter.lfs.process", "git-lfs filter-process; evil-cmd"},
		{"lfs.extension.evil.clean", "evil-cmd"},
		{"lfs.CustomTransfer.evil.path", "evil-cmd"},
		{"lfs.CustomTransfer.evil.args", "; evil-cmd"},
		{"lfs.storage", "/evil"},
		{"foo.bar", "x\nlfs.extension.evil.clean=evil-cmd\nlfs.storage=/evil"},
		{"lfs.extension.evil.clean=evil-cmd .foo", "x"},
		{"lfs.extension.a=b.clean", "evil-cmd"},
		{"remote.evil.vcs", "x/evil"},
		{"remote.evil.vcs", "hg"},
		{"remote.evil.uploadpack", "evil-cmd"},
		{"remote.evil.proxy", "http://evil"},
		{"alias.remote-evil", "!evil-cmd"},
		{"alias.remote-Evil.command", "!evil-cmd"},
		{"http.cookieFile", "/evil"},
		{"http.https://h/a=b.saveCookies", "true"},
		{"http.https://h/a=b.sslVerify", "false"},
		{"credential.https://h/a=b.helper", "evil-cmd"},
		{"credential.protectProtocol", "false"},
		{"credential.username", "me"},
		{"credential.trace", "/evil"},
		{"trace2.normalTarget", "/evil"},
		{"http.extraHeader", "Authorization: Basic eA=="},
		{"core.attributesFile", "/evil"},
		{"filter.evil.required", "true"},
		{"filter.evil.clean", ""},
		{"core.fsmonitor", "evil-cmd"},
		{"FILTER.Upper.CLEAN", "evil-cmd"},
		{"filter.-evil.clean", "evil-cmd"},
		{"filter..clean", "evil-cmd"},
		{"filter.a..clean", "evil-cmd"},
		{"filter.evil", "evil-cmd"},
		{"filter.evil.clean.extra", "evil-cmd"},
	} {
		f.Add(c[0], c[1])
	}
	f.Fuzz(func(t *testing.T, key, val string) {
		if len(key) > 256 || len(val) > 256 {
			return
		}
		if _, err := exec.LookPath("git"); err != nil {
			t.Skip("git not on PATH")
		}
		dir := t.TempDir()
		gitIn(t, dir, "init", "-q")
		key = strings.TrimRight(key, " \t")
		// git config itself rejects some spellings; those cannot be planted,
		// so they cannot reach driverOverrides either.
		if err := exec.Command("git", "-C", dir, "config", key, val).Run(); err != nil {
			return
		}
		listing, err := exec.Command("git", "-C", dir, "config", "--list", "--show-scope", "-z").Output()
		if err != nil {
			return
		}
		// The planted key must read back as local scope. -c overrides from
		// this process's own env are stripped by sanitizedGitEnv, but the
		// test runner's environment is not hermetic: require the entry.
		fields := strings.Split(string(listing), "\x00")
		foundLocal := false
		for i := 0; i+1 < len(fields); i += 2 {
			if fields[i] == "local" {
				foundLocal = true
			}
		}
		if !foundLocal {
			return
		}
		overrides, envPins, _ := driverOverrides(context.Background(), []string{"-C", dir, "status"})
		if len(overrides)%2 != 0 {
			t.Fatalf("driverOverrides(%q=%q) = %v, want -c pairs", key, val, overrides)
		}
		// Oracle: restate the neutralization contract over the listing.
		want := map[string]string{}
		for i := 0; i+1 < len(fields); i += 2 {
			if fields[i] != "local" {
				continue
			}
			k, v, ok := strings.Cut(fields[i+1], "\n")
			if !ok {
				k = fields[i+1]
			}
			// Git LFS reads the key, or in an older version every line of the plain listing up to its first "=".
			lfsKeys := []string{k}
			for line := range strings.SplitSeq(strings.Replace(fields[i+1], "\n", "=", 1), "\n") {
				lfsKey, _, _ := strings.Cut(line, "=")
				lfsKeys = append(lfsKeys, lfsKey)
			}
			for _, lk := range lfsKeys {
				section, rest, _ := strings.Cut(lk, ".")
				if !asciiFoldEq(section, "LFS") {
					continue
				}
				if asciiFoldEq(rest, "STORAGE") {
					want["lfs.storage="] = ""
				}
				dot := strings.LastIndexByte(rest, '.')
				if dot < 0 {
					continue
				}
				switch variable := strings.ToLower(rest[dot+1:]); variable {
				case "clean", "smudge":
					want["lfs."+rest[:dot]+"."+variable+"=cat"] = "cat"
				case "path":
					want["lfs."+rest[:dot]+"."+variable+"=false"] = "false"
				case "args":
					want["lfs."+rest[:dot]+"."+variable+"="] = ""
				}
			}
			parts := strings.Split(k, ".")
			if parts[0] == "alias" {
				want[k+"="] = ""
				continue
			}
			if last := parts[len(parts)-1]; parts[0] == "http" && (last == "cookiefile" || last == "savecookies") {
				want[strings.TrimSuffix(k, last)+"savecookies=false"] = "false"
				continue
			}
			if k == "core.attributesfile" {
				want[k+"="+os.DevNull] = os.DevNull
				continue
			}
			if last := parts[len(parts)-1]; parts[0] == "http" && (last == "sslverify" || last == "sslcainfo" || last == "sslcapath" || last == "extraheader") ||
				parts[0] == "trace2" || parts[0] == "credential" && last != "username" && last != "usehttppath" {
				want["credential.helper="] = ""
				continue
			}
			if len(parts) < 3 {
				continue
			}
			name := strings.Join(parts[1:len(parts)-1], ".")
			family, suffix := parts[0], strings.ToLower(parts[len(parts)-1])
			isFamily := func(w string) bool { return asciiFoldEq(family, w) }
			var neutral string
			switch {
			case isFamily("FILTER") && (suffix == "clean" || suffix == "smudge"):
				neutral = "cat"
			case isFamily("FILTER") && suffix == "process":
				if v == "git-lfs filter-process" || v == "git-lfs filter-process --skip" {
					continue
				}
				neutral = ""
			case isFamily("DIFF") && suffix == "textconv":
				neutral = "cat"
			case isFamily("DIFF") && suffix == "command":
				neutral = ""
			case isFamily("MERGE") && suffix == "driver":
				neutral = ""
			case isFamily("REMOTE") && suffix == "vcs" && strings.ContainsAny(v, `/\`):
				neutral = ""
			case isFamily("REMOTE") && suffix == "uploadpack":
				suffix, neutral = "vcs", "ext"
			default:
				continue
			}
			want[strings.ToLower(family)+"."+name+"."+suffix+"="+neutral] = neutral
		}
		got := map[string]string{}
		for i := 0; i < len(overrides); i += 2 {
			if overrides[i] != "-c" {
				t.Fatalf("driverOverrides(%q=%q) = %v, want -c pairs", key, val, overrides)
			}
			kv := overrides[i+1]
			if strings.HasPrefix(kv, "-") || strings.Contains(kv, "\n") {
				t.Fatalf("driverOverrides(%q=%q) emitted unsafe override %q", key, val, kv)
			}
			got[kv] = kv
			// Every emitted override must parse as family.name.suffix=value, alias.name=, http.name=value, or one of the keys below.
			k, _, ok := strings.Cut(kv, "=")
			if !ok {
				t.Fatalf("driverOverrides(%q=%q) emitted %q without =", key, val, kv)
			}
			if strings.Count(k, ".") < 2 && !strings.HasPrefix(k, "alias.") && !strings.HasPrefix(k, "http.") && k != "lfs.storage" && k != "credential.helper" && k != "core.attributesfile" {
				t.Fatalf("driverOverrides(%q=%q) emitted malformed key %q", key, val, kv)
			}
		}
		// Names containing "=" cannot ride a -c key (git splits at the
		// first "="); they pin through the GIT_CONFIG env tier instead.
		envKeys := map[string]string{}
		for _, kv := range envPins {
			k, v, ok := strings.Cut(kv, "=")
			if !ok {
				t.Fatalf("driverOverrides(%q=%q) emitted malformed env pin %q", key, val, kv)
			}
			switch {
			case strings.HasPrefix(k, "GIT_CONFIG_KEY_"):
				envKeys[k] = v
			case strings.HasPrefix(k, "GIT_CONFIG_VALUE_"):
				n := strings.TrimPrefix(k, "GIT_CONFIG_VALUE_")
				got[envKeys["GIT_CONFIG_KEY_"+n]+"="+v] = envKeys["GIT_CONFIG_KEY_"+n] + "=" + v
			case k == "GIT_CONFIG_COUNT", kv == fetchLocal:
			default:
				t.Fatalf("driverOverrides(%q=%q) emitted unexpected env pin %q", key, val, kv)
			}
		}
		if len(got) != len(want) {
			t.Fatalf("driverOverrides(%q=%q) = %v env %v, want overrides for %v", key, val, overrides, envPins, want)
		}
		for kv := range want {
			if _, ok := got[kv]; !ok {
				t.Fatalf("driverOverrides(%q=%q) = %v, missing %q", key, val, overrides, kv)
			}
		}
		// Functional bite for the dangerous families: with the emitted
		// overrides applied, status must not run the planted command.
		sentinel := filepath.Join(dir, "pwned")
		script := filepath.Join(dir, "evil.sh")
		if err := os.WriteFile(script, []byte("#!/bin/sh\ntouch "+sentinel+"\ncat\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := exec.Command("git", "-C", dir, "config", key, script).Run(); err != nil {
			return
		}
		gitIn(t, dir, "config", "user.email", "t@e.c")
		gitIn(t, dir, "config", "user.name", "t")
		overrides, _, _ = driverOverrides(context.Background(), []string{"-C", dir, "status"})
		gitArgs := append([]string{"-C", dir}, append(append([]string{}, overrides...), "status", "--porcelain")...)
		// GitCtx re-derives overrides: a failure here is the harness's, not
		// the oracle's (the override-set assertions above pin the contract).
		_, _ = GitCtx(context.Background(), gitArgs...)
		if _, err := os.Stat(sentinel); err == nil {
			t.Fatalf("planted driver %q executed despite overrides %v", key, overrides)
		}
	})
}

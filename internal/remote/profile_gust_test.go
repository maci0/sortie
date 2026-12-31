package remote

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// gustStubs stand in for the tools a prepared worker has. sudo runs nothing.
func gustStubs(t *testing.T, more map[string]string) string {
	stubs := map[string]string{
		"uname": "echo Linux x86_64",
		"id":    "echo 1000",
		"bwrap": `[ "$1 $2" = '--unshare-user --unshare-net' ] || exit 99`,
		"curl":  "exit 99", "tar": "exit 99", "xz": "exit 99",
		"nproc": "echo 4",
		"df":    "printf 'head\\nfs 1 1 20971520 1%% /\\n'",
	}
	for name, body := range more {
		stubs[name] = body
	}
	return stubDir(t, stubs)
}

func gustEnv(t *testing.T, more ...string) []string {
	cert := filepath.Join(t.TempDir(), "ca.crt")
	if err := os.WriteFile(cert, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	return append([]string{"SSL_CERT_FILE=" + cert, "GUST_SWAP_GIB=0"}, more...)
}

func TestGustProfileReportsWorker(t *testing.T) {
	machineOnly(t)
	for _, tc := range []struct{ name, stdout, stderr string }{
		{"gust-1", "gust workers set gust-1\n", ""},
		{"build", "", "use a name like gust-1"},
		{"gust-$(id)", "", "use a name like gust-1"},
	} {
		home := t.TempDir()
		d := filepath.Join(home, ".sortie", "sess1")
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
		// The launch puts the script and the session name in one directory.
		script, _ := ProfileScript("gust")
		for name, body := range map[string][]byte{"profile": script, "gust-name": []byte(tc.name + "\n")} {
			if err := os.WriteFile(filepath.Join(d, name), body, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		r := runProfile(t, filepath.Join(d, "profile"), gustStubs(t, nil), home, gustEnv(t), nil)
		if r.code != 0 || !strings.Contains(r.stdout, "4 CPUs, ") || !strings.Contains(r.stdout, "20.0 GiB free disk") {
			t.Fatalf("gust profile for %s = %+v", tc.name, r)
		}
		if !strings.Contains(r.stdout, tc.stdout) || !strings.Contains(r.stderr, tc.stderr) ||
			(tc.stdout == "") == strings.Contains(r.stdout, "gust workers set") {
			t.Errorf("gust profile for %s = %q, %q", tc.name, r.stdout, r.stderr)
		}
	}
}

func TestGustProfileRefusals(t *testing.T) {
	machineOnly(t)
	for _, tc := range []struct {
		name  string
		stubs map[string]string
		env   string
		args  []string
		code  int
		want  string
	}{
		{"argument", nil, "", []string{"x"}, 2, "usage:"},
		{"other machine", map[string]string{"uname": "echo Linux aarch64"}, "", nil, 1, "requires a Linux x86-64 worker"},
		{"swap size", nil, "GUST_SWAP_GIB=1;id", nil, 2, "integer from 0 through 9999"},
		{"no namespaces", map[string]string{"bwrap": "exit 1"}, "", nil, 1, "AppArmor"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := gustEnv(t)
			if tc.env != "" {
				env = gustEnv(t, tc.env)
			}
			r := runProfile(t, "profile_gust.sh", gustStubs(t, tc.stubs), t.TempDir(), env, tc.args)
			if r.code != tc.code || !strings.Contains(r.stderr, tc.want) {
				t.Errorf("gust profile = %+v, want %d with %q", r, tc.code, tc.want)
			}
		})
	}
}

// Swap is an extra: a machine that refuses it still becomes a worker.
func TestGustProfileContinuesWithoutSwap(t *testing.T) {
	machineOnly(t)
	stub := gustStubs(t, map[string]string{
		"awk":  "case \"$*\" in */proc/swaps) exit 0 ;; esac\nexec /usr/bin/awk \"$@\"",
		"sudo": "echo \"$*\" >> \"$HOME/sudo\"\nexit 1",
	})
	r := runProfile(t, "profile_gust.sh", stub, t.TempDir(), gustEnv(t, "GUST_SWAP_GIB=4"), nil)
	calls, err := os.ReadFile(filepath.Join(r.home, "sudo"))
	if r.code != 0 || !strings.Contains(r.stderr, "could not enable swap") || err != nil || !strings.HasSuffix(string(calls), "bash -s -- 4\n") {
		t.Errorf("gust profile = %+v, sudo %q, %v", r, calls, err)
	}
}

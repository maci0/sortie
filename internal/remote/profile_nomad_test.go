package remote

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestNomadProfileMissingServers(t *testing.T) {
	for name, env := range map[string][]string{
		"unset":       nil,
		"empty items": {"NOMAD_SERVERS=,,"},
	} {
		t.Run(name, func(t *testing.T) {
			r := runProfile(t, "profile_nomad.sh", "", t.TempDir(), env, nil)
			if r.code != 2 {
				t.Fatalf("exit %d, want 2; stderr %q", r.code, r.stderr)
			}
			if want := "nomad profile: set NOMAD_SERVERS in the env file\n"; r.stderr != want {
				t.Errorf("stderr %q, want %q", r.stderr, want)
			}
			assertOnlySessionDir(t, r)
		})
	}
}

// Values are spliced into HCL strings, so a quote,
// brace or ${ must be refused before anything is written.
func TestNomadProfileRejectsHCLBreakout(t *testing.T) {
	for _, kv := range []string{
		`NOMAD_SERVERS=10.0.0.1:4647"]`,
		`NODE_NAME=w1" }`,
		`NOMAD_DATACENTER=${env}`,
		`NOMAD_NODE_CLASS=a b`,
		"NOMAD_NETWORK_INTERFACE=eth0\n",
	} {
		t.Run(kv, func(t *testing.T) {
			env := []string{kv}
			if !strings.HasPrefix(kv, "NOMAD_SERVERS=") {
				env = append(env, "NOMAD_SERVERS=10.0.0.1:4647")
			}
			r := runProfile(t, "profile_nomad.sh", "", t.TempDir(), env, nil)
			name, value, _ := strings.Cut(kv, "=")
			if strings.Contains(r.stdout+r.stderr, value) {
				t.Fatal("Nomad validation logged an environment value")
			}
			if r.code != 2 || !strings.HasPrefix(r.stderr, "nomad profile: "+name+" has a character outside") {
				t.Fatalf("exit %d stderr %q, want 2 and a %s refusal", r.code, r.stderr, name)
			}
			assertOnlySessionDir(t, r)
		})
	}
}

func TestNomadProfileRejectsPlatform(t *testing.T) {
	for _, platform := range []string{"Linux aarch64", "Darwin x86_64"} {
		t.Run(platform, func(t *testing.T) {
			stub := stubDir(t, map[string]string{"uname": "echo '" + platform + "'\n"})
			r := runProfile(t, "profile_nomad.sh", stub, t.TempDir(), []string{"NOMAD_SERVERS=10.0.0.1:4647"}, nil)
			if r.code != 1 || !strings.Contains(r.stderr, "this machine is "+platform+"; only Linux x86_64 is supported") {
				t.Fatalf("exit %d stderr %q, want 1 and the platform refusal", r.code, r.stderr)
			}
			assertOnlySessionDir(t, r)
		})
	}
}

// TestNomadProfileClientConfig drives the script past the install step with a seeded fake
// nomad and checks the written HCL and the exec'd argv.
func TestNomadProfileClientConfig(t *testing.T) {
	machineOnly(t)
	stub := stubDir(t, map[string]string{
		"id":    "echo 1000",
		"uname": "echo 'Linux x86_64'\n",
		// mkdir of the root data dir is recorded, not run: it is a /var/lib path.
		"sudo": "[ \"$1\" = -n ] || exit 99\nshift\nif [ \"$1\" = mkdir ]; then echo \"$*\" > \"$HOME/mkdir\"; exit 0; fi\nexec \"$@\"\n",
	})
	home := t.TempDir()
	seedBinary(t, home, "nomad", pinnedVersion(t, "profile_nomad.sh", "NOMAD_VERSION"))
	r := runProfile(t, "profile_nomad.sh", stub, home, []string{
		"NOMAD_SERVERS=10.0.0.1:4647,,nomad.lab:4647",
		"NOMAD_DATACENTER=lab", "NODE_NAME=w1",
		"NOMAD_NODE_CLASS=preemptible", "NOMAD_NETWORK_INTERFACE=tailscale0",
	}, []string{"-log-level=debug"})
	if r.code != 0 {
		t.Fatalf("exit %d stderr %q", r.code, r.stderr)
	}
	if strings.Contains(r.stdout+r.stderr, "10.0.0.1:4647") {
		t.Fatal("Nomad startup logged a server address")
	}
	config := filepath.Join(r.d, "nomad-client.hcl")
	if want := "ARGV agent -config=" + config + " -log-level=debug\n"; !strings.HasSuffix(r.stdout, want) {
		t.Errorf("stdout %q, want suffix %q", r.stdout, want)
	}
	want := `data_dir = "/var/lib/sortie-nomad/sess1"
leave_on_terminate = true
leave_on_interrupt = true
datacenter = "lab"
name = "w1"
client {
  meta {
    sortie_session_id = "sess1"
  }
  enabled = true
  servers = ["10.0.0.1:4647", "nomad.lab:4647"]
  node_class = "preemptible"
  network_interface = "tailscale0"
}
telemetry {
  prometheus_metrics = true
  publish_node_metrics = true
  publish_allocation_metrics = true
}
addresses {
  http = "127.0.0.1"
}
advertise {
  http = "127.0.0.1"
}
`
	if b, err := os.ReadFile(config); err != nil || string(b) != want {
		t.Errorf("config %q (err %v), want %q", b, err, want)
	}
	if b, err := os.ReadFile(filepath.Join(home, "mkdir")); err != nil || string(b) != "mkdir -p /var/lib/sortie-nomad/sess1\n" {
		t.Errorf("data dir mkdir %q: %v", b, err)
	}
}

func TestNomadProfileTLSValidation(t *testing.T) {
	const credentials = "NOMAD_CA_B64=Y2E=,NOMAD_CERT_B64=Y2VydA==,NOMAD_KEY_B64=a2V5"
	for _, tc := range []struct{ name, server, extra, want string }{
		{"incomplete credentials", "10.0.0.1:4647", "NOMAD_CA_B64=Y2E=", "set all of"},
		{"public server", "8.8.8.8:4647", credentials, "private IPv4"},
		{"unverified name", "nomad.example:4647", credentials, "private IPv4"},
		{"ambiguous address", "10.001.0.1:4647", credentials, "private IPv4"},
		{"ACL without TLS", "10.0.0.1:4647", "NOMAD_ACL=1", "require worker TLS"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := append([]string{"NOMAD_SERVERS=" + tc.server}, strings.Split(tc.extra, ",")...)
			r := runProfile(t, "profile_nomad.sh", "", t.TempDir(), env, nil)
			if r.code != 2 || !strings.Contains(r.stderr, tc.want) {
				t.Fatalf("exit %d stderr %q, want validation error containing %q", r.code, r.stderr, tc.want)
			}
			assertOnlySessionDir(t, r)
		})
	}
}

func TestNomadProfileWritesPrivateTLSFiles(t *testing.T) {
	machineOnly(t)
	stub := stubDir(t, map[string]string{
		"id":    "echo 1000",
		"uname": "echo 'Linux x86_64'\n",
		"sudo":  "shift\n[ \"$1\" = mkdir ] && exit 0\nexec \"$@\"\n",
	})
	home := t.TempDir()
	seedBinary(t, home, "nomad", pinnedVersion(t, "profile_nomad.sh", "NOMAD_VERSION"))
	r := runProfile(t, "profile_nomad.sh", stub, home, []string{
		"NOMAD_SERVERS=100.64.1.2:4647", "NOMAD_ACL=1",
		"NOMAD_CA_B64=Y2E=", "NOMAD_CERT_B64=Y2VydA==", "NOMAD_KEY_B64=a2V5",
		"NOMAD_WORKER_TOKEN=external-node-reader",
	}, nil)
	if r.code != 0 {
		t.Fatalf("exit %d stderr %q", r.code, r.stderr)
	}
	config, err := os.ReadFile(filepath.Join(r.d, "nomad-client.hcl"))
	if err != nil || !strings.Contains(string(config), "verify_server_hostname = true") ||
		!strings.Contains(string(config), "verify_https_client = true") ||
		!strings.Contains(string(config), "acl {\n  enabled = true\n}") {
		t.Fatalf("invalid TLS/ACL config: %q (%v)", config, err)
	}
	for name, want := range map[string]string{"ca.pem": "ca", "cert.pem": "cert", "key.pem": "key", "token": "external-node-reader"} {
		path := filepath.Join(r.d, "nomad-tls", name)
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(path)
		if err != nil || string(got) != want || info.Mode().Perm() != 0600 {
			t.Fatalf("wrong data or permissions for %s", name)
		}
	}
	if strings.Contains(r.stdout+r.stderr+string(config), "external-node-reader") {
		t.Fatal("profile disclosed the worker token")
	}
}

// Nomad builds an exec task's root with plain mkdir calls, so the agent's umask applies to it. Under the
// 077 that protects the profile's own files, tasks, which run as nobody, could not enter /bin or /usr.
func TestNomadProfileAgentUmask(t *testing.T) {
	machineOnly(t)
	stub := stubDir(t, map[string]string{
		"id":    "echo 1000",
		"uname": "echo 'Linux x86_64'\n",
		"sudo":  "shift\n[ \"$1\" = mkdir ] && { umask > \"$HOME/mkdir-umask\"; exit 0; }\nexec \"$@\"\n",
	})
	home := t.TempDir()
	version := pinnedVersion(t, "profile_nomad.sh", "NOMAD_VERSION")
	seedBinary(t, home, "nomad", version)
	if err := os.WriteFile(filepath.Join(home, ".sortie", "nomad", version, "nomad"), []byte("#!/bin/sh\numask > \"$HOME/agent-umask\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	r := runProfile(t, "profile_nomad.sh", stub, home, []string{"NOMAD_SERVERS=10.0.0.1:4647"}, nil)
	if r.code != 0 {
		t.Fatalf("exit %d stderr %q", r.code, r.stderr)
	}
	for _, name := range []string{"mkdir-umask", "agent-umask"} {
		if b, err := os.ReadFile(filepath.Join(home, name)); err != nil || strings.TrimSpace(string(b)) != "0022" {
			t.Errorf("%s = %q, %v, want 0022", name, b, err)
		}
	}
	if fi, err := os.Stat(filepath.Join(r.d, "nomad-client.hcl")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("the client configuration is not private: %v, %v", fi, err)
	}
}

// The profile's stdin is the pane's terminal. There needrestart, which Ubuntu runs after every install,
// asks which services to restart and waits, unless debconf is told that nobody answers.
func TestNomadProfileUnzipInstallAsksNothing(t *testing.T) {
	machineOnly(t)
	stub := bashStubDir(t, map[string]string{
		"id":    "echo 1000",
		"uname": "echo 'Linux x86_64'\n",
		"sudo":  "shift\nexec \"$@\"\n",
		"apt-get": `[[ " $* " != *" install "* ]] || echo "${DEBIAN_FRONTEND:-asks}" > "$HOME/frontend"
[ ! -t 0 ] || echo terminal >> "$HOME/frontend"
[[ " $* " != *" install "* ]] || exit 7
`,
	})
	// A PATH without unzip: only the tools the profile uses before the install.
	for _, tool := range []string{"bash", "env", "curl", "sha256sum", "mktemp", "mkdir", "rm"} {
		p, err := exec.LookPath(tool)
		if err != nil {
			t.Skipf("%s not on PATH", tool)
		}
		if err := os.Symlink(p, filepath.Join(stub, tool)); err != nil {
			t.Fatal(err)
		}
	}
	terminal, err := os.OpenFile("/dev/ptmx", os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer terminal.Close()
	script, err := filepath.Abs("profile_nomad.sh")
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	cmd := exec.Command(filepath.Join(stub, "bash"), script)
	cmd.Dir = home
	cmd.Env = []string{"HOME=" + home, "PATH=" + stub, "NOMAD_SERVERS=10.0.0.1:4647"}
	cmd.Stdin = terminal
	out, err := cmd.CombinedOutput()
	if exit, ok := errors.AsType[*exec.ExitError](err); !ok || exit.ExitCode() != 7 {
		t.Fatalf("profile ended with %v, want the stub's 7\n%s", err, out)
	}
	if b, err := os.ReadFile(filepath.Join(home, "frontend")); err != nil || string(b) != "noninteractive\n" {
		t.Errorf("apt-get install ran with frontend and stdin %q, %v", b, err)
	}
}

// The integration test, the worker profile and the managed server pin the same Nomad archives. A wrong digit in
// the test's arm64 pin refused the genuine archive on every run there.
func TestNomadPinsAgree(t *testing.T) {
	read := func(path string) string {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	server := read("../cli/nomad.go")
	pins := map[string]*regexp.Regexp{
		"profile_nomad.sh":               regexp.MustCompile(`NOMAD_SHA256=([0-9a-f]{64})`),
		"../../scripts/e2e-nomad/run.py": regexp.MustCompile(`"(?:amd64|arm64)", "([0-9a-f]{64})"`),
	}
	for path, pin := range pins {
		found := pin.FindAllStringSubmatch(read(path), -1)
		if len(found) == 0 {
			t.Errorf("%s: no pin found", path)
		}
		for _, m := range found {
			if !strings.Contains(server, m[1]) {
				t.Errorf("%s pins %s, which internal/cli/nomad.go does not", path, m[1])
			}
		}
	}
}

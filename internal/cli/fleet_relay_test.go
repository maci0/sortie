package cli

import (
	"encoding/base64"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/maci0/sortie/internal/sshtest"
)

func TestRelayManifest(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "sortie.yaml")
	peer := filepath.Join(dir, "peer.env")
	if err := os.WriteFile(peer, []byte("RELAY_MODE=peer-relay\nTS_AUTHKEY=hunter2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	const services = "services:\n  a-worker: {profile: bench, backend: ssh, host: b.invalid}\n"
	parse := func(relay string) ([]job, error) {
		t.Helper()
		if err := os.WriteFile(file, []byte(relay+services), 0o600); err != nil {
			t.Fatal(err)
		}
		return manifest(file)
	}
	jobs, err := parse("relay:\n  provider: ec2\n  provider_opts: {market: spot, instance-type: c8gn.medium}\n")
	if err != nil || len(jobs) != 2 {
		t.Fatalf("%v: %+v", err, jobs)
	}
	relay, worker := jobs[0].run, jobs[1].run
	if relay.name != "relay" || relay.profile != "relay" || relay.backend != "provider" || relay.provider != "ec2" ||
		strings.Join(relay.providerOpts["market"], "") != "spot" || relay.relay != "" {
		t.Errorf("relay: %+v", relay)
	}
	if worker.relay == "" || worker.relay != worker.labels[0] {
		t.Errorf("the worker does not join: %+v", worker)
	}
	if jobs, err := parse(""); err != nil || len(jobs) != 1 || jobs[0].run.relay != "" {
		t.Errorf("without a relay: %v %+v", err, jobs)
	}
	for relay, want := range map[string]string{
		"relay: {}\n": "either provider or host",
		"relay: {provider: ec2, host: a.invalid}\n":          "either provider or host",
		"relay: {provider: ec2, profile: shell}\n":           "known fields",
		"relay: {host: a.invalid, env_file: " + peer + "}\n": "RELAY_MODE=peer-relay",
		"relay: {host: a.invalid}\npools: {relay: {}}\n":     "cannot have a pool",
	} {
		if _, err := parse(relay); err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("%q: %v, want %q", relay, err, want)
		}
	}
	if err := os.WriteFile(file, []byte("relay: {host: a.invalid}\nservices: {relay: {profile: bench}}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := manifest(file); err == nil || !strings.Contains(err.Error(), "service named relay") {
		t.Errorf("service named relay: %v", err)
	}
}

// relayFleet has one machine for the relay and one for the workers. Both run the shipped scripts;
// stubs stand in for the network tools, and tmux on the relay leaves what a ready hub does.
func relayFleet(t *testing.T) (f *fixture, relayHome, workerHome string) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("runs Linux launch scripts")
	}
	f = newFixture(t)
	workerHome = f.srv.Home
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	relayHome = filepath.Join(t.TempDir(), "relay-machine")
	if err := os.Mkdir(relayHome, 0o700); err != nil {
		t.Fatal(err)
	}
	hub := sshtest.Start(t, home, relayHome)
	work := t.TempDir()
	t.Chdir(work)
	real := func(name string) string {
		p, err := exec.LookPath(name)
		if err != nil {
			t.Skip(name + " not on PATH")
		}
		return p
	}
	key := func(b string) string { return base64.StdEncoding.EncodeToString([]byte(strings.Repeat(b, 32))) }
	const bash = "#!/usr/bin/env bash\n"
	files := map[string]string{
		"tmux": bash + `[[ $HOME == */relay-machine ]] || { [[ $1 == new-session ]] || exit 1; while [[ $1 != */launch.sh ]]; do shift; done; exec "$@"; }
case $1 in
  new-session)
    [[ ! -e $HOME/broken ]] || exit 1
    d=("$HOME"/.sortie/*/); d=${d[0]%/}; mkdir "$d/relay"; touch "$HOME/up" "$d/relay/peers"
    echo private >"$d/relay/key"; echo 10.77.0.0/24 40000 1420 203.0.113.9 >"$d/relay/ready" ;;
  has-session) [[ -e $HOME/up ]] ;;
  kill-session) rm "$HOME/up" ;;
esac
`,
		"cat": bash + `if [[ $* != */sortie0/ifalias ]]; then exec ` + real("cat") + ` "$@"; fi
d=("$HOME"/.sortie/*/); [[ $HOME == */relay-machine ]] && echo "sortie-relay:${d[0]%/}"
`,
		"sh": bash + `if [[ $* != *relay-key* ]]; then exec ` + real("sh") + ` "$@"; fi
n=$(cat "$HOME/keys" 2>/dev/null); echo "x$n" >"$HOME/keys"; printf 'relay-key %s=\n' "$(printf '%s%043d' "$n" 0 | tr -d '\n' | head -c 43)"
`,
		"wg":      bash + `case $* in pubkey) cat >/dev/null; echo ` + key("h") + ` ;; *latest-handshakes) printf 'key\t1798166484\n' ;; esac` + "\n",
		"id":      bash + "echo 0\n",
		"ip":      bash + "exit 0\n",
		"install": bash + "exit 0\n",
		"job.sh":  bash + `echo "$SORTIE_RELAY_ADDRESS" >>"$HOME/addresses"` + "\n",
		"sortie.yaml": "relay:\n  host: tester@" + hub.Addr + "\nservices:\n  a-worker:\n    backend: ssh\n    host: tester@" + f.srv.Addr +
			"\n    profile: ./job.sh\n    profile_name: job\n",
	}
	for name, body := range files {
		if err := os.WriteFile(name, []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", work+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("SHELL", "/bin/true")
	return f, relayHome, workerHome
}

func TestComposeRelayLifecycle(t *testing.T) {
	f, relayHome, workerHome := relayFleet(t)
	// must returns the first column of the printed rows, which names the sessions acted on.
	must := func(args ...string) string {
		t.Helper()
		if err := f.run(args...); err != nil {
			t.Fatalf("%v: %v\n%s%s", args, err, f.out, f.err)
		}
		var targets []string
		for line := range strings.Lines(f.out.String()) {
			if fields := strings.Fields(line); len(fields) > 0 && fields[0] != "TARGET" {
				targets = append(targets, fields[0])
			}
		}
		return strings.Join(targets, " ")
	}
	if err := f.run("compose", "--yes", "scale", "a-worker=1"); err == nil || !strings.Contains(err.Error(), "relay has no session") {
		t.Fatalf("scale before the relay exists: %v", err)
	}
	if got := must("compose", "up"); got != "relay a-worker" {
		t.Fatalf("up: %q", got)
	}
	must("compose", "--yes", "scale", "a-worker=2")
	if b, err := os.ReadFile(filepath.Join(workerHome, "addresses")); err != nil || string(b) != "10.77.0.2\n10.77.0.3\n" {
		t.Fatalf("workload addresses: %q, %v", b, err)
	}
	if got := must("compose", "wait"); got != "a-worker a-worker-2" {
		t.Errorf("wait covers the relay: %q", got)
	}
	if got := must("compose", "--dry-run", "restart"); got != "a-worker a-worker-2" {
		t.Errorf("restart: %q", got)
	}
	if got := must("compose", "--dry-run", "restart", "relay"); got != "relay" {
		t.Errorf("restart relay: %q", got)
	}
	if err := f.run("compose", "--yes", "scale", "relay=2"); !errors.As(err, new(usageError)) {
		t.Errorf("scaled the relay: %v", err)
	}

	// A dead relay must stop a launch before it costs a machine.
	if err := os.Rename(filepath.Join(relayHome, "up"), filepath.Join(relayHome, "down")); err != nil {
		t.Fatal(err)
	}
	if err := f.run("compose", "--yes", "scale", "a-worker=3"); err == nil || !strings.Contains(err.Error(), "is not running: gone") {
		t.Errorf("scale without a running relay: %v", err)
	}
	if s, err := f.app.Store.Named("a-worker-3"); err != nil || s != nil {
		t.Errorf("launched %v, %v", s, err)
	}
	if err := os.Rename(filepath.Join(relayHome, "down"), filepath.Join(relayHome, "up")); err != nil {
		t.Fatal(err)
	}

	if got := must("compose", "--yes", "down"); got != "a-worker a-worker-2 relay" {
		t.Errorf("down: %q", got)
	}
	if s, err := f.app.Store.Named("relay"); err != nil || s != nil {
		t.Errorf("the relay is still there: %v, %v", s, err)
	}
}

func TestComposeRelayFailureStartsNoWorker(t *testing.T) {
	f, relayHome, _ := relayFleet(t)
	if err := os.WriteFile(filepath.Join(relayHome, "broken"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := f.run("compose", "up"); err == nil || !strings.Contains(f.out.String(), "held: the relay did not start") {
		t.Fatalf("up: %v\n%s", err, f.out)
	}
	if s, err := f.app.Store.Named("a-worker"); err != nil || s != nil {
		t.Errorf("launched %v, %v", s, err)
	}
}

func TestRelayAddressForK0s(t *testing.T) {
	for env, want := range map[string]string{
		"":                    "NODE_IP=10.77.0.2\nSORTIE_RELAY_ADDRESS=10.77.0.2\n",
		"NODE_IP=192.0.2.4\n": "NODE_IP=192.0.2.4\nSORTIE_RELAY_ADDRESS=10.77.0.2\n",
	} {
		l := &launch{flags: runFlags{profile: "k0s"}, envFile: []byte(env)}
		l.addRelayAddress("10.77.0.2")
		if string(l.envFile) != want {
			t.Errorf("%q: %q", env, l.envFile)
		}
	}
}

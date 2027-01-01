package remote

import (
	"context"
	"encoding/base64"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// relayKey is a well-formed WireGuard public key made of one repeated byte.
func relayKey(b byte) string {
	return base64.StdEncoding.EncodeToString([]byte(strings.Repeat(string(rune(b)), 32)))
}

// relayStubs record the commands that change the machine. ip has no sortie0 until it is added. A
// profile that reaches its wait ends there: sleep stands in for it.
func relayStubs(t *testing.T, extra map[string]string) (dir, calls string) {
	t.Helper()
	stubs := map[string]string{
		"id":     "echo 0",
		"ip":     `echo "ip $*" >>"$CALLS"; [[ $* != "link show sortie0" ]]`,
		"nft":    `echo "nft $*" >>"$CALLS"; if [[ $* == "-f -" ]]; then cat >>"$CALLS"; fi`,
		"wg":     `case $1 in genkey) echo private ;; pubkey) cat >/dev/null; echo ` + relayKey('h') + ` ;; *) echo "wg $*" >>"$CALLS" ;; esac`,
		"curl":   `if [[ $* == *api/token* ]]; then echo token; else echo 203.0.113.9; fi`,
		"sysctl": `echo "sysctl $*" >>"$CALLS"`, "flock": "exit 0", "sleep": "exit 0",
	}
	maps.Copy(stubs, extra)
	dir = bashStubDir(t, stubs)
	return dir, filepath.Join(dir, "calls")
}

func TestRelayProfileRefusesBadSettings(t *testing.T) {
	machineOnly(t)
	for _, tc := range []struct {
		name, want string
		env, args  []string
	}{
		{"argument", "no arguments expected", nil, []string{"--mode=wg"}},
		{"mode", "RELAY_MODE", []string{"RELAY_MODE=derp"}, nil},
		{"port text", "RELAY_PORT", []string{"RELAY_PORT=1+2"}, nil},
		{"port low", "RELAY_PORT", []string{"RELAY_PORT=443"}, nil},
		{"port high", "RELAY_PORT", []string{"RELAY_PORT=65536"}, nil},
		{"endpoint", "RELAY_ENDPOINT", []string{"RELAY_ENDPOINT=203.0.113.256"}, nil},
		{"subnet size", "RELAY_SUBNET", []string{"RELAY_SUBNET=10.77.0.0/16"}, nil},
		{"subnet host", "RELAY_SUBNET", []string{"RELAY_SUBNET=10.77.0.5/24"}, nil},
		{"mtu", "RELAY_MTU", []string{"RELAY_MTU=1500"}, nil},
		{"no key", "TS_AUTHKEY", []string{"RELAY_MODE=peer-relay"}, nil},
		{"login server", "TS_LOGIN_SERVER", []string{"RELAY_MODE=peer-relay", "TS_AUTHKEY=private-value", "TS_LOGIN_SERVER=--ssh"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := runProfile(t, "profile_relay.sh", "", t.TempDir(), tc.env, tc.args)
			if r.code != 2 || !strings.Contains(r.stderr, tc.want) || strings.Contains(r.stderr, "private-value") {
				t.Fatalf("got %+v, want exit 2 naming %s", r, tc.want)
			}
			assertOnlySessionDir(t, r)
		})
	}
}

func TestRelayHub(t *testing.T) {
	machineOnly(t)
	stub, calls := relayStubs(t, nil)
	home := t.TempDir()
	r := runProfile(t, "profile_relay.sh", stub, home, []string{"CALLS=" + calls, "RELAY_MTU=1280"}, nil)
	if r.code != 0 || !strings.Contains(r.stdout, "ready on 203.0.113.9 UDP 40000, network 10.77.0.0/24, MTU 1280") {
		t.Fatalf("got %+v", r)
	}
	b, err := os.ReadFile(calls)
	if err != nil {
		t.Fatal(err)
	}
	got := string(b)
	rules, up := strings.Index(got, "nft -f -"), strings.Index(got, "ip link set sortie0 mtu 1280 up")
	if rules < 0 || up < rules {
		t.Fatalf("the firewall must be in place before the interface is up:\n%s", got)
	}
	for _, want := range []string{
		"iifname \"sortie0\" drop", "sysctl -qw net.ipv4.conf.sortie0.forwarding=1",
		"ip link delete sortie0", "nft delete table ip sortie_relay",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in:\n%s", want, got)
		}
	}
	info, err := os.Stat(filepath.Join(r.d, "relay", "key"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("private key: %v, %v", info, err)
	}
	if _, err := os.Stat(filepath.Join(r.d, "relay", "ready")); !os.IsNotExist(err) {
		t.Fatalf("a stopped relay still looks ready: %v", err)
	}
}

// Another program's interface of the same name must survive the launch and its cleanup.
func TestRelayHubKeepsForeignInterface(t *testing.T) {
	machineOnly(t)
	stub, calls := relayStubs(t, map[string]string{"ip": `echo "ip $*" >>"$CALLS"`})
	r := runProfile(t, "profile_relay.sh", stub, t.TempDir(), []string{"CALLS=" + calls}, nil)
	got, _ := os.ReadFile(calls)
	if r.code != 1 || !strings.Contains(r.stderr, "sortie0 already exists") || strings.Contains(string(got), "delete") {
		t.Fatalf("got %+v\n%s", r, got)
	}
}

func TestRelayEnroll(t *testing.T) {
	machineOnly(t)
	stub, calls := relayStubs(t, nil)
	home := t.TempDir()
	state := filepath.Join(home, ".sortie", "sess1", "relay")
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"ready": "10.77.0.0/24 40000 1420 203.0.113.9\n", "key": "private\n", "peers": ""} {
		if err := os.WriteFile(filepath.Join(state, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	enroll := func(name, key string) profileRun {
		t.Helper()
		return runProfile(t, "profile_relay.sh", stub, home, []string{"CALLS=" + calls}, []string{"enroll", name, key})
	}
	for _, tc := range []struct{ name, key, address string }{
		{"a", relayKey('a'), "10.77.0.2"},
		{"b", relayKey('b'), "10.77.0.3"},
		{"a", relayKey('a'), "10.77.0.2"},       // repeated
		{"a", relayKey('c'), "10.77.0.2"},       // replaced: same address, new key
		{"renamed", relayKey('b'), "10.77.0.3"}, // same machine under another name
		{"d", relayKey('d'), "10.77.0.4"},
	} {
		r := enroll(tc.name, tc.key)
		want := "relay-peer " + tc.address + " 10.77.0.0/24 " + relayKey('h') + " 203.0.113.9:40000 1420\n"
		if r.code != 0 || r.stdout != want {
			t.Fatalf("%s: got %+v, want %q", tc.name, r, want)
		}
	}
	got, _ := os.ReadFile(calls)
	if !strings.Contains(string(got), "wg set sortie0 peer "+relayKey('a')+" remove") {
		t.Errorf("the replaced worker's key still works:\n%s", got)
	}
	peers, _ := os.ReadFile(filepath.Join(state, "peers"))
	lines := strings.Split(strings.TrimSpace(string(peers)), "\n")
	slices.Sort(lines)
	want := []string{"10.77.0.2 a " + relayKey('c'), "10.77.0.3 renamed " + relayKey('b'), "10.77.0.4 d " + relayKey('d')}
	if !slices.Equal(lines, want) {
		t.Errorf("peers = %q, want %q", lines, want)
	}
	for _, bad := range [][2]string{{"a b", relayKey('a')}, {"-x", relayKey('a')}, {"x", "short"}, {"x", relayKey('a') + "\n"}} {
		if r := enroll(bad[0], bad[1]); r.code != 2 || r.stdout != "" {
			t.Errorf("enroll %q: %+v", bad, r)
		}
	}
	if err := os.Remove(filepath.Join(state, "ready")); err != nil {
		t.Fatal(err)
	}
	if r := enroll("e", relayKey('e')); r.code != 1 || !strings.Contains(r.stderr, "not running") {
		t.Errorf("stopped relay: %+v", r)
	}
}

// The auth key must stay off every argv and out of the daemon's environment, and leave the disk
// once the machine has joined.
func TestRelayPeerMode(t *testing.T) {
	machineOnly(t)
	stub, calls := relayStubs(t, map[string]string{
		"uname": "echo Linux x86_64", "sha256sum": "cat >/dev/null",
		"tar": `d=$4/tailscale_` + pinnedVersion(t, "profile_relay.sh", `\s*TAILSCALE_VERSION`) + `_amd64; mkdir -p "$d"
printf '#!/bin/bash\necho "tailscaled $*" >>"$CALLS"\n[[ -z ${TS_AUTHKEY+x} ]] || echo LEAK >>"$CALLS"\n' >"$d/tailscaled"
printf '#!/bin/bash\necho "tailscale $*" >>"$CALLS"\n[[ $* != *--auth-key=file:* ]] || { f=$*; f=${f#*--auth-key=file:}; echo "key $(<"${f%%%% *}")" >>"$CALLS"; }\n' >"$d/tailscale"
chmod +x "$d"/*`,
	})
	r := runProfile(t, "profile_relay.sh", stub, t.TempDir(), []string{
		"CALLS=" + calls, "RELAY_MODE=peer-relay", "TS_AUTHKEY=private-value", "TS_LOGIN_SERVER=https://hs.example.invalid",
	}, nil)
	b, _ := os.ReadFile(calls)
	got := string(b)
	if r.code != 0 || !strings.Contains(r.stdout, "peer relay ready on 203.0.113.9 UDP 40000") || strings.Contains(r.stdout+r.stderr, "private-value") {
		t.Fatalf("got %+v\n%s", r, got)
	}
	for _, want := range []string{"key private-value", "--login-server=https://hs.example.invalid", "set --relay-server-port=40000 --relay-server-static-endpoints=203.0.113.9:40000"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "LEAK") || strings.Count(got, "private-value") != 1 || strings.Contains(got, "ip link add") {
		t.Errorf("unexpected calls:\n%s", got)
	}
	if _, err := os.Stat(filepath.Join(r.d, "relay", "authkey")); !os.IsNotExist(err) {
		t.Errorf("auth key left on disk: %v", err)
	}
}

// relay-join.sh runs both ends through a sortie stub that executes the uploaded script here.
func TestRelayJoin(t *testing.T) {
	machineOnly(t)
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not on PATH")
	}
	script, err := filepath.Abs(filepath.Join("..", "..", "scripts", "relay-join.sh"))
	if err != nil {
		t.Fatal(err)
	}
	peer := "relay-peer 10.77.0.2 10.77.0.0/24 " + relayKey('h') + " 203.0.113.9:40000 1420"
	stub := bashStubDir(t, map[string]string{
		// exec NAME -- bash -s -- ARGS...
		"sortie": `echo "$*" >>"$CALLS"
if [[ $2 == hub ]]; then cat >/dev/null; [[ -n $PEER ]] || { echo "relay down" >&2; exit 1; }; echo login noise; echo "$PEER"; exit; fi
[[ $2 != broken ]] || { echo "no such session" >&2; exit 1; }
shift 3; exec "$@"`,
		"id": "echo 0", "install": "exit 0", "sleep": "exit 0",
		"sh": `echo "relay-key ` + relayKey('w') + `"`,
		"ip": `echo "ip $*" >>"$CALLS"`,
		"wg": `echo "wg $*" >>"$CALLS"; case $3 in peers) echo ` + relayKey('o') + ` ;; latest-handshakes) printf 'key\t%s\n' "$HANDSHAKE" ;; esac`,
	})
	run := func(t *testing.T, env []string, args ...string) (string, string, error) {
		t.Helper()
		calls := filepath.Join(t.TempDir(), "calls")
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, bash, append([]string{script}, args...)...)
		cmd.Env = append([]string{"PATH=" + stub + ":" + os.Getenv("PATH"), "TMPDIR=" + t.TempDir(), "CALLS=" + calls, "PEER=" + peer, "HANDSHAKE=1798166484"}, env...)
		out, err := cmd.CombinedOutput()
		got, _ := os.ReadFile(calls)
		return string(out), string(got), err
	}
	t.Run("joins", func(t *testing.T) {
		out, calls, err := run(t, nil, "hub", "w1")
		if err != nil || out != "w1\t10.77.0.2\n" {
			t.Fatalf("%v: %q\n%s", err, out, calls)
		}
		for _, want := range []string{
			"exec hub -- bash -s -- w1 " + relayKey('w'),
			"wg set sortie0 peer " + relayKey('o') + " remove", // a former relay
			"peer " + relayKey('h') + " endpoint 203.0.113.9:40000 allowed-ips 10.77.0.0/24 persistent-keepalive 25",
			"ip address add 10.77.0.2/24 dev sortie0", "ip link set sortie0 mtu 1420 up",
		} {
			if !strings.Contains(calls, want) {
				t.Errorf("no %q in:\n%s", want, calls)
			}
		}
	})
	t.Run("one failure keeps the others", func(t *testing.T) {
		out, _, err := run(t, nil, "hub", "broken", "w1")
		if err == nil || !strings.Contains(out, "w1\t10.77.0.2\n") || !strings.Contains(out, "broken: no such session") {
			t.Fatalf("%v: %q", err, out)
		}
	})
	t.Run("no handshake", func(t *testing.T) {
		out, _, err := run(t, []string{"HANDSHAKE=0"}, "hub", "w1")
		if err == nil || !strings.Contains(out, "w1: no answer from the relay at 203.0.113.9:40000 (UDP)") {
			t.Fatalf("%v: %q", err, out)
		}
	})
	t.Run("relay down", func(t *testing.T) {
		out, calls, err := run(t, []string{"PEER="}, "hub", "w1")
		if err == nil || !strings.Contains(out, "w1: relay down") || strings.Contains(calls, " join ") {
			t.Fatalf("%v: %q\n%s", err, out, calls)
		}
	})
	t.Run("hostile answer", func(t *testing.T) {
		out, calls, err := run(t, []string{"PEER=relay-peer 10.77.0.2 10.77.0.0/24 $(id) 203.0.113.9:40000 1420"}, "hub", "w1")
		if err == nil || strings.Contains(calls, " join ") {
			t.Fatalf("%v: %q\n%s", err, out, calls)
		}
	})
	for _, args := range [][]string{{"hub"}, {"hub", "w1", "w1"}, {"hub", "hub"}, {"hub", "a;b"}, {"--help"}} {
		if out, calls, err := run(t, nil, args...); err == nil || calls != "" {
			t.Errorf("%q: %v %q %s", args, err, out, calls)
		}
	}
}

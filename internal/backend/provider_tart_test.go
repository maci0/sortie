package backend

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/maci0/sortie/internal/session"
)

const fakeTart = `cd "$TART_STATE" || exit 9
echo "tart $*" >>calls
case "$1" in
  list)
    if [[ -e vm && -e state ]]; then
      jq -cn --arg name "$(<vm)" --arg st "$(<state)" '[{Name: $name, State: $st}]'
    else
      echo '[]'
    fi ;;
  clone)
    echo "$3" >vm
    echo stopped >state ;;
  set)
    echo "$*" >>set_args ;;
  run)
    echo running >state ;;
  ip)
    echo '192.168.64.12' ;;
  stop)
    echo stopped >state ;;
  delete)
    rm -f vm state ;;
  *)
    echo "unexpected tart: $*" >&2; exit 9 ;;
esac
`

const fakeKeyscan = `echo "192.168.64.12 $TART_HOST_KEY"
`

const fakeSSH = `cd "$TART_STATE" || exit 9
echo "ssh $*" >>calls
while [[ $1 == -* ]]; do
  if [[ $1 == -- ]]; then shift; break; fi
  if [[ $1 == -o ]]; then shift 2; else shift; fi
done
host=$1; shift
echo "$host" >last_host
if [[ $1 == nohup* ]]; then
  echo running >state
  exit 0
fi
exec "$@"
`

func installTartProvider(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the provider is a bash script")
	}
	for _, tool := range []string{"bash", "jq"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " not on PATH")
		}
	}
	if out, err := exec.Command("bash", "-c", `((BASH_VERSINFO[0] >= 5))`).CombinedOutput(); err != nil {
		t.Skipf("bash is older than 5: %s", out)
	}
	script, err := filepath.Abs(filepath.Join("..", "..", "scripts", "sortie-provider-tart.sh"))
	if err != nil {
		t.Fatal(err)
	}
	bin, state := t.TempDir(), t.TempDir()
	if err := os.Symlink(script, filepath.Join(bin, ProviderBinary("tart"))); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"tart":        fakeTart,
		"ssh-keyscan": fakeKeyscan,
		"ssh":         fakeSSH,
		"sleep":       "exit 0\n",
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/usr/bin/env bash\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("TART_STATE", state)
	t.Setenv("TART_HOST_KEY", genTestPubKey(t))
	t.Setenv("SORTIE_TART_HOST", "")
	return state
}

func tartBackend(t *testing.T, options ...string) Backend {
	t.Helper()
	parsed, err := ParseProviderOpts(options)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := EncodeProviderOpts(parsed)
	if err != nil {
		t.Fatal(err)
	}
	b, err := New("provider", map[string]string{"provider": "tart", "provider_opts": encoded})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestTartProviderLifecycle(t *testing.T) {
	state := installTartProvider(t)
	b := tartBackend(t, "image=macos-sortie-base", "user=macuser", "cpu=4", "memory=8192", "disk=60")
	s := &session.Session{ID: "20270102-010101", Backend: "provider"}
	env := Env{PubKey: genTestPubKey(t)}

	if err := b.Provision(t.Context(), s, env); err != nil {
		t.Fatalf("Provision: %v", err)
	}
	if s.Agent != "sortie-20270102-010101" || s.Addr != "192.168.64.12:22" || s.User != "macuser" || !strings.HasPrefix(s.HostKey, "ssh-ed25519 ") {
		t.Fatalf("session: %+v", s)
	}
	if got := readState(t, state, "set_args"); !strings.Contains(got, "--cpu 4 --memory 8192 --disk-size 60") {
		t.Fatalf("set_args = %q", got)
	}
	if got := b.Status(t.Context(), s); got != Running {
		t.Fatalf("status = %s", got)
	}

	// Idempotent re-provision must reuse the existing VM without cloning again.
	again := &session.Session{ID: s.ID, Backend: "provider"}
	if err := b.Provision(t.Context(), again, env); err != nil {
		t.Fatalf("idempotent Provision: %v", err)
	}
	if again.Addr != s.Addr || again.HostKey != s.HostKey || strings.Count(readState(t, state, "calls"), "tart clone ") != 1 {
		t.Fatalf("repeated launch: %+v", again)
	}

	for range 2 {
		if err := b.Release(t.Context(), s); err != nil {
			t.Fatalf("Release: %v", err)
		}
	}
	if got := b.Status(t.Context(), s); got != Stopped {
		t.Fatalf("status after release = %s", got)
	}
}

func TestTartProviderRemoteHost(t *testing.T) {
	state := installTartProvider(t)
	b := tartBackend(t, "host=mac-mini", "image=macos-sortie-base")
	s := &session.Session{ID: "20270102-020202", Backend: "provider"}
	env := Env{PubKey: genTestPubKey(t)}

	if err := b.Provision(t.Context(), s, env); err != nil {
		t.Fatalf("Provision: %v", err)
	}
	if s.Agent != "mac-mini:sortie-20270102-020202" {
		t.Fatalf("handle = %q", s.Agent)
	}
	if got := strings.TrimSpace(readState(t, state, "last_host")); got != "mac-mini" {
		t.Fatalf("last_host = %q", got)
	}
	if err := b.Release(t.Context(), s); err != nil {
		t.Fatalf("Release: %v", err)
	}
}

func TestTartProviderFailures(t *testing.T) {
	installTartProvider(t)
	env := Env{PubKey: genTestPubKey(t)}
	for _, opt := range []string{"bogus=1", "host=user@mac", "cpu=99", "memory=512", "ip-wait=1"} {
		b := tartBackend(t, opt)
		s := &session.Session{ID: "20270102-030303", Backend: "provider"}
		if err := b.Provision(t.Context(), s, env); err == nil {
			t.Errorf("Provision with %s succeeded, want error", opt)
		}
	}
}

package backend

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/maci0/sortie/internal/session"
)

func genTestPubKey(t *testing.T) string {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sp, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sp)))
}

func writeStubProvider(t *testing.T, name, script string) {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, ProviderBinary(name))
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestProviderOptionsAndRegistration(t *testing.T) {
	t.Parallel()
	if _, err := New("provider", map[string]string{}); err == nil {
		t.Error("provider without name succeeded")
	}
	if _, err := New("provider", map[string]string{"provider": "../evil"}); err == nil {
		t.Error("provider with traversal name succeeded")
	}
	opts, err := ParseProviderOpts([]string{"size=large", "param=a=1", "param=b=2"})
	if err != nil {
		t.Fatalf("ParseProviderOpts: %v", err)
	}
	if len(opts["param"]) != 2 || opts["size"][0] != "large" {
		t.Fatalf("unexpected opts: %#v", opts)
	}
	for _, bad := range []string{"noequals", "=val", "k y=v", "k\n=v", "k=v\x00"} {
		if _, err := ParseProviderOpts([]string{bad}); err == nil {
			t.Errorf("ParseProviderOpts accepted %q", bad)
		}
	}
	enc, err := EncodeProviderOpts(opts)
	if err != nil {
		t.Fatal(err)
	}
	b, err := New("provider", map[string]string{"provider": "demo-box", "provider_opts": enc})
	if err != nil {
		t.Fatalf("New provider: %v", err)
	}
	if b.Cloud() {
		t.Error("provider.Cloud() = true, want false")
	}
}

func TestProviderLifecycle(t *testing.T) {
	hk := genTestPubKey(t)
	reqCapture := filepath.Join(t.TempDir(), "req.json")
	relCapture := filepath.Join(t.TempDir(), "released.txt")

	writeStubProvider(t, "testbox", `
case "$1" in
  provision)
    cat > "`+reqCapture+`"
    echo "ordering machine" >&2
    printf '{"handle":"vm-123"}\n'
    echo "machine ready" >&2
    printf '{"handle":"vm-123","addr":"10.20.30.40:2222","user":"runner","host_key":"`+hk+`"}\n'
    ;;
  status)
    if [ "$2" = "vm-123" ]; then
      printf '{"status":"running"}\n'
    else
      printf '{"status":"stopped","detail":"gone"}\n'
    fi
    ;;
  release)
    echo "$2" > "`+relCapture+`"
    ;;
  *)
    echo "bad subcmd" >&2
    exit 2
    ;;
esac
`)

	enc, err := EncodeProviderOpts(map[string][]string{"tier": {"medium"}})
	if err != nil {
		t.Fatal(err)
	}
	b, err := New("provider", map[string]string{"provider": "testbox", "provider_opts": enc})
	if err != nil {
		t.Fatal(err)
	}

	s := &session.Session{ID: "20261210-130000", Backend: "provider", Provider: "testbox"}
	var persistedHandles []string
	var logBuf bytes.Buffer
	pub := genTestPubKey(t)
	err = b.Provision(context.Background(), s, Env{
		PubKey: pub,
		Log:    &logBuf,
		Persist: func(cur *session.Session) error {
			persistedHandles = append(persistedHandles, cur.Agent)
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Provision: %v", err)
	}
	if len(persistedHandles) != 1 || persistedHandles[0] != "vm-123" {
		t.Errorf("persisted handles = %v, want [vm-123]", persistedHandles)
	}
	if s.Transport != session.TransportSSH || s.Addr != "10.20.30.40:2222" || s.User != "runner" || s.HostKey != hk || s.Agent != "vm-123" {
		t.Errorf("unexpected session after Provision: %+v", s)
	}
	if !strings.Contains(logBuf.String(), "==> testbox: ordering machine") {
		t.Errorf("progress log missing provider stderr: %q", logBuf.String())
	}

	rawReq, err := os.ReadFile(reqCapture)
	if err != nil {
		t.Fatal(err)
	}
	var gotReq providerProvisionReq
	if err := json.Unmarshal(rawReq, &gotReq); err != nil {
		t.Fatalf("unmarshal req: %v", err)
	}
	if gotReq.Protocol != 1 || gotReq.SessionID != s.ID || gotReq.PubKey != pub || gotReq.Options["tier"][0] != "medium" {
		t.Errorf("unexpected provision request: %+v", gotReq)
	}

	if st, err := StatusErrOf(context.Background(), b, s); err != nil || st != Running {
		t.Errorf("StatusErrOf = (%q, %v), want (running, nil)", st, err)
	}

	if err := b.Release(context.Background(), s); err != nil {
		t.Fatalf("Release: %v", err)
	}
	relBytes, err := os.ReadFile(relCapture)
	if err != nil || strings.TrimSpace(string(relBytes)) != "vm-123" {
		t.Errorf("released = %q (%v), want vm-123", string(relBytes), err)
	}
}

func TestProviderEarlyHandlePersistedOnFailure(t *testing.T) {
	writeStubProvider(t, "failmid", `
printf '{"handle":"vm-orphan"}\n'
echo "boot timed out" >&2
exit 1
`)
	b, err := New("provider", map[string]string{"provider": "failmid"})
	if err != nil {
		t.Fatal(err)
	}
	s := &session.Session{ID: "20261210-130001", Backend: "provider", Provider: "failmid"}
	persisted := ""
	err = b.Provision(context.Background(), s, Env{
		Persist: func(cur *session.Session) error {
			persisted = cur.Agent
			return nil
		},
	})
	if err == nil || !strings.Contains(err.Error(), "boot timed out") {
		t.Fatalf("Provision err = %v, want boot timed out", err)
	}
	if persisted != "vm-orphan" || s.Agent != "vm-orphan" {
		t.Errorf("early handle lost on failure: persisted=%q s.Agent=%q", persisted, s.Agent)
	}
}

func TestProviderRejectsBadResponses(t *testing.T) {
	hk1 := genTestPubKey(t)
	hk2 := genTestPubKey(t)
	cases := []struct {
		name   string
		stdout string
		want   string
	}{
		{"bad handle", `{"handle":"-evil","addr":"10.0.0.1:22"}`, "invalid machine handle"},
		{"bad addr", `{"handle":"vm-1","addr":"user@10.0.0.1:22"}`, "must not include user@"},
		{"bad host_key", `{"handle":"vm-1","addr":"10.0.0.1:22","host_key":"bogus"}`, "invalid host_key"},
		{"bad host_key without addr", "{\"handle\":\"vm-1\",\"host_key\":\"bogus\"}\n{\"handle\":\"vm-1\",\"addr\":\"10.0.0.1:22\"}", "invalid host_key"},
		{"missing addr", `{"handle":"vm-1"}`, "omitted addr"},
		{"missing handle", `{"addr":"10.0.0.1:22"}`, "omitted handle"},
		{"conflicting handle", "{\"handle\":\"vm-1\"}\n{\"handle\":\"vm-2\",\"addr\":\"10.0.0.1:22\"}", "conflicting handles"},
		{"conflicting addr", "{\"handle\":\"vm-1\",\"addr\":\"10.0.0.1:22\"}\n{\"handle\":\"vm-1\",\"addr\":\"10.0.0.2:22\"}", "conflicting addr"},
		{"conflicting host_key", "{\"handle\":\"vm-1\",\"addr\":\"10.0.0.1:22\",\"host_key\":\"" + hk1 + "\"}\n{\"handle\":\"vm-1\",\"addr\":\"10.0.0.1:22\",\"host_key\":\"" + hk2 + "\"}", "conflicting host_key"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			writeStubProvider(t, "badprov", "printf '%s\\n' '"+tc.stdout+"'\n")
			b, err := New("provider", map[string]string{"provider": "badprov"})
			if err != nil {
				t.Fatal(err)
			}
			s := &session.Session{ID: "20261210-130002", Backend: "provider", Provider: "badprov"}
			if err := b.Provision(context.Background(), s, Env{}); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Provision err = %v, want %q", err, tc.want)
			}
		})
	}

	// A follow-up line omitting host_key must not wipe an earlier host_key pin.
	writeStubProvider(t, "keeppin", "printf '%s\\n' '{\"handle\":\"vm-1\",\"addr\":\"10.0.0.1:22\",\"host_key\":\""+hk1+"\"}' '{\"handle\":\"vm-1\",\"addr\":\"10.0.0.1:22\"}'\n")
	b, err := New("provider", map[string]string{"provider": "keeppin"})
	if err != nil {
		t.Fatal(err)
	}
	s := &session.Session{ID: "20261210-130002", Backend: "provider", Provider: "keeppin"}
	if err := b.Provision(context.Background(), s, Env{}); err != nil {
		t.Fatalf("Provision keeppin: %v", err)
	}
	if s.HostKey != hk1 {
		t.Errorf("HostKey = %q, want preserved %q", s.HostKey, hk1)
	}
}

// A retry of Provision on a session that already records the handle and
// address is a no-op. Asking the plugin again would start a second machine
// that s.Agent no longer names, so nothing could release it.
func TestProviderProvisionRerunConverges(t *testing.T) {
	calls := filepath.Join(t.TempDir(), "calls.txt")
	hk := genTestPubKey(t)
	writeStubProvider(t, "rerunbox", `
case "$1" in
  provision)
    echo call >> "`+calls+`"
    printf '{"handle":"vm-1","addr":"10.0.0.1:22","host_key":"`+hk+`"}\n'
    ;;
esac
`)
	b, err := New("provider", map[string]string{"provider": "rerunbox"})
	if err != nil {
		t.Fatal(err)
	}
	s := &session.Session{ID: "20261210-130003", Backend: "provider", Provider: "rerunbox"}
	env := Env{PubKey: genTestPubKey(t)}
	if err := b.Provision(context.Background(), s, env); err != nil {
		t.Fatalf("first Provision: %v", err)
	}
	first := struct{ agent, addr, user, hostKey string }{s.Agent, s.Addr, s.User, s.HostKey}
	if err := b.Provision(context.Background(), s, env); err != nil {
		t.Fatalf("second Provision: %v", err)
	}
	after := struct{ agent, addr, user, hostKey string }{s.Agent, s.Addr, s.User, s.HostKey}
	if after != first {
		t.Errorf("rerun changed the session: %+v -> %+v", first, after)
	}
	raw, err := os.ReadFile(calls)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(string(raw), "call"); got != 1 {
		t.Errorf("plugin provisioned %d times, want 1", got)
	}
}

// Without a recorded address the plugin is asked again, and the request names
// the same logical operation so a conforming plugin can return the machine it
// already made.
func TestProviderProvisionReplayKeepsSessionID(t *testing.T) {
	reqs := filepath.Join(t.TempDir(), "reqs")
	writeStubProvider(t, "replaybox", `
case "$1" in
  provision)
    cat >> "`+reqs+`"
    echo >> "`+reqs+`"
    printf '{"handle":"vm-1","addr":"10.0.0.1:22"}\n'
    ;;
esac
`)
	b, err := New("provider", map[string]string{"provider": "replaybox"})
	if err != nil {
		t.Fatal(err)
	}
	s := &session.Session{ID: "20261210-130004", Backend: "provider", Provider: "replaybox"}
	env := Env{PubKey: genTestPubKey(t)}
	if err := b.Provision(context.Background(), s, env); err != nil {
		t.Fatalf("first Provision: %v", err)
	}
	s.Addr = "" // a crash before the address was recorded
	if err := b.Provision(context.Background(), s, env); err != nil {
		t.Fatalf("replay Provision: %v", err)
	}
	raw, err := os.ReadFile(reqs)
	if err != nil {
		t.Fatal(err)
	}
	var got []providerProvisionReq
	for i, line := range strings.Split(string(raw), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var req providerProvisionReq
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			t.Fatalf("request %d: %v", i, err)
		}
		got = append(got, req)
	}
	if len(got) != 2 {
		t.Fatalf("provision requests = %d, want 2", len(got))
	}
	for i, req := range got {
		if req.SessionID != s.ID {
			t.Errorf("request %d session_id = %q, want %q", i, req.SessionID, s.ID)
		}
	}
}

//go:build unix

package cli

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/maci0/sortie/internal/session"
)

func TestNomadIdleRequiresPositiveEvidence(t *testing.T) {
	st := session.Store{Dir: t.TempDir()}
	for _, tc := range []struct {
		nodes, jobs string
		busy        bool
	}{
		{"[]", "[]", false},
		{`[{"Status":"down"}]`, `[{"Status":"dead"}]`, false},
		{`[{"Status":"ready"}]`, "[]", true},
		{"[]", `[{"Status":"pending"}]`, true},
		{"[]", `[{"Status":"running"}]`, true},
		{"null", "[]", true}, {"[]", "error", true},
	} {
		read := func(path string, v any) bool {
			raw := tc.nodes
			if path == "jobs?namespace=*" {
				raw = tc.jobs
			}
			return json.Unmarshal([]byte(raw), v) == nil
		}
		if nomadBusy(st, read) != tc.busy {
			t.Fatalf("%+v", tc)
		}
	}
	if err := st.Save(&session.Session{ID: "1207-155553", Backend: "ssh", Profile: "nomad", NomadIP: "127.0.0.1"}); err != nil {
		t.Fatal(err)
	}
	if !nomadBusy(st, func(string, any) bool { t.Fatal("worker is still provisioning"); return false }) {
		t.Fatal("premature shutdown")
	}
}

func TestNomadStopRefusesForeignServerAndBusyJobs(t *testing.T) {
	store := session.Store{Dir: t.TempDir()}
	dir := filepath.Join(store.Dir, "nomad")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	request := filepath.Join(dir, nomadStopRequest)
	const name = "sortie-XXXXXXXXXXXX"
	old := localNomad
	t.Cleanup(func() { localNomad = old })
	for _, tc := range []struct {
		name, reported, jobs string
		accept               bool
	}{
		{"foreign server", "other", "[]", false},
		{"queued job", name, `[{"Status":"pending"}]`, false},
		{"empty owned server", name, "[]", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			localNomad = &http.Client{Transport: nomadTestTransport(func(r *http.Request) (string, error) {
				switch r.URL.Path {
				case "/v1/agent/self":
					return fmt.Sprintf(`{"Config":{"NodeName":%q}}`, tc.reported), nil
				case "/v1/status/leader":
					return `"127.0.0.1:4647"`, nil
				case "/v1/nodes":
					return "[]", nil
				case "/v1/jobs":
					if r.URL.Query().Get("namespace") != "*" {
						t.Fatal("stop must check jobs across namespaces")
					}
					return tc.jobs, nil
				}
				return "", fmt.Errorf("unexpected Nomad endpoint %s", r.URL.Path)
			})}
			if err := os.WriteFile(request, nil, 0600); err != nil {
				t.Fatal(err)
			}
			unlock, ok := acceptNomadStopRequest(t.Context(), dir, name, store)
			if ok {
				unlock()
			}
			if ok != tc.accept {
				t.Fatalf("accepted = %t, want %t", ok, tc.accept)
			}
			if !ok {
				if _, err := os.Stat(request); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("rejected request still pending: %v", err)
				}
			}
		})
	}
}

type nomadTestTransport func(*http.Request) (string, error)

func (respond nomadTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	body, err := respond(req)
	if err != nil {
		return nil, err
	}
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func TestNomadStatusStopAndLogsDispatch(t *testing.T) {
	store := session.Store{Dir: t.TempDir()}
	dir := filepath.Join(store.Dir, "nomad")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "server.log"), []byte("server log\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ action, want string }{
		{"status", "nomad stopped\n"},
		{"stop", "nomad stopped\n"},
		{"logs", "server log\n"},
	} {
		var out strings.Builder
		a := App{Store: store, Out: &out, Err: io.Discard}
		if err := a.dispatch(t.Context(), []string{"nomad", tc.action}); err != nil || out.String() != tc.want {
			t.Fatalf("nomad %s: %q, %v", tc.action, out.String(), err)
		}
	}
}

// On macOS the server outlives a supervisor that was killed.
func TestNomadStopEndsServerWithoutSupervisor(t *testing.T) {
	copyTestTool(t, "ps")
	store := session.Store{Dir: t.TempDir()}
	dir := filepath.Join(store.Dir, "nomad")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	name := "sortie-" + rand.Text()[:12]
	copyTestWrite(t, filepath.Join(dir, "lease"), name, 0600)
	lease, err := os.Open(filepath.Join(dir, "lease"))
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	if err := syscall.Flock(int(lease.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	copyTestWrite(t, nomadPath(dir), "#!/bin/sh\nread -r line\n", 0700)
	server := nomadCommand(dir, name)
	server.ExtraFiles = []*os.File{lease}
	stdin, err := server.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	lease.Close()
	done := make(chan error, 1)
	go func() { done <- server.Wait() }()

	jobs := `[{"Status":"running"}]`
	old := localNomad
	t.Cleanup(func() { localNomad = old })
	localNomad = &http.Client{Transport: nomadTestTransport(func(r *http.Request) (string, error) {
		switch r.URL.Path {
		case "/v1/agent/self":
			return fmt.Sprintf(`{"Config":{"NodeName":%q}}`, name), nil
		case "/v1/status/leader":
			return `"127.0.0.1:4647"`, nil
		case "/v1/nodes":
			return "[]", nil
		case "/v1/jobs":
			return jobs, nil
		}
		return "", fmt.Errorf("unexpected Nomad endpoint %s", r.URL.Path)
	})}
	var out strings.Builder
	a := App{Store: store, Out: &out, Err: io.Discard}
	if err := a.dispatch(t.Context(), []string{"nomad", "stop"}); !errors.Is(err, errNomadBusy) {
		t.Fatalf("stop with a running job: %v", err)
	}
	select {
	case err := <-done:
		t.Fatalf("stop ended a busy server: %v", err)
	default:
	}
	jobs = "[]"
	if err := a.dispatch(t.Context(), []string{"nomad", "stop"}); err != nil || out.String() != "nomad stopped\n" {
		t.Fatalf("stop: %q, %v", out.String(), err)
	}
	exit, ok := errors.AsType[*exec.ExitError](<-done)
	if !ok || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGTERM {
		t.Fatalf("server ended with %v, want SIGTERM", exit)
	}
}

func TestOrphanedNomad(t *testing.T) {
	const server = "/state dir/nomad agent -config=server.hcl -data-dir=/state dir/data -node=sortie-A -log-level=warn\n"
	for name, tc := range map[string]struct {
		processes string
		want      int
	}{
		"supervisor killed":  {"    1     0 /sbin/launchd\n   20     1 " + server, 20},
		"supervisor running": {"   20    10 " + server + "   10     1 " + supervisor + " sortie-A 10m0s\n", 0},
		"other server":       {"   20     1 " + strings.Replace(server, "sortie-A", "sortie-B", 1), 0},
		"mentions the name":  {"   20     1 grep -- -node=sortie-A x\n   21     1 vi\n", 0},
		"no process list":    {"", 0},
	} {
		if got := orphanedNomad(tc.processes, "sortie-A"); got != tc.want {
			t.Errorf("%s: process %d, want %d", name, got, tc.want)
		}
	}
}

// Startup waits for a leader at ip:4647, and Nomad reports the leader at its
// advertised Serf address.
func TestNomadServerConfigAdvertisesOneAddress(t *testing.T) {
	config := nomadServerConfig("10.1.1.2")
	for _, want := range []string{`bind_addr = "127.0.0.1"`, `http = "127.0.0.1"`, `rpc = "10.1.1.2"`, `serf = "10.1.1.2"`} {
		if !strings.Contains(config, want) {
			t.Errorf("config has no %s:\n%s", want, config)
		}
	}
}

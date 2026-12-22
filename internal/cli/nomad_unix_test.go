//go:build unix

package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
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
		{"status", "stopped\n"},
		{"stop", "stopped\n"},
		{"logs", "server log\n"},
	} {
		var out strings.Builder
		a := App{Store: store, Out: &out, Err: io.Discard}
		if err := a.dispatch(t.Context(), []string{"nomad", tc.action}); err != nil || out.String() != tc.want {
			t.Fatalf("nomad %s: %q, %v", tc.action, out.String(), err)
		}
	}
}

package backend

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/maci0/sortie/internal/ntfy"
	"github.com/maci0/sortie/internal/session"
)

func TestGrokCreateReconciliation(t *testing.T) {
	for _, tc := range []struct {
		name                          string
		code                          int
		body, status                  string
		wantSuccess, wantID, rejected bool
	}{
		{"gateway", 502, "", "RUNNING", true, true, false},
		{"truncated", 200, "bad", "QUEUED", true, true, false},
		{"ended", 503, "", "ERROR", false, true, false},
		{"not found", 502, "", "missing", false, false, false},
		{"refused", 429, "reached the limit", "", false, false, true},
		{"logged out", 401, "", "", false, false, true},
		{"unrelated error", 400, "invalid request", "", false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requested string
			var creates, checks int
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				switch r.URL.Path {
				case "/" + grokStartMethod:
					creates++
					requested = string(protoBytesField(body, 22))
					w.WriteHeader(tc.code)
					fmt.Fprint(w, tc.body)
				case "/GetBackgroundComposerInfo":
					checks++
					if !ValidGrokAgentID(requested) || !strings.Contains(string(body), requested) {
						t.Error("did not look up the requested agent")
					}
					if tc.status == "missing" {
						http.NotFound(w, r)
						return
					}
					fmt.Fprintf(w, `{"composer":{"composer":{"status":"BACKGROUND_COMPOSER_STATUS_%s"}}}`, tc.status)
				default:
					t.Errorf("unexpected call %s", r.URL.Path)
				}
			}))
			defer srv.Close()
			stubRPC(t, srv)
			s := &session.Session{Repo: "o/r", Branch: "main"}
			err := (grok{}).launch(t.Context(), s, "prompt")
			_, rejected := errors.AsType[*ProvisionNotStarted](err)
			if (err == nil) != tc.wantSuccess || rejected != tc.rejected || (s.Agent != "") != tc.wantID || tc.wantID && s.Agent != requested {
				t.Fatalf("agent %q, error %v, rejected %t", s.Agent, err, rejected)
			}
			wantChecks := 0
			if tc.status != "" {
				wantChecks++
			}
			if creates != 1 || checks != wantChecks {
				t.Fatalf("creates %d, checks %d", creates, checks)
			}
		})
	}
}

func TestGrokFailureBeforeCreate(t *testing.T) {
	old := rpcToken
	defer func() { rpcToken = old }()
	calls := 0
	unavailable := errors.New("login unavailable")
	rpcToken = func() (string, error) {
		calls++
		return "", unavailable
	}
	for _, tc := range []struct {
		name      string
		key       string
		wantCalls int
	}{
		{"invalid key", "", 0},
		{"no login", "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls = 0
			s := &session.Session{Backend: "grok", Repo: "o/r", Branch: "main"}
			err := (grok{}).Provision(t.Context(), s, Env{PubKey: tc.key, Rendezvous: NtfyRendezvous{ntfy.Default()}})
			if _, ok := errors.AsType[*ProvisionNotStarted](err); !ok || calls != tc.wantCalls || s.Agent != "" {
				t.Fatalf("pre-create failure: %v, login attempts %d, agent %q", err, calls, s.Agent)
			}
			if tc.wantCalls > 0 && !errors.Is(err, unavailable) {
				t.Fatalf("lost login error: %v", err)
			}
		})
	}
}

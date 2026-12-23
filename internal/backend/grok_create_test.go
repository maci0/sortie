package backend

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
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
		{"unrecognized state", 502, "", "SOME_FUTURE_STATE", false, true, false},
		{"not found", 502, "", "missing", false, true, false},
		{"refused", 429, "reached the limit", "", false, false, true},
		{"logged out", 401, "", "", false, false, true},
		{"rate limited", 429, "slow down", "unknown agent", false, false, true},
		{"refused, lookup fails", 400, "invalid request", "missing", false, true, false},
		{"timed out", 408, "", "unknown agent", false, true, false},
		{"lost reply, not visible yet", 502, "", "unknown agent", false, true, false},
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
					switch tc.status {
					case "missing":
						http.NotFound(w, r)
						return
					case "unknown agent":
						http.Error(w, "Background composer not found.", http.StatusNotFound)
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

// Ctrl-C while the environment is prepared ends the launch before the create request. No machine
// can exist, so the launch must not be kept as one that may have started.
func TestGrokCancelBeforeCreate(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	calls := fakeGrokRPC(t, func(string, string) string { return `{}` })
	ctx, cancel := context.WithCancel(t.Context())
	s := &session.Session{Backend: "grok", Repo: "o/r", Branch: "main"}
	err := (grok{}).Provision(ctx, s, Env{
		PubKey: "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=",
		PrepareGrok: func() bool {
			cancel()
			return true
		},
		Rendezvous: NtfyRendezvous{ntfy.Default()},
	})
	if _, ok := errors.AsType[*ProvisionNotStarted](err); !ok || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled before the create: %v, want a canceled launch that never started", err)
	}
	if s.Agent != "" || len(*calls) != 0 {
		t.Fatalf("agent %q, calls %v", s.Agent, *calls)
	}
}

// A launcher that dies while Grok answers the create request must leave the agent's ID behind: the VM
// may run, and before nameAgent nothing else tells it from the account's other agents.
func TestGrokSavesAgentBeforeCreate(t *testing.T) {
	const key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
	saved, creates := "", 0
	fakeGrokRPC(t, func(method, body string) string {
		if method == grokStartMethod {
			creates++
			if requested := string(protoBytesField([]byte(body), 22)); saved != requested {
				t.Errorf("requested agent %q with %q saved", requested, saved)
			}
		}
		return `{}`
	})
	provision := func(persist func(*session.Session) error) (*session.Session, error) {
		s := &session.Session{Backend: "grok", Repo: "o/r", Branch: "main"}
		err := (grok{}).Provision(t.Context(), s, Env{PubKey: key, Rendezvous: NtfyRendezvous{ntfy.Default()}, Persist: persist})
		return s, err
	}
	s, err := provision(func(s *session.Session) error { saved = s.Agent; return nil })
	if err == nil || creates != 1 || s.Agent != saved {
		t.Fatalf("agent %q, saved %q, creates %d, %v", s.Agent, saved, creates, err)
	}
	// Without the record there must be no agent.
	full := errors.New("disk full")
	s, err = provision(func(s *session.Session) error {
		if s.Agent != "" {
			return full
		}
		return nil
	})
	if _, ok := errors.AsType[*ProvisionNotStarted](err); !ok || !errors.Is(err, full) || s.Agent != "" || creates != 1 {
		t.Fatalf("agent %q, creates %d, %v; want a launch that never started", s.Agent, creates, err)
	}
}

// A create that reached no server started nothing. One whose connection broke afterwards may have.
func TestGrokCreateWithoutConnection(t *testing.T) {
	oldToken, oldClient, oldBase := rpcToken, rpcHTTPClient, rpcBackoffBase
	t.Cleanup(func() { rpcToken, rpcHTTPClient, rpcBackoffBase = oldToken, oldClient, oldBase })
	rpcToken = func() (string, error) { return "tok", nil }
	rpcBackoffBase = 0
	for op, notStarted := range map[string]bool{"dial": true, "proxyconnect": true, "read": false} {
		t.Run(op, func(t *testing.T) {
			rpcHTTPClient = &http.Client{Transport: bootTransport(func(*http.Request) (*http.Response, error) {
				return nil, &net.OpError{Op: op, Net: "tcp", Err: errors.New("unreachable")}
			})}
			s := &session.Session{Repo: "o/r", Branch: "main"}
			err := (grok{}).launch(t.Context(), s, "prompt")
			if _, ok := errors.AsType[*ProvisionNotStarted](err); err == nil || ok != notStarted {
				t.Fatalf("error %v, not started = %v, want %v", err, ok, notStarted)
			}
		})
	}
}

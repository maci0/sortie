package backend

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/ntfy"
	"github.com/maci0/sortie/internal/retry"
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

// Grok turns away starts that follow too quickly. No agent exists then, so the same request goes again.
// After any other error an agent may exist, and a repeat could start another.
func TestGrokStartRateLimit(t *testing.T) {
	const limited = 429
	for _, tc := range []struct {
		name          string
		replies       []int // the last one repeats
		lookup        string
		creates       int
		started, kept bool
	}{
		{"passes", []int{limited, limited, 200}, "", 3, true, true},
		{"stays", []int{limited}, "", retry.Network.Attempts, false, false},
		{"gateway error follows", []int{limited, 502}, "", 2, false, true},
		{"gateway error, agent runs", []int{limited, 502}, "RUNNING", 2, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/"+grokStartMethod {
					if tc.lookup == "" {
						http.Error(w, "Background composer not found.", http.StatusNotFound)
						return
					}
					fmt.Fprintf(w, `{"composer":{"composer":{"status":"BACKGROUND_COMPOSER_STATUS_%s"}}}`, tc.lookup)
					return
				}
				body, _ := io.ReadAll(r.Body)
				requests = append(requests, string(body))
				switch code := tc.replies[min(len(requests), len(tc.replies))-1]; code {
				case 200:
					w.Write(appendProtoBytes(nil, 1, appendProtoBytes(nil, 1, protoBytesField(body, 22))))
				case limited:
					w.Header().Set("Retry-After", "7")
					w.WriteHeader(code)
					fmt.Fprint(w, `{"code":"resource_exhausted","message":"Rate limit exceeded for starting cloud agents"}`)
				default:
					w.WriteHeader(code)
				}
			}))
			defer srv.Close()
			stubRPC(t, srv)
			var waits []time.Duration
			SetRPCSleep(func(_ context.Context, d time.Duration) error {
				waits = append(waits, d)
				return nil
			})
			t.Cleanup(func() { SetRPCSleep(nil) })
			s := &session.Session{Repo: "o/r", Branch: "main"}
			err := (grok{}).launch(t.Context(), s, "prompt")
			_, rejected := errors.AsType[*ProvisionNotStarted](err)
			if (err == nil) != tc.started || (s.Agent != "") != tc.kept || rejected != !tc.kept {
				t.Fatalf("agent %q, error %v, rejected %t", s.Agent, err, rejected)
			}
			if len(requests) != tc.creates || len(slices.Compact(slices.Clone(requests))) != 1 {
				t.Fatalf("%d start requests, want %d identical ones", len(requests), tc.creates)
			}
			if len(waits) != tc.creates-1 || waits[0] != 7*time.Second {
				t.Errorf("waits %v, want at least Retry-After between requests", waits)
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

func TestGrokStartDoesNotLeakRetryPermanent(t *testing.T) {
	for _, code := range []int{http.StatusUnauthorized, http.StatusBadRequest, http.StatusBadGateway} {
		t.Run(fmt.Sprintf("HTTP_%d", code), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(code)
				fmt.Fprint(w, `{"message":"denied"}`)
			}))
			defer srv.Close()
			stubRPC(t, srv)
			err := rpcPayload(t.Context(), grokStartMethod, "application/proto", []byte("x"), nil)
			if err == nil {
				t.Fatal("want error")
			}
			if retry.IsPermanent(err) {
				t.Fatalf("rpcPayload leaked retry.permanent wrapper on %d: %T %v", code, err, err)
			}
		})
	}
}

func TestGrokInitialNotStartedFollowupWhenBootInactive(t *testing.T) {
	var followups int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/"+grokStartMethod):
			resp := appendProtoBytes(nil, 1, appendProtoBytes(nil, 1, []byte("bc-notstarted")))
			resp = appendProtoUint(resp, 7, 1) // initial_action_not_started = true
			w.Header().Set("Content-Type", "application/proto")
			_, _ = w.Write(resp)
		case strings.HasSuffix(r.URL.Path, "/AddAsyncFollowupBackgroundComposer"):
			followups++
			fmt.Fprint(w, `{}`)
		case strings.HasSuffix(r.URL.Path, "/ReadMachineTextFile"):
			fmt.Fprintf(w, `{"content":"%s\n"}`, testVMAddr)
		default:
			fmt.Fprint(w, `{}`)
		}
	}))
	defer srv.Close()
	stubRPC(t, srv)
	// BootRendezvous without PrepareGrok has boot.agent == "" (inactive boot), so the agent
	// must receive the prompt via Followup when initial_action_not_started is set.
	rv := &BootRendezvous{
		TailcatRendezvous: &TailcatRendezvous{Timing: &ntfy.Client{PollEvery: time.Millisecond}, listen: listenLocal(nil)},
		write:             func(context.Context, string, string, string) error { return nil },
	}
	s := &session.Session{ID: "20261226-040000", Backend: "grok", Repo: "o/r", Branch: "main", Profile: "shell"}
	err := (grok{}).Provision(t.Context(), s, Env{PubKey: bootTestKey, Rendezvous: rv})
	if err != nil {
		t.Fatalf("Provision: %v", err)
	}
	if followups != 1 {
		t.Fatalf("followups = %d, want 1 when boot is inactive and initial_action_not_started is set", followups)
	}
}

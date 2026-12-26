package backend

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/ntfy"
	"github.com/maci0/sortie/internal/session"
)

// A Grok agent that stops before posting its address usually says why in chat (a refusal, a failed
// step); Grok returns no terminal output, so the launch error quotes the agent's last message,
// on one line, controls stripped, capped.
func TestGrokLaunchFailureQuotesAgentMessage(t *testing.T) {
	long := strings.Repeat("x", 2*maxAgentMessageBytes)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/GetBackgroundComposerInfo"):
			fmt.Fprint(w, `{"composer":{"composer":{"status":"BACKGROUND_COMPOSER_STATUS_ERROR"}}}`)
		case strings.HasSuffix(r.URL.Path, "/GetBackgroundComposerConversation"):
			fmt.Fprintf(w, `{"conversation":[
				{"type":"MESSAGE_TYPE_HUMAN","text":"launch prompt"},
				{"type":"MESSAGE_TYPE_AI","text":"I won't start\nan SSH server\u001b[31m here. %s"},
				{"type":"MESSAGE_TYPE_AI","text":""}]}`, long)
		default:
			http.Error(w, "unexpected "+r.URL.Path, http.StatusNotFound)
		}
	}))
	defer srv.Close()
	stubRPC(t, srv)

	ntfySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer ntfySrv.Close()
	env := Env{
		PubKey:     "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA= me",
		Rendezvous: NtfyRendezvous{&ntfy.Client{Base: ntfySrv.URL + "/", HTTP: ntfySrv.Client(), PollEvery: time.Millisecond}},
		Log:        io.Discard,
	}
	s := &session.Session{ID: "1207-150000", Backend: "grok", Dir: "/tmp", Repo: "o/r"}
	launch := func(ctx context.Context, s *session.Session, prompt string) error {
		s.Agent = "bc-1"
		return nil
	}
	err := provisionCloud(context.Background(), grok{}, s, env, grokWaitS, launch)
	if err == nil {
		t.Fatal("provisionCloud succeeded; want the failed agent's error")
	}
	msg := err.Error()
	if !strings.Contains(msg, `agent's last message: "I won't start an SSH server`) || strings.ContainsAny(msg, "\x1b\n") {
		t.Fatalf("error %q does not quote the agent's last message on one line without controls", msg)
	}
	if strings.Contains(msg, long) {
		t.Fatalf("error carries the whole %d-byte message; want it capped at %d", len(long), maxAgentMessageBytes)
	}
}

func TestGrokBootDiagnostics(t *testing.T) {
	for _, tc := range []struct{ status, message, want string }{
		{"ERROR", "", "no agent message"},
		{"ERROR", "unavailable", "agent conversation unavailable: HTTP 403"},
		{"FINISHED", "DECLINED", "declined SSH setup"},
		{"FINISHED", "FAILED: I report DECLINED", "declined SSH setup"},
		{"FINISHED", "I can't keep this turn open for that loop", "declined SSH setup"},
		{"FINISHED", "Setup is complete.", "ended SSH setup before posting an address"},
		{"FINISHED", "unavailable", "agent conversation unavailable: HTTP 403"},
	} {
		t.Run(tc.status+tc.message, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.HasSuffix(r.URL.Path, "/GetBackgroundComposerInfo"):
					fmt.Fprintf(w, `{"composer":{"composer":{"status":"BACKGROUND_COMPOSER_STATUS_%s"}}}`, tc.status)
				case strings.HasSuffix(r.URL.Path, "/GetBackgroundComposerConversation"):
					if tc.message == "unavailable" {
						http.Error(w, "private response", http.StatusForbidden)
						return
					}
					fmt.Fprintf(w, `{"conversation":[{"type":"MESSAGE_TYPE_AI","text":%q}]}`, tc.message)
				case r.Method == http.MethodGet:
				case strings.HasSuffix(r.URL.Path, "/ReadMachineTextFile"), strings.HasSuffix(r.URL.Path, "/"+grokStreamMethod), strings.HasSuffix(r.URL.Path, "/"+grokBootMethod):
					http.Error(w, "404 Not Found", http.StatusNotFound)
				default:
					t.Errorf("unexpected follow-up: %s", r.URL.Path)
					w.WriteHeader(http.StatusBadRequest)
				}
			}))
			defer srv.Close()
			stubRPC(t, srv)
			s := &session.Session{Agent: "bc-1", Backend: "grok"}
			env := Env{Rendezvous: NtfyRendezvous{&ntfy.Client{Base: srv.URL + "/", HTTP: srv.Client(), PollEvery: time.Millisecond}}}
			err := provisionCloud(context.Background(), grok{}, s, env, grokWaitS, nil)
			if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "private response") {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
			if errors.Is(err, ErrSetupDeclined) != strings.Contains(tc.want, "declined") {
				t.Fatalf("ErrSetupDeclined does not match %v", err)
			}
			if tc.status == "ERROR" && !strings.Contains(err.Error(), "BACKGROUND_COMPOSER_STATUS_ERROR") {
				t.Fatalf("missing provider status: %v", err)
			}
		})
	}
}

func TestGrokRedactsTopicTag(t *testing.T) {
	topic := "sortie-0123456789abcdef0123456789abcdef"
	tag := bootTopicTag(topic)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"conversation":[{"type":"MESSAGE_TYPE_AI","text":"failed locking /tmp/tc-%s.lock for %s"}]}`, tag, topic)
	}))
	defer srv.Close()
	stubRPC(t, srv)
	msg, err := (grok{}).LastMessage(t.Context(), &session.Session{Agent: "bc-1", Topic: topic})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(msg, topic) || strings.Contains(msg, tag) {
		t.Fatalf("LastMessage leaked topic or tag: %q", msg)
	}
	if msg != "failed locking /tmp/tc-[redacted].lock for [redacted]" {
		t.Fatalf("LastMessage = %q", msg)
	}
}

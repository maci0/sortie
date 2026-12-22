package backend

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/ntfy"
	"github.com/maci0/sortie/internal/session"
)

type fakeCloud struct{}

func (fakeCloud) Cloud() bool     { return true }
func (fakeCloud) Workdir() string { return "/tmp" }
func (fakeCloud) Status(context.Context, *session.Session) Status {
	return Running
}
func (fakeCloud) Release(context.Context, *session.Session) error { return nil }
func (fakeCloud) Provision(context.Context, *session.Session, Env) error {
	return nil
}

// The agent id is persisted before the (long) address wait, so a kill during
// it leaves a releasable session file.
func TestProvisionPersistsAgentBeforeWait(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// No address ever: the wait times out after persist ran.
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	client := &ntfy.Client{Base: srv.URL + "/", HTTP: srv.Client(), PollEvery: time.Millisecond}
	s := &session.Session{ID: "1207-150000", Backend: "grok", Dir: "/tmp", Repo: "o/r"}
	persisted := ""
	persist := func(s *session.Session) error { persisted = s.Agent; return nil }
	launch := func(ctx context.Context, s *session.Session, prompt string) error {
		s.Agent = "agent-123"
		return nil
	}
	key := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA= me"
	old := AddressTimeout
	AddressTimeout = 20 * time.Millisecond
	defer func() { AddressTimeout = old }()
	env := Env{PubKey: key, Rendezvous: NtfyRendezvous{client}, Log: io.Discard, Persist: persist}
	err := provisionCloud(context.Background(), fakeCloud{}, s, env, 540, launch)
	if err == nil {
		t.Fatal("expected address wait to time out")
	}
	if persisted != "agent-123" {
		t.Fatalf("persisted agent = %q, want agent-123 before wait (err=%v)", persisted, err)
	}
}

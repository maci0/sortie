package backend

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/ntfy"
	"github.com/maci0/sortie/internal/session"
)

func TestGrokStartPayload(t *testing.T) {
	payload := grokStartPayload("maci0/rvm-gauntlet", "main", "rvm capture fixture",
		"bc-0d11552a-4b88-4064-90b0-79a1ad72c10b",
		"af2799e0-f450-4cdc-8e9f-0a00db9cbd14",
		"62cfb454-989b-4f86-a8c7-3428fe2a2709",
		"shell VM maci0/rvm-gauntlet@main (20261225-000000)")
	if got := string(protoBytesField(protoBytesField(payload, 4), 1)); got != grokModel {
		t.Fatalf("model = %q, want %q", got, grokModel)
	}
	if got := string(protoBytesField(payload, 22)); got != "bc-0d11552a-4b88-4064-90b0-79a1ad72c10b" {
		t.Fatalf("bc_id = %q", got)
	}
	if got := string(protoBytesField(payload, 50)); got != "shell VM maci0/rvm-gauntlet@main (20261225-000000)" {
		t.Fatalf("name = %q", got)
	}
	if got := string(protoBytesField(protoBytesField(protoBytesField(protoBytesField(payload, 44), 1), 1), 1)); got != "rvm capture fixture" {
		t.Fatalf("prompt = %q", got)
	}
	// Empty name omits field 50.
	noName := grokStartPayload("maci0/rvm-gauntlet", "main", "rvm capture fixture",
		"bc-0d11552a-4b88-4064-90b0-79a1ad72c10b",
		"af2799e0-f450-4cdc-8e9f-0a00db9cbd14",
		"62cfb454-989b-4f86-a8c7-3428fe2a2709", "")
	if got := protoBytesField(noName, 50); len(got) != 0 {
		t.Fatalf("expected empty field 50 when name is empty, got %q", got)
	}
}

// Re-running grok's launch on a session with a recorded agent must not
// create a second one: it counts against the plan limit and leaks a running
// VM the session file cannot name (s.Agent would hold only the newcomer).
func TestGrokLaunchRerunAdoptsRecordedAgent(t *testing.T) {
	s := &session.Session{ID: "20261207-150405", Backend: "grok", Agent: "agent-existing", Dir: t.TempDir()}
	// No grok binary needed: the recorded-agent guard returns before any
	// provider request.
	if err := (grok{}).launch(context.Background(), s, "prompt"); err != nil {
		t.Fatalf("launch with recorded agent: %v, want nil (adopt, no CLI call)", err)
	}
	if s.Agent != "agent-existing" {
		t.Fatalf("agent = %q, want unchanged agent-existing", s.Agent)
	}
}

// provisionCloud on a provisioned session (agent and address recorded) is a
// no-op: no second agent, no wait on a fresh ntfy topic the running agent
// never posts to. A fresh session still launches exactly once.
func TestProvisionCloudRerunConverges(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK) // poll finds no address; waits time out below
	}))
	defer srv.Close()
	notify := &ntfy.Client{Base: srv.URL + "/", HTTP: srv.Client(), PollEvery: time.Millisecond}
	key := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA= me"
	old := AddressTimeout
	AddressTimeout = 20 * time.Millisecond
	defer func() { AddressTimeout = old }()

	launched := 0
	launch := func(_ context.Context, s *session.Session, _ string) error {
		launched++
		s.Agent = "agent-new"
		return nil
	}
	env := Env{PubKey: key, Rendezvous: NtfyRendezvous{notify}, Log: &bytes.Buffer{}}

	// Already provisioned: no launch, no wait, agent and address intact.
	s := &session.Session{ID: "20261207-150405", Backend: "grok", Agent: "agent-existing",
		Transport: session.TransportTailcat, Addr: "tcAAAAAAAAAAAAAAAAAAAAAA", Dir: t.TempDir()}
	if err := provisionCloud(context.Background(), fakeCloud{}, s, env, 540, launch); err != nil {
		t.Fatalf("provisionCloud rerun on provisioned session: %v, want nil", err)
	}
	if launched != 0 {
		t.Fatalf("rerun launched %d times, want 0 (adopt recorded agent)", launched)
	}
	if s.Agent != "agent-existing" || s.Addr != "tcAAAAAAAAAAAAAAAAAAAAAA" {
		t.Fatalf("rerun mutated session: agent=%q addr=%q, want unchanged", s.Agent, s.Addr)
	}

	// Fresh session launches exactly once (the wait then times out on the
	// stub topic, not a launch failure).
	s2 := &session.Session{ID: "20261207-150406", Backend: "grok", Dir: t.TempDir()}
	_ = provisionCloud(context.Background(), fakeCloud{}, s2, env, 540, launch)
	if launched != 1 {
		t.Fatalf("fresh provision launched %d times, want 1", launched)
	}
	if s2.Agent != "agent-new" {
		t.Fatalf("fresh agent = %q, want agent-new recorded by launch", s2.Agent)
	}
}

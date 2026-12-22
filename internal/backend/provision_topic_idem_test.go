package backend

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/ntfy"
	"github.com/maci0/sortie/internal/session"
)

// A rerun after agent launch but before the address (Agent recorded, Addr
// empty) must not spawn a second agent and must wait on the topic the first
// agent posts to.
func TestProvisionCloudRerunKeepsTopic(t *testing.T) {
	var prompts []string
	launch := func(_ context.Context, s *session.Session, p string) error {
		prompts = append(prompts, p)
		s.Agent = "agent-1"
		return nil
	}
	// Poll server records topics seen.
	var mu sync.Mutex
	var topics []string
	seen := func() []string { mu.Lock(); defer mu.Unlock(); return slices.Clone(topics) }
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		topics = append(topics, r.URL.Path)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	notify := &ntfy.Client{Base: srv.URL + "/", HTTP: srv.Client(), PollEvery: time.Millisecond}
	key := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA= me"
	old := AddressTimeout
	AddressTimeout = 20 * time.Millisecond
	defer func() { AddressTimeout = old }()
	env := Env{PubKey: key, Rendezvous: NtfyRendezvous{notify}, Log: &bytes.Buffer{}}
	s := &session.Session{ID: "1207-150000", Backend: "grok"}
	_ = provisionCloud(context.Background(), fakeCloud{}, s, env, 540, launch)
	if len(prompts) != 1 {
		t.Fatalf("first provision launched %d times, want 1", len(prompts))
	}
	firstTopic := s.Topic
	if firstTopic == "" {
		t.Fatalf("first provision did not persist topic: session=%+v", s)
	}
	// Crash-restart: session reloaded with Agent but no Addr.
	s2 := &session.Session{ID: s.ID, Backend: "grok", Agent: s.Agent, Topic: s.Topic}
	before := len(seen())
	_ = provisionCloud(context.Background(), fakeCloud{}, s2, env, 540, launch)
	if len(prompts) != 1 {
		t.Fatalf("rerun launched %d times total, want 1 (no second agent)", len(prompts))
	}
	if s2.Topic != firstTopic {
		t.Fatalf("rerun topic = %q, want %q", s2.Topic, firstTopic)
	}
	// Rerun polls hit the first topic.
	found := false
	after := seen()
	for _, p := range after[before:] {
		if strings.Contains(p, firstTopic) {
			found = true
		}
	}
	if !found && len(after) > before {
		t.Fatalf("rerun polled topics %v, want %q", after[before:], firstTopic)
	}
}

package backend

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/maci0/sortie/internal/ntfy"
	"github.com/maci0/sortie/internal/session"
)

// Env.TopicReader reaches the cloud prompt. A seeded reader makes the prompt (and the
// launch) reproducible; nil uses the production crypto topic.
func TestProvisionCloudTopicReader(t *testing.T) {
	t.Parallel()
	var prompt string
	launch := func(_ context.Context, s *session.Session, p string) error {
		prompt = p
		s.Agent = "agent1"
		return nil
	}
	seeded := bytes.NewReader(bytes.Repeat([]byte{0x01}, 16))
	s := &session.Session{ID: "1207-150000"}
	env := Env{PubKey: "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA= me",
		Rendezvous: NtfyRendezvous{ntfy.Default()}, Log: &bytes.Buffer{}, TopicReader: seeded}
	// Cancelled ctx: the prompt is captured, then WaitAddress (no VM posts) aborts
	// instead of polling 10m.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_ = provisionCloud(ctx, grok{}, s, env, 540, launch)
	wantTopic := "sortie-" + strings.Repeat("01", 16)
	if !strings.Contains(prompt, "https://ntfy.sh/"+wantTopic) {
		t.Errorf("prompt lacks seeded topic %s:\n%s", wantTopic, prompt)
	}
	// Nil reader: prompt still carries a well-formed random topic.
	prompt = ""
	s2 := &session.Session{ID: "1207-150000"}
	env2 := Env{PubKey: env.PubKey, Rendezvous: NtfyRendezvous{ntfy.Default()}, Log: &bytes.Buffer{}}
	_ = provisionCloud(ctx, grok{}, s2, env2, 540, launch)
	if !strings.Contains(prompt, "https://ntfy.sh/sortie-") {
		t.Errorf("nil-reader prompt lacks crypto topic:\n%s", prompt)
	}
}

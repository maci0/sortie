package backend

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/ntfy"
	"github.com/maci0/sortie/internal/session"
)

// finishedCloud is an agent that keeps ending its turn without an address, and records what
// provisionCloudBoot sends it.
type finishedCloud struct {
	fakeCloud
	mu        *sync.Mutex
	followups *[]string
	resumes   *int
	message   string
}

func (finishedCloud) StatusErr(context.Context, *session.Session) (Status, error) {
	return Finished, nil
}

func (c finishedCloud) LastMessage(context.Context, *session.Session) (string, error) {
	if len(*c.followups) == 0 {
		return c.message, nil
	}
	return "", nil
}

func (c finishedCloud) Followup(_ context.Context, _ *session.Session, text string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	*c.followups = append(*c.followups, text)
	return nil
}

func (c finishedCloud) Resume(context.Context, *session.Session) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	*c.resumes++
	return true, nil
}

// An agent that ends its turn on a boot-terminal launch gets the bootstrap follow-up exactly once;
// the next early end falls through to Resume. A full-prompt launch never gets the follow-up.
func TestProvisionBootFallbackSentOnce(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	old := AddressTimeout
	AddressTimeout = 200 * time.Millisecond
	defer func() { AddressTimeout = old }()
	key := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA= me"
	for _, fallback := range []string{"run this block", ""} {
		var followups []string
		resumes := 0
		c := finishedCloud{mu: &sync.Mutex{}, followups: &followups, resumes: &resumes}
		if fallback != "" {
			c.message = "FAILED  Startup did not create the SSH hold script"
		}
		env := Env{PubKey: key, Log: io.Discard,
			Rendezvous: NtfyRendezvous{&ntfy.Client{Base: srv.URL + "/", HTTP: srv.Client(), PollEvery: time.Millisecond}}}
		s := &session.Session{ID: "1207-150000", Backend: "grok", Dir: t.TempDir(), Repo: "o/r"}
		err := provisionCloudBoot(context.Background(), c, s, env, 540, func(_ context.Context, s *session.Session, _ string) (string, error) {
			s.Agent = "agent-1"
			return fallback, nil
		})
		if err == nil || !strings.Contains(err.Error(), "is finished before its VM came up") {
			t.Fatalf("fallback=%q: err = %v, want the agent's early end", fallback, err)
		}
		want := 0
		if fallback != "" {
			want = 1
		}
		if len(followups) != want || want == 1 && followups[0] != fallback || resumes != 1 {
			t.Errorf("fallback=%q: follow-ups %q, resumes %d; want %d follow-up then 1 resume", fallback, followups, resumes, want)
		}
	}
}

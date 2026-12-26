package backend

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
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

// A retry prompt is sent at most once, before Resume.
func TestProvisionBootFallbackSentOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		hc := &http.Client{Transport: bootTransport(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
		})}
		old := AddressTimeout
		AddressTimeout = 200 * time.Millisecond
		defer func() { AddressTimeout = old }()
		key := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA= me"
		for _, fallback := range []string{"run this block", ""} {
			var followups []string
			resumes := 0
			c := finishedCloud{mu: &sync.Mutex{}, followups: &followups, resumes: &resumes}
			if fallback != "" {
				c.message = "FAILED  SSH bootstrap failed"
			}
			env := Env{PubKey: key, Log: io.Discard,
				Rendezvous: NtfyRendezvous{&ntfy.Client{Base: "https://ntfy.invalid/", HTTP: hc, PollEvery: time.Millisecond}}}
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
	})
}

type staleRetryCloud struct {
	fakeCloud
	mu            *sync.Mutex
	followups     *int
	staleFinished *int
}

func (c staleRetryCloud) StatusErr(context.Context, *session.Session) (Status, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if *c.followups > 0 {
		if *c.staleFinished > 0 {
			*c.staleFinished--
			return Finished, nil
		}
		return Running, nil
	}
	return Finished, nil
}

func (staleRetryCloud) LastMessage(context.Context, *session.Session) (string, error) {
	return "FAILED: curl exit 22", nil
}

func (c staleRetryCloud) Followup(context.Context, *session.Session, string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	*c.followups++
	return nil
}

// Non-boot retry follow-ups must tolerate stale FINISHED replies with the same pre-followup
// message while the provider transitions FINISHED -> RUNNING asynchronously.
func TestRetryFallbackToleratesStaleFinished(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var mu sync.Mutex
		followups, stale := 0, 3
		polls := 0
		hc := &http.Client{Transport: bootTransport(func(*http.Request) (*http.Response, error) {
			mu.Lock()
			polls++
			ready := followups > 0 && stale == 0
			mu.Unlock()
			if ready {
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"message":"tailcat=` + testVMAddr + `"}` + "\n"))}, nil
			}
			return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
		})}
		c := staleRetryCloud{mu: &mu, followups: &followups, staleFinished: &stale}
		env := Env{
			PubKey:     bootTestKey,
			Log:        io.Discard,
			Rendezvous: NtfyRendezvous{&ntfy.Client{Base: "https://ntfy.invalid/", HTTP: hc, PollEvery: 5 * time.Millisecond}},
		}
		s := &session.Session{ID: "1207-150001", Backend: "grok", Dir: t.TempDir(), Repo: "o/r"}
		err := provisionCloudBoot(context.Background(), c, s, env, grokWaitS, func(_ context.Context, s *session.Session, _ string) (string, error) {
			s.Agent = "agent-retry"
			return "Retry the SSH bootstrap once.", nil
		})
		if err != nil || s.Addr != testVMAddr || followups != 1 {
			t.Fatalf("err=%v addr=%q followups=%d", err, s.Addr, followups)
		}
	})
}

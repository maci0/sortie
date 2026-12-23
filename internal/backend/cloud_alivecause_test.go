package backend

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/maci0/sortie/internal/ntfy"
	"github.com/maci0/sortie/internal/session"
)

// During the address wait an unreadable agent status (dead login, provider
// down) reads Unknown and the wait keeps polling (a transient Unknown is
// tolerated), but the timeout error must carry the last status cause, else
// it names neither the agent nor why its status was unreadable.
type unknownCloud struct{ fakeCloud }

func (unknownCloud) StatusErr(context.Context, *session.Session) (Status, error) {
	return Unknown, errors.New("provider unreachable: login expired")
}

func TestProvisionWaitTimeoutNamesStatusCause(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client := &ntfy.Client{Base: "https://ntfy.invalid/", PollEvery: time.Millisecond, HTTP: &http.Client{Transport: bootTransport(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
		})}}
		s := &session.Session{ID: "1207-150000", Backend: "grok", Dir: "/tmp", Repo: "o/r"}
		launch := func(ctx context.Context, s *session.Session, prompt string) error {
			s.Agent = "agent-123"
			return nil
		}
		key := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA= me"
		old := AddressTimeout
		AddressTimeout = 20 * time.Millisecond
		defer func() { AddressTimeout = old }()
		env := Env{PubKey: key, Rendezvous: NtfyRendezvous{client}, Log: io.Discard}
		err := provisionCloud(context.Background(), unknownCloud{}, s, env, 540, launch)
		if err == nil || !strings.Contains(err.Error(), "login expired") {
			t.Fatalf("provisionCloud error = %v; want the last status cause named", err)
		}
		if !strings.Contains(err.Error(), "agent-123") {
			t.Fatalf("provisionCloud error %q does not name the agent", err)
		}
	})
}

type stalledStatus struct {
	fakeCloud
	called bool
}

func (b *stalledStatus) StatusErr(ctx context.Context, _ *session.Session) (Status, error) {
	b.called = true
	<-ctx.Done()
	return Unknown, ctx.Err()
}
func TestAddressDeadlineInterruptsStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	old := AddressTimeout
	AddressTimeout = 100 * time.Millisecond
	defer func() { AddressTimeout = old }()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	env := Env{PubKey: "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA= me", Rendezvous: NtfyRendezvous{&ntfy.Client{Base: srv.URL + "/", HTTP: srv.Client()}}}
	s := &session.Session{Agent: "test", Topic: "sortie-test"}
	b := &stalledStatus{}
	err := provisionCloud(ctx, b, s, env, 540, nil)
	if !b.called || ctx.Err() != nil || err == nil || !strings.Contains(err.Error(), "no tailcat address") {
		t.Fatalf("status escaped address deadline: %v", err)
	}
}

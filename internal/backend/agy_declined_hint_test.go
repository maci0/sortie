package backend

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/ntfy"
	"github.com/maci0/sortie/internal/session"
)

// An agent that declines SSH setup only shows as an address that never comes. The error must say where
// its reply is, also when the launch's startup limit ends the wait: a shell's comes before AddressTimeout.
func TestAgyTimeoutPointsAtTheAgentsReply(t *testing.T) {
	agyCacheDir(t)
	stubTmux(t, 0)
	hc := &http.Client{Transport: bootTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
	})}
	env := Env{Rendezvous: NtfyRendezvous{&ntfy.Client{Base: "https://ntfy.invalid/", HTTP: hc}}}
	provision := func(ctx context.Context) error {
		return agy{}.Provision(ctx, &session.Session{ID: "1207-150000", Agent: "sortie-1207-150000", Topic: "sortie-abc"}, env)
	}
	const hint = "check its reply in agy /resume"

	expired, cancel := context.WithDeadline(t.Context(), time.Now())
	defer cancel()
	if err := provision(expired); !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), hint) {
		t.Errorf("startup limit: %v; want the hint", err)
	}
	old := AddressTimeout
	AddressTimeout = time.Nanosecond
	defer func() { AddressTimeout = old }()
	if err := provision(t.Context()); !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), hint) {
		t.Errorf("address timeout: %v; want the hint", err)
	}
	cancelled, stop := context.WithCancel(t.Context())
	stop()
	if err := provision(cancelled); !errors.Is(err, context.Canceled) || strings.Contains(err.Error(), hint) {
		t.Errorf("Ctrl-C: %v; want no hint", err)
	}
}

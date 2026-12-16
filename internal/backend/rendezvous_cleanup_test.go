package backend

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/ntfy"
	"github.com/maci0/sortie/internal/session"
)

type refStore struct {
	message   string
	deleteErr error
	deletes   int
}

func (r *refStore) SortieRefMessage(context.Context, string, string) (string, error) {
	return r.message, nil
}

func (r *refStore) DeleteSortieRef(context.Context, string, string) error {
	r.deletes++
	return r.deleteErr
}

func TestGitRefCleanupAfterAddressDiscovery(t *testing.T) {
	const addr = "tcAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	const topic = "sortie-11111111111111111111111111111111"
	for _, tc := range []struct {
		name, message       string
		deleteErr           error
		wantAddr, wantTopic string
		wantDeletes         int
	}{
		{"deleted", "tailcat=" + addr, nil, addr, "", 1},
		{"pending", "tailcat=" + addr, errors.New("unavailable " + addr), addr, topic, 1},
		{"invalid", "not an address", nil, "", topic, 0},
		{"conflict", "tailcat=" + addr + " tailcat=tcBBBBBBBBBBBBBBBBBBBB", nil, "", topic, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			refs := &refStore{message: tc.message, deleteErr: tc.deleteErr}
			var log bytes.Buffer
			timing := ntfy.Default().WithSleep(func(context.Context, time.Duration) error {
				t.Fatal("retried a permanent address error")
				return nil
			})
			env := Env{Rendezvous: GitRefRendezvous{Timing: timing, GH: refs, Repo: "o/r"}, Log: &log}
			s := &session.Session{Agent: "agent", Repo: "o/r", Topic: topic, Rendezvous: RendezvousGitRef}
			err := provisionCloud(t.Context(), fakeCloud{}, s, env, 540, nil)
			if (err == nil) != (tc.wantAddr != "") || s.Addr != tc.wantAddr || s.Topic != tc.wantTopic || refs.deletes != tc.wantDeletes {
				t.Fatalf("address %q topic %q deletes %d error %v", s.Addr, s.Topic, refs.deletes, err)
			}
			if strings.Contains(log.String(), "cleanup will retry") != (tc.deleteErr != nil) || strings.Contains(log.String(), addr) {
				t.Fatalf("unexpected log: %q", log.String())
			}
		})
	}
}

func TestTailnetRejectsTruncatedAddress(t *testing.T) {
	c := &http.Client{Transport: bootTransport(func(*http.Request) (*http.Response, error) {
		body := "tailcat=tc" + strings.Repeat("A", tailnetBodyMax)
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	rv := TailnetRendezvous{Timing: ntfy.Default(), HTTP: c}
	got, err := rv.WaitAddress(t.Context(), "sortie-abc", time.Second, func() error { return errors.New("unexpected poll") })
	if got != "" || err == nil || !strings.Contains(err.Error(), "size limit") {
		t.Fatalf("oversized reply accepted or retried: %d bytes, %v", len(got), err)
	}
}

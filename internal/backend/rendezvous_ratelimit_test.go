package backend

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/maci0/sortie/internal/ntfy"
	"github.com/maci0/sortie/internal/retry"
)

// limitedRefs refuses the first requests as github.Client reports a secondary rate limit.
type limitedRefs struct {
	refStore
	refuse   int
	requests []time.Time
}

func (r *limitedRefs) SortieRefMessage(ctx context.Context, _, _ string) (string, error) {
	policy := retry.Network
	policy.Max = time.Minute
	err := retry.Do(ctx, policy, func() error {
		r.requests = append(r.requests, time.Now())
		if len(r.requests) > r.refuse {
			return nil
		}
		return retry.After(errors.New("secondary rate limit"), time.Minute)
	})
	if err != nil {
		return "", err
	}
	return r.message, nil
}

// GitHub asks for a minute without requests after a secondary rate limit; asking sooner prolongs it. A
// poll ends before that minute, and the next one must not start early.
func TestGitRefWaitsOutRateLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const addr = "tcAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
		refs := &limitedRefs{message: "tailcat=" + addr, refuse: 2}
		g := GitRefRendezvous{Timing: ntfy.Default(), GH: refs, Repo: "o/r"}
		got, err := g.WaitAddress(t.Context(), "sortie-abc", 30*time.Minute, func() error { return nil })
		if got != addr || err != nil {
			t.Fatalf("WaitAddress = %q, %v", got, err)
		}
		for i := 1; i < len(refs.requests); i++ {
			if d := refs.requests[i].Sub(refs.requests[i-1]); d < time.Minute {
				t.Errorf("request %d came %s after a refusal, want at least a minute", i+1, d)
			}
		}
	})
}

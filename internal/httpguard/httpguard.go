// Package httpguard confines redirects for clients with credentials or an
// operator-configured base to the initial host and forbids HTTPS downgrades.
package httpguard

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
)

// MaxRedirects restores net/http's default cap when CheckRedirect is set.
const MaxRedirects = 10

// SameHost returns a CheckRedirect that holds every hop to the initial host
// and scheme. label names the client in the error ("API", "poll", "RPC"). A
// rejected hop sets blocked, when non-nil, so the caller fails permanently
// instead of retrying the refusal.
func SameHost(label string, blocked *atomic.Bool) func(*http.Request, []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		if len(via) >= MaxRedirects {
			return errors.New("too many redirects")
		}
		if len(via) == 0 {
			return nil
		}
		first := via[0].URL
		prev := via[len(via)-1].URL
		if req.URL.Host != first.Host {
			setBlocked(blocked)
			return fmt.Errorf("refusing %s redirect to different host %q", label, req.URL.Host)
		}
		if (strings.EqualFold(first.Scheme, "https") || strings.EqualFold(prev.Scheme, "https")) && !strings.EqualFold(req.URL.Scheme, "https") {
			setBlocked(blocked)
			return fmt.Errorf("refusing %s redirect downgrade to %q", label, req.URL.Scheme)
		}
		if !strings.EqualFold(req.URL.Scheme, "http") && !strings.EqualFold(req.URL.Scheme, "https") {
			setBlocked(blocked)
			return fmt.Errorf("refusing %s redirect to unsupported scheme %q", label, req.URL.Scheme)
		}
		return nil
	}
}

func setBlocked(blocked *atomic.Bool) {
	if blocked != nil {
		blocked.Store(true)
	}
}

package httpguard

import (
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
)

func reqURL(t *testing.T, raw string) *http.Request {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Request{URL: u}
}

func TestSameHostRedirectGuard(t *testing.T) {
	t.Parallel()
	var blocked atomic.Bool
	check := SameHost("API", &blocked)

	// Same host and scheme passes.
	if err := check(reqURL(t, "https://api.example/v2"), []*http.Request{reqURL(t, "https://api.example/v1")}); err != nil {
		t.Fatalf("same-host redirect rejected: %v", err)
	}
	if blocked.Load() {
		t.Fatal("blocked set on allowed redirect")
	}

	// HTTP -> HTTPS upgrade on same host passes.
	if err := check(reqURL(t, "https://api.example/v2"), []*http.Request{reqURL(t, "http://api.example/v1")}); err != nil {
		t.Fatalf("https upgrade rejected: %v", err)
	}

	// Cross-host redirect is refused and sets blocked.
	blocked.Store(false)
	if err := check(reqURL(t, "https://evil.example/v2"), []*http.Request{reqURL(t, "https://api.example/v1")}); err == nil || !strings.Contains(err.Error(), "different host") {
		t.Fatalf("cross-host err = %v, want refusal", err)
	}
	if !blocked.Load() {
		t.Error("cross-host refusal did not set blocked")
	}

	// Direct HTTPS -> HTTP downgrade is refused and sets blocked.
	blocked.Store(false)
	if err := check(reqURL(t, "http://api.example/v2"), []*http.Request{reqURL(t, "https://api.example/v1")}); err == nil || !strings.Contains(err.Error(), "downgrade") {
		t.Fatalf("direct downgrade err = %v, want refusal", err)
	}
	if !blocked.Load() {
		t.Error("direct downgrade did not set blocked")
	}

	// Multi-hop HTTP -> HTTPS -> HTTP downgrade is refused and sets blocked.
	blocked.Store(false)
	via := []*http.Request{reqURL(t, "http://api.example/v1"), reqURL(t, "https://api.example/v2")}
	if err := check(reqURL(t, "http://api.example/v3"), via); err == nil || !strings.Contains(err.Error(), "downgrade") {
		t.Fatalf("multi-hop downgrade err = %v, want refusal", err)
	}
	if !blocked.Load() {
		t.Error("multi-hop downgrade did not set blocked")
	}

	// Non-http(s) scheme is refused and sets blocked.
	blocked.Store(false)
	if err := check(reqURL(t, "ftp://api.example/v2"), []*http.Request{reqURL(t, "http://api.example/v1")}); err == nil || !strings.Contains(err.Error(), "unsupported scheme") {
		t.Fatalf("unsupported scheme err = %v, want refusal", err)
	}
	if !blocked.Load() {
		t.Error("unsupported scheme did not set blocked")
	}

	// Redirect cap enforced.
	many := make([]*http.Request, MaxRedirects)
	for i := range many {
		many[i] = reqURL(t, "https://api.example/v1")
	}
	if err := check(reqURL(t, "https://api.example/v2"), many); err == nil || !strings.Contains(err.Error(), "too many redirects") {
		t.Fatalf("max redirects err = %v, want cap error", err)
	}
}

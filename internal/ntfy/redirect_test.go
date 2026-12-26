package ntfy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A poll redirect to a different host must be refused: the base is
// operator-configured, and following a bounce at an internal endpoint
// would let a misdirected/custom server make the client fetch (and
// parse, for a tailcat address) an attacker-chosen URL. Mirrors the
// github/grok redirect pins.
func TestPollRefusesCrossHostRedirect(t *testing.T) {
	const topic = "sortie-0123456789abcdef0123456789abcdef"
	var hitInternal bool
	var polls atomic.Int32
	internal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitInternal = true
		_, _ = w.Write([]byte("{\"message\":\"tailcat=tcAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA\"}\n"))
	}))
	defer internal.Close()
	base := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		polls.Add(1)
		http.Redirect(w, r, internal.URL+"/latest/meta-data", http.StatusFound)
	}))
	defer base.Close()
	var waits int
	c := &Client{Base: base.URL + "/", HTTP: base.Client(), PollEvery: time.Second,
		Sleep: func(context.Context, time.Duration) error { waits++; return nil }}
	addr, err := c.WaitAddress(context.Background(), topic, time.Minute, func() error { return nil })
	if hitInternal {
		t.Errorf("poll followed cross-host redirect (addr=%q err=%v)", addr, err)
	}
	if addr != "" {
		t.Errorf("poll accepted address via redirect: %q", addr)
	}
	if err == nil || !strings.Contains(err.Error(), "refusing poll redirect") {
		t.Errorf("WaitAddress err = %v, want redirect refusal", err)
	}
	if err != nil && strings.Contains(err.Error(), topic) {
		t.Errorf("WaitAddress err leaked secret topic: %v", err)
	}
	if polls.Load() != 1 || waits != 0 {
		t.Errorf("cross-host redirect retried: polls=%d waits=%d, want 1 poll and 0 waits", polls.Load(), waits)
	}
}

// A same-host redirect still resolves, so a server that canonicalizes
// its own path (trailing-slash or scheme-host alias) keeps working.
func TestPollAllowsSameHostRedirect(t *testing.T) {
	var srv *httptest.Server
	mux := http.NewServeMux()
	mux.HandleFunc("/moved", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, srv.URL+"/final", http.StatusFound)
	})
	mux.HandleFunc("/final", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("{\"message\":\"tailcat=tcAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA\"}\n"))
	})
	srv = httptest.NewServer(mux)
	defer srv.Close()
	hc := pollClient(srv.Client())
	resp, err := hc.Get(srv.URL + "/moved")
	if err != nil {
		t.Fatalf("same-host redirect: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("same-host redirect status = %s, want 200", resp.Status)
	}
}

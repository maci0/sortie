package ntfy

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPollErrorIncludesBodySnippet(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"code":40001,"message":"topic invalid"}`)
	}))
	defer srv.Close()
	c := &Client{Base: srv.URL + "/", HTTP: http.DefaultClient}
	_, err := c.poll(context.Background(), "t")
	if err == nil || !strings.Contains(err.Error(), "400 Bad Request") || !strings.Contains(err.Error(), "topic invalid") {
		t.Errorf("poll error = %v, want status + body snippet", err)
	}
}

func TestPollEscapesTopic(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.EscapedPath()
		fmt.Fprintln(w, `{"event":"open"}`)
	}))
	defer srv.Close()
	c := &Client{Base: srv.URL + "/", HTTP: http.DefaultClient}
	if _, err := c.poll(context.Background(), "a/b?x=1"); err != nil {
		t.Fatal(err)
	}
	if gotPath != "/a%2Fb%3Fx=1/json" {
		t.Errorf("escaped path = %q, want topic as one segment", gotPath)
	}
}

// A multi-byte rune straddling the 512-byte snippet cap must not surface as
// mojibake: the GitHub and Connect clients route error bodies through
// textbound, so ntfy matches them.
func TestPollErrorSnippetRuneSafe(t *testing.T) {
	body := strings.Repeat("é", 300) // 600 bytes; a raw 512 cut splits a rune
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	c := &Client{Base: srv.URL + "/", HTTP: http.DefaultClient}
	_, err := c.poll(context.Background(), "t")
	if err == nil || strings.Contains(err.Error(), "\ufffd") {
		t.Errorf("poll error = %v, want no replacement rune from the cut", err)
	}
}

// Poll transport and URL errors must not leak the secret topic URL into
// returned errors, and an invalid base URL must fail immediately.
func TestPollErrorsOmitSecretTopic(t *testing.T) {
	t.Parallel()
	const topic = "sortie-0123456789abcdef0123456789abcdef"

	// Closed server: transport error must omit the topic, including via WaitAddress timeout.
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	srv.Close()
	c := &Client{Base: srv.URL + "/", HTTP: srv.Client(), PollEvery: time.Second,
		Sleep: func(context.Context, time.Duration) error { return nil }}
	if _, err := c.WaitAddress(context.Background(), topic, time.Second, func() error { return nil }); err == nil || strings.Contains(err.Error(), topic) {
		t.Errorf("WaitAddress transport err = %v, must not leak secret topic", err)
	}

	// Malformed base URL: permanent failure without sleeping or leaking topic.
	waits := 0
	bad := &Client{Base: "://bad url/", HTTP: http.DefaultClient, PollEvery: time.Second,
		Sleep: func(context.Context, time.Duration) error { waits++; return nil }}
	if _, err := bad.WaitAddress(context.Background(), topic, time.Minute, func() error { return nil }); err == nil || strings.Contains(err.Error(), topic) || waits != 0 {
		t.Errorf("WaitAddress bad URL err = %v (waits=%d), want permanent error without topic", err, waits)
	}
}

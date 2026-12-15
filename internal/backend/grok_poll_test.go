package backend

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/maci0/sortie/internal/ntfy"
	"github.com/maci0/sortie/internal/session"
)

type bootTransport func(*http.Request) (*http.Response, error)

func (f bootTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestGrokSlowStatusDoesNotStarveAddress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		oldToken, oldClient := rpcToken, rpcHTTPClient
		defer func() { rpcToken, rpcHTTPClient = oldToken, oldClient }()
		rpcToken = func() (string, error) { return "fixture", nil }
		rpcHTTPClient = &http.Client{Timeout: rpcTimeout, Transport: bootTransport(func(r *http.Request) (*http.Response, error) {
			<-r.Context().Done()
			return nil, r.Context().Err()
		})}
		start := time.Now()
		const addr = "tcabcdefghijklmnopqrstuv"
		client := &http.Client{Transport: bootTransport(func(r *http.Request) (*http.Response, error) {
			body := ""
			if time.Since(start) >= 51*time.Second {
				body = `{"message":"tailcat=` + addr + `"}`
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
		})}
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Minute)
		defer cancel()
		s := &session.Session{Agent: "bc-test", Topic: "sortie-test"}
		env := Env{Rendezvous: NtfyRendezvous{&ntfy.Client{Base: "https://example.invalid/", HTTP: client}}}
		err := provisionCloud(ctx, grok{}, s, env, 540, nil)
		if err != nil || s.Addr != addr || time.Since(start) > time.Minute {
			t.Fatalf("address ready after 51s, discovered after %s: %v", time.Since(start), err)
		}
	})
}

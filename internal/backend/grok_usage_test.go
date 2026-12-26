package backend

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/session"
)

func stubUsage(t *testing.T, srv *httptest.Server) {
	t.Helper()
	oldEP, oldHC, oldBase := usageEndpoint, rpcHTTPClient, rpcBackoffBase
	usageEndpoint = srv.URL + "/v1/agents/"
	rpcHTTPClient = srv.Client()
	rpcBackoffBase = time.Millisecond
	t.Cleanup(func() { usageEndpoint, rpcHTTPClient, rpcBackoffBase = oldEP, oldHC, oldBase })
}

func TestGrokUsageDecodesAndAuthenticates(t *testing.T) {
	var gotMethod, gotPath, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotPath, gotAuth = r.Method, r.URL.Path, r.Header.Get("Authorization")
		fmt.Fprint(w, `{"totalUsage":{"cacheReadTokens":70,"cacheWriteTokens":10,"inputTokens":5,"outputTokens":15,"totalTokens":100},"runs":[]}`)
	}))
	defer srv.Close()
	stubUsage(t, srv)
	t.Setenv("CURSOR_API_KEY", "test-key")
	u, err := (grok{}).Usage(context.Background(), &session.Session{ID: "1207-150000", Backend: "grok", Agent: "bc-agent"})
	if err != nil {
		t.Fatal(err)
	}
	if gotMethod != http.MethodGet || gotPath != "/v1/agents/bc-agent/usage" || gotAuth != "Bearer test-key" {
		t.Errorf("request = %s %s auth %q", gotMethod, gotPath, gotAuth)
	}
	want := Usage{CacheReadTokens: 70, CacheWriteTokens: 10, InputTokens: 5, OutputTokens: 15, TotalTokens: 100, Source: UsageSourceAPI}
	if u != want {
		t.Errorf("usage = %+v, want %+v", u, want)
	}
}

func TestGrokUsageAPIRunsSplitLaunchAndFollowupOverhead(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"totalUsage":{"cacheReadTokens":70,"cacheWriteTokens":10,"inputTokens":5,"outputTokens":15,"totalTokens":100},"runs":[{"totalTokens":60},{"inputTokens":15,"outputTokens":5},{"usage":{"cacheReadTokens":15,"outputTokens":5}}]}`)
	}))
	defer srv.Close()
	stubUsage(t, srv)
	t.Setenv("CURSOR_API_KEY", "test-key")
	u, err := (grok{}).Usage(context.Background(), &session.Session{ID: "1207-150000", Backend: "grok", Agent: "bc-agent"})
	if err != nil {
		t.Fatal(err)
	}
	want := Usage{
		CacheReadTokens: 70, CacheWriteTokens: 10, InputTokens: 5, OutputTokens: 15, TotalTokens: 100,
		Source: UsageSourceAPI, LaunchTokens: 60, Followups: 2, FollowupTokens: 40,
	}
	if u != want {
		t.Fatalf("usage = %+v, want %+v", u, want)
	}
}

func TestGrokUsageFallsBackToConversationWithoutAPIKey(t *testing.T) {
	t.Setenv("CURSOR_API_KEY", "")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/GetBackgroundComposerConversation") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		fmt.Fprint(w, `{"conversation":[
			{"type":"MESSAGE_TYPE_HUMAN","text":"123456789012"},
			{"type":"MESSAGE_TYPE_AI","thinking":{"text":"12345678"}},
			{"type":"MESSAGE_TYPE_AI","toolResults":[{"toolName":"grep","rawArgs":"1234","result":{"hits":"1234567890123456"}}]},
			{"type":"MESSAGE_TYPE_AI","thinking":{"text":"1234"}},
			{"type":"MESSAGE_TYPE_AI","text":"12345678"},
			{"type":"MESSAGE_TYPE_HUMAN","text":"12345678"},
			{"type":"MESSAGE_TYPE_AI","thinking":{"text":"1234"}}
		]}`)
	}))
	defer srv.Close()
	oldEP, oldTok, oldHC, oldBase := rpcEndpoint, rpcToken, rpcHTTPClient, rpcBackoffBase
	rpcEndpoint = srv.URL + "/"
	rpcToken = func() (string, error) { return "sess-tok", nil }
	rpcHTTPClient = srv.Client()
	rpcBackoffBase = time.Millisecond
	t.Cleanup(func() { rpcEndpoint, rpcToken, rpcHTTPClient, rpcBackoffBase = oldEP, oldTok, oldHC, oldBase })

	u, err := (grok{}).Usage(context.Background(), &session.Session{ID: "1207-150000", Backend: "grok", Agent: "bc-agent"})
	if err != nil {
		t.Fatal(err)
	}
	if u.Source != UsageSourceConversation || u.ModelSteps != 3 || u.Followups != 1 {
		t.Fatalf("usage = %+v, want source=conversation steps=3 followups=1", u)
	}
	if u.LaunchTokens == 0 || u.FollowupTokens == 0 || u.TotalTokens != u.LaunchTokens+u.FollowupTokens || u.TotalTokens != u.InputTokens+u.OutputTokens {
		t.Fatalf("inconsistent usage split: %+v", u)
	}
}

func TestGrokUsageMissingKeyNamesVariable(t *testing.T) {
	t.Setenv("CURSOR_API_KEY", "")
	oldTok := rpcToken
	rpcToken = func() (string, error) { return "", errors.New("not logged in") }
	t.Cleanup(func() { rpcToken = oldTok })
	_, err := (grok{}).Usage(context.Background(), &session.Session{ID: "1207-150000", Backend: "grok", Agent: "bc-agent"})
	if err == nil || !strings.Contains(err.Error(), "CURSOR_API_KEY") {
		t.Fatalf("err = %v, want CURSOR_API_KEY named", err)
	}
}

func TestGrokUsageRetriesTransientAndStopsOn401(t *testing.T) {
	var hits atomic.Int32
	var unauthorized atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		if unauthorized.Load() {
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{"error":"Invalid User API Key"}`)
			return
		}
		if n == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		fmt.Fprint(w, `{"totalUsage":{"inputTokens":1,"outputTokens":2}}`)
	}))
	defer srv.Close()
	stubUsage(t, srv)
	t.Setenv("CURSOR_API_KEY", "test-key")
	u, err := (grok{}).Usage(context.Background(), &session.Session{ID: "1207-150000", Backend: "grok", Agent: "bc-agent"})
	if err != nil || u.InputTokens != 1 || u.TotalTokens != 3 || hits.Load() != 2 {
		t.Fatalf("Usage after 503 = %+v, %v, hits %d", u, err, hits.Load())
	}

	hits.Store(0)
	unauthorized.Store(true)
	_, err = (grok{}).Usage(context.Background(), &session.Session{ID: "1207-150000", Backend: "grok", Agent: "bc-agent"})
	if err == nil || !strings.Contains(err.Error(), "401") || !strings.Contains(err.Error(), "Invalid User API Key") || hits.Load() != 1 {
		t.Fatalf("Usage 401 = %v, hits %d", err, hits.Load())
	}
}

func TestGrokUsageRefusesCrossHostRedirect(t *testing.T) {
	var leaked atomic.Bool
	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			leaked.Store(true)
		}
	}))
	defer evil.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, evil.URL+"/steal", http.StatusFound)
	}))
	defer srv.Close()
	stubUsage(t, srv)
	t.Setenv("CURSOR_API_KEY", "SECRET")
	_, err := (grok{}).Usage(context.Background(), &session.Session{ID: "1207-150000", Backend: "grok", Agent: "bc-agent"})
	if err == nil || leaked.Load() {
		t.Fatalf("redirect err = %v, leaked %v", err, leaked.Load())
	}
}

func TestUsageOfUnavailableBackend(t *testing.T) {
	_, err := UsageOf(context.Background(), agy{}, &session.Session{ID: "1207-150000", Backend: "agy"})
	if !errors.Is(err, ErrUsageUnavailable) || !strings.Contains(err.Error(), "agy") {
		t.Fatalf("UsageOf(agy) = %v", err)
	}
}

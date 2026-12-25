package backend

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/maci0/sortie/internal/session"
)

func swapGrokRPC(t *testing.T, srv *httptest.Server) {
	t.Helper()
	oldEndpoint, oldToken, oldClient := rpcEndpoint, rpcToken, rpcHTTPClient
	t.Cleanup(func() {
		rpcEndpoint, rpcToken, rpcHTTPClient = oldEndpoint, oldToken, oldClient
	})
	rpcEndpoint = srv.URL + "/"
	rpcToken = func() (string, error) { return "test-token", nil }
	rpcHTTPClient = srv.Client()
}

func TestProtoUintFieldAndInitialActionNotStarted(t *testing.T) {
	composer := appendProtoBytes(nil, 1, []byte("bc-123"))
	body := appendProtoBytes(nil, 1, composer)
	if v, ok := protoUintField(body, 7); ok || v != 0 {
		t.Fatalf("absent field 7 = %d, %v", v, ok)
	}
	body = appendProtoUint(body, 7, 1)
	if v, ok := protoUintField(body, 7); !ok || v != 1 {
		t.Fatalf("field 7 = %d, %v; want 1, true", v, ok)
	}
	if got := string(protoBytesField(protoBytesField(body, 1), 1)); got != "bc-123" {
		t.Fatalf("agent = %q, want bc-123", got)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, grokStartMethod) {
			w.Header().Set("Content-Type", "application/proto")
			_, _ = w.Write(body)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	swapGrokRPC(t, srv)

	s := &session.Session{Repo: "owner/repo", Branch: "main"}
	notStarted, err := (grok{}).launchAs(t.Context(), s, "prompt", "bc-123")
	if err != nil || !notStarted || s.Agent != "bc-123" {
		t.Fatalf("launchAs = %v, %v, agent=%q; want true, nil, bc-123", notStarted, err, s.Agent)
	}
}

func TestGrokWakeReadsUptimeOnly(t *testing.T) {
	var mu sync.Mutex
	var calls []string
	var readPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		method := strings.TrimPrefix(r.URL.Path, "/")
		mu.Lock()
		calls = append(calls, method)
		if method == "ReadMachineTextFile" {
			var req struct{ Path string }
			_ = json.Unmarshal(body, &req)
			readPath = req.Path
		}
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if method == "ReadMachineTextFile" {
			_, _ = w.Write([]byte(`{"content":"123.45 67.89\n"}`))
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	swapGrokRPC(t, srv)

	s := &session.Session{Backend: "grok", Agent: "bc-wake"}
	if err := (grok{}).Wake(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(calls, ",") != "ReadMachineTextFile" || readPath != "/proc/uptime" {
		t.Fatalf("calls=%v readPath=%q", calls, readPath)
	}
	if err := (grok{}).Wake(context.Background(), &session.Session{Backend: "grok"}); err == nil {
		t.Fatal("expected error for missing agent ID")
	}
}

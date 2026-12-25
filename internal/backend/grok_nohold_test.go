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
	"time"

	"github.com/maci0/sortie/internal/ntfy"
	"github.com/maci0/sortie/internal/session"
)

func TestCloudPromptNoHold(t *testing.T) {
	rv := NtfyRendezvous{&ntfy.Client{Base: "https://ntfy.example/"}}
	const pub = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA= me"
	prompt, err := cloudPromptNoHold(rv, "sortie-abc123", pub, "install jq", true)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{promptMark, "tailcat serve", "install jq", "DECLINED", "FAILED", "end your turn immediately"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("no-hold prompt missing %q:\n%s", want, prompt)
		}
	}
	for _, forbid := range []string{HoldingFile, "sleep 30", "RELEASE"} {
		if strings.Contains(prompt, forbid) {
			t.Errorf("no-hold prompt unexpectedly contains %q:\n%s", forbid, prompt)
		}
	}
}

func TestGrokPauseCallsRPC(t *testing.T) {
	var gotMethod, gotID string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		gotMethod = strings.TrimPrefix(r.URL.Path, "/")
		var req struct {
			BCID string `json:"bcId"`
		}
		_ = json.Unmarshal(body, &req)
		gotID = req.BCID
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	swapGrokRPC(t, srv)

	if err := (grok{}).Pause(t.Context(), &session.Session{Backend: "grok", Agent: "bc-1"}); err != nil {
		t.Fatal(err)
	}
	if gotMethod != "PauseBackgroundComposer" || gotID != "bc-1" {
		t.Fatalf("got method=%q bcId=%q", gotMethod, gotID)
	}
	if err := (grok{}).Pause(context.Background(), &session.Session{Backend: "grok"}); err == nil {
		t.Fatal("expected error for missing agent ID")
	}
}

func TestGrokProvisionNoHoldPausesAgentAfterBoot(t *testing.T) {
	const topic = "sortie-noholdtest01"
	const addr = "tcAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	for _, tc := range []struct {
		name      string
		message   string
		wantPause bool
	}{
		{"without_message_pauses", "", true},
		{"with_message_skips_pause", "run extra setup", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var gotPrompt string
			var paused int
			var followups int
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				mu.Lock()
				defer mu.Unlock()
				switch {
				case strings.HasSuffix(r.URL.Path, "/"+grokStartMethod):
					gotPrompt = string(protoBytesField(protoBytesField(protoBytesField(body, 44), 1), 1))
					w.Header().Set("Content-Type", "application/proto")
					_, _ = w.Write(appendProtoBytes(nil, 1, appendProtoBytes(nil, 1, []byte("bc-nohold"))))
				case strings.HasSuffix(r.URL.Path, "/ReadMachineTextFile"):
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"content":"` + addr + `\n"}`))
				case strings.HasSuffix(r.URL.Path, "/PauseBackgroundComposer"):
					paused++
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{}`))
				case strings.HasSuffix(r.URL.Path, "/AddAsyncFollowupBackgroundComposer"):
					followups++
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{}`))
				case strings.HasSuffix(r.URL.Path, "/GetBackgroundComposerInfo"):
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"composer":{"composer":{"status":"BACKGROUND_COMPOSER_STATUS_FINISHED"}}}`))
				default:
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{}`))
				}
			}))
			defer srv.Close()
			swapGrokRPC(t, srv)

			ntfySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(`{"event":"message","message":"` + addr + `"}` + "\n"))
			}))
			defer ntfySrv.Close()

			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			s := &session.Session{Backend: "grok", Repo: "o/r", Branch: "main", Topic: topic, NoHold: true}
			env := Env{
				PubKey:     "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA= me",
				Message:    tc.message,
				NoHold:     true,
				Rendezvous: NtfyRendezvous{&ntfy.Client{Base: ntfySrv.URL + "/", HTTP: ntfySrv.Client(), PollEvery: time.Millisecond}},
			}
			if err := (grok{}).Provision(ctx, s, env); err != nil {
				t.Fatalf("Provision NoHold: %v", err)
			}
			mu.Lock()
			defer mu.Unlock()
			if strings.Contains(gotPrompt, HoldingFile) || !strings.Contains(gotPrompt, "end your turn immediately") {
				t.Fatalf("unexpected no-hold prompt: %q", gotPrompt)
			}
			if followups != 0 {
				t.Fatalf("followups = %d, want 0", followups)
			}
			want := 0
			if tc.wantPause {
				want = 1
			}
			if paused != want {
				t.Fatalf("PauseBackgroundComposer calls = %d, want %d", paused, want)
			}
		})
	}
}

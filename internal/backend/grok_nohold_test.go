package backend

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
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
	for _, want := range []string{"SSH setup", "tailcat serve", "install jq", "FAILED", "When both steps succeed, end your turn immediately"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("no-hold prompt (with message) missing %q:\n%s", want, prompt)
		}
	}
	for _, forbid := range []string{HoldingFile, "sleep 30", "RELEASE", "When step 1 succeeds"} {
		if strings.Contains(prompt, forbid) {
			t.Errorf("no-hold prompt (with message) unexpectedly contains %q:\n%s", forbid, prompt)
		}
	}
	plain, err := cloudPromptNoHold(rv, "sortie-abc123", pub, "", true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(plain, "When step 1 succeeds, end your turn immediately") {
		t.Errorf("no-hold prompt (without message) missing step-1 finish wording:\n%s", plain)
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

func TestGrokNoHoldFailsFastOnFAILEDAndFollowupPinsModel(t *testing.T) {
	var gotModel string
	var gotFollowup string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/AddAsyncFollowupBackgroundComposer"):
			var req struct {
				Followup     string            `json:"followup"`
				ModelDetails map[string]string `json:"modelDetails"`
			}
			_ = json.Unmarshal(body, &req)
			gotFollowup = req.Followup
			gotModel = req.ModelDetails["modelName"]
			_, _ = w.Write([]byte(`{}`))
		case strings.HasSuffix(r.URL.Path, "/GetBackgroundComposerInfo"):
			_, _ = w.Write([]byte(`{"composer":{"composer":{"status":"BACKGROUND_COMPOSER_STATUS_FINISHED"}}}`))
		case strings.HasSuffix(r.URL.Path, "/GetBackgroundComposerConversation"):
			_, _ = w.Write([]byte(`{"conversation":[{"type":"MESSAGE_TYPE_AI","text":"Step 1 done."}]}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	defer srv.Close()
	swapGrokRPC(t, srv)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())

	resumed, err := (grok{}).Resume(t.Context(), &session.Session{ID: "20261225-130000", Backend: "grok", Agent: "bc-f"})
	if err != nil || !resumed {
		t.Fatalf("Resume = %v, %v; want true, nil", resumed, err)
	}
	if gotModel != grokModel {
		t.Fatalf("Followup modelDetails.modelName = %q, want %q", gotModel, grokModel)
	}
	if !strings.Contains(gotFollowup, HoldingFile) || !strings.Contains(gotFollowup, "sleep 30") || !strings.Contains(gotFollowup, "background") {
		t.Fatalf("grokHoldFollowup missing self-contained hold loop: %q", gotFollowup)
	}
}

func TestGrokNoHoldDoesNotHangOnFailedSetup(t *testing.T) {
	const topic = "sortie-noholdfail01"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/GetBackgroundComposerInfo"):
			_, _ = w.Write([]byte(`{"composer":{"composer":{"status":"BACKGROUND_COMPOSER_STATUS_FINISHED"}}}`))
		case strings.HasSuffix(r.URL.Path, "/GetBackgroundComposerConversation"):
			_, _ = w.Write([]byte(`{"conversation":[{"type":"MESSAGE_TYPE_AI","text":"FAILED: curl exit 22"}]}`))
		case strings.HasSuffix(r.URL.Path, "/ReadMachineTextFile"):
			_, _ = w.Write([]byte(`{"content":""}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	defer srv.Close()
	swapGrokRPC(t, srv)

	ntfySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK) // no address ever arrives
	}))
	defer ntfySrv.Close()

	old := AddressTimeout
	AddressTimeout = 10 * time.Second
	defer func() { AddressTimeout = old }()

	s := &session.Session{Backend: "grok", Repo: "o/r", Branch: "main", Topic: topic, Agent: "bc-fail", NoHold: true}
	env := Env{
		PubKey:     "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA= me",
		NoHold:     true,
		Rendezvous: NtfyRendezvous{&ntfy.Client{Base: ntfySrv.URL + "/", HTTP: ntfySrv.Client(), PollEvery: 5 * time.Millisecond}},
	}
	start := time.Now()
	err := provisionCloud(t.Context(), grok{}, s, env, grokWaitS, nil)
	if err == nil || !strings.Contains(err.Error(), "ended SSH setup") {
		t.Fatalf("provisionCloud NoHold FAILED = %v, want immediate ended SSH setup error", err)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("NoHold FAILED hung for %s", time.Since(start))
	}
}

func TestBootHoldPromptAndNoBootSSHFallback(t *testing.T) {
	p := bootHoldPrompt(1200, true)
	for _, want := range []string{"/tmp/tc.log", "touch ~/.vm-holding", "~/.vm-release", "~/.vm-connected", "n=40", "sleep 30", "wait if backgrounded"} {
		if !strings.Contains(p, want) {
			t.Errorf("bootHoldPrompt lacks %q:\n%s", want, p)
		}
	}
	if strings.Contains(strings.ToLower(p), "sortie") {
		t.Errorf("bootHoldPrompt mentions sortie:\n%s", p)
	}
	if len(p) > 250 {
		t.Errorf("bootHoldPrompt is %d bytes, want compact (<250B)", len(p))
	}
	nh := bootNoHoldPrompt(true)
	for _, want := range []string{"/tmp/tc.log", "Run once and stop"} {
		if !strings.Contains(nh, want) {
			t.Errorf("bootNoHoldPrompt lacks %q:\n%s", want, nh)
		}
	}
	if strings.Contains(strings.ToLower(nh), "sortie") {
		t.Errorf("bootNoHoldPrompt mentions sortie:\n%s", nh)
	}

	// Simulate an unbuilt boot snapshot: compact prompt finishes with FAILED: NO_BOOT_SSH
	// (no lock file on VM), and provisionCloudBoot sends the full SSH bootstrap follow-up.
	var launchedPrompt, followupPrompt string
	var delivered atomic.Bool
	var stalePolls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/GetBackgroundComposerInfo"):
			// Return 3 stale FINISHED replies after the async follow-up is accepted,
			// matching Grok's real FINISHED -> RUNNING transition delay.
			if delivered.Load() && stalePolls.Add(1) > 3 {
				fmt.Fprint(w, `{"composer":{"composer":{"status":"BACKGROUND_COMPOSER_STATUS_RUNNING"}}}`)
			} else {
				fmt.Fprint(w, `{"composer":{"composer":{"status":"BACKGROUND_COMPOSER_STATUS_FINISHED"}}}`)
			}
		case strings.HasSuffix(r.URL.Path, "/GetBackgroundComposerConversation"):
			fmt.Fprint(w, `{"conversation":[{"type":"MESSAGE_TYPE_AI","text":"FAILED: NO_BOOT_SSH"}]}`)
		case strings.HasSuffix(r.URL.Path, "/ReadMachineTextFile"):
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"code":"not_found"}`)
		case strings.HasSuffix(r.URL.Path, "/AddAsyncFollowupBackgroundComposer"):
			var req struct {
				Followup string `json:"followup"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			followupPrompt = req.Followup
			delivered.Store(true)
			fmt.Fprint(w, `{}`)
		default:
			fmt.Fprint(w, `{}`)
		}
	}))
	defer srv.Close()
	stubRPC(t, srv)
	oldAddr := AddressTimeout
	AddressTimeout = 3 * time.Second
	t.Cleanup(func() { AddressTimeout = oldAddr })

	const topic = "sortie-bootfb123"
	const wantAddr = "tcAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	newBootRV := func(agent string) *BootRendezvous {
		return &BootRendezvous{
			TailcatRendezvous: &TailcatRendezvous{Timing: &ntfy.Client{PollEvery: time.Millisecond}, listen: listenLocal(nil)},
			agent:             agent,
			topic:             topic,
			write:             func(context.Context, string, string, string) error { return nil },
		}
	}
	rv := newBootRV("bc-bootfb")
	go func() {
		for !delivered.Load() {
			time.Sleep(5 * time.Millisecond)
		}
		for rv.ln == nil {
			time.Sleep(5 * time.Millisecond)
		}
		rv.mu.Lock()
		rv.addr = wantAddr
		arrived := rv.arrived
		rv.mu.Unlock()
		if arrived != nil {
			select {
			case arrived <- struct{}{}:
			default:
			}
		}
	}()

	s := &session.Session{ID: "20261226-030000", Backend: "grok", Repo: "o/r", Branch: "main", Topic: topic, Profile: "shell"}
	env := Env{Rendezvous: rv, PubKey: bootTestKey}
	err := provisionCloudBoot(t.Context(), grok{}, s, env, grokWaitS, func(_ context.Context, s *session.Session, prompt string) (string, error) {
		s.Agent = "bc-bootfb"
		launchedPrompt = prompt
		return "Boot SSH did not start. Run the full SSH setup now.\nFULL_BOOTSTRAP", nil
	})
	if err != nil {
		t.Fatalf("provisionCloudBoot fallback: %v", err)
	}
	if !strings.Contains(launchedPrompt, "/tmp/tc.log") || strings.Contains(launchedPrompt, "tailcat serve") {
		t.Errorf("launchedPrompt was not compact boot prompt: %q", launchedPrompt)
	}
	if !strings.Contains(followupPrompt, "FULL_BOOTSTRAP") {
		t.Errorf("followupPrompt = %q, want FULL_BOOTSTRAP", followupPrompt)
	}
	if s.Addr != wantAddr {
		t.Errorf("s.Addr = %q, want %q", s.Addr, wantAddr)
	}

	// A genuine DECLINED reply on the compact boot prompt must still return ErrSetupDeclined without fallback.
	var declinedFollowups atomic.Int32
	srvDec := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/GetBackgroundComposerInfo"):
			fmt.Fprint(w, `{"composer":{"composer":{"status":"BACKGROUND_COMPOSER_STATUS_FINISHED"}}}`)
		case strings.HasSuffix(r.URL.Path, "/GetBackgroundComposerConversation"):
			fmt.Fprint(w, `{"conversation":[{"type":"MESSAGE_TYPE_AI","text":"DECLINED"}]}`)
		case strings.HasSuffix(r.URL.Path, "/AddAsyncFollowupBackgroundComposer"):
			declinedFollowups.Add(1)
			fmt.Fprint(w, `{}`)
		default:
			fmt.Fprint(w, `{}`)
		}
	}))
	defer srvDec.Close()
	stubRPC(t, srvDec)
	rvDec := newBootRV("bc-bootdec")
	sDec := &session.Session{ID: "20261226-030001", Backend: "grok", Repo: "o/r", Branch: "main", Topic: topic, Profile: "shell"}
	err = provisionCloudBoot(t.Context(), grok{}, sDec, Env{Rendezvous: rvDec, PubKey: bootTestKey}, grokWaitS, func(_ context.Context, s *session.Session, _ string) (string, error) {
		s.Agent = "bc-bootdec"
		return "FULL_BOOTSTRAP", nil
	})
	if !errors.Is(err, ErrSetupDeclined) || declinedFollowups.Load() != 0 {
		t.Fatalf("declined bootFast = %v, followups = %d; want ErrSetupDeclined and 0 followups", err, declinedFollowups.Load())
	}
}

func TestBootNoHoldSkipsFallbackWhenBootStarted(t *testing.T) {
	const topic = "sortie-bootnohold01"
	const wantAddr = "tcAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	for _, tc := range []struct {
		name          string
		lockPresent   bool
		wantFollowups int32
	}{
		{"boot_lock_present_skips_fallback", true, 0},
		{"unbuilt_snapshot_sends_fallback", false, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var followups atomic.Int32
			var statusPolls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.HasSuffix(r.URL.Path, "/GetBackgroundComposerInfo"):
					statusPolls.Add(1)
					fmt.Fprint(w, `{"composer":{"composer":{"status":"BACKGROUND_COMPOSER_STATUS_FINISHED"}}}`)
				case strings.HasSuffix(r.URL.Path, "/GetBackgroundComposerConversation"):
					fmt.Fprint(w, `{"conversation":[{"type":"MESSAGE_TYPE_AI","text":"Done."}]}`)
				case strings.HasSuffix(r.URL.Path, "/ReadMachineTextFile"):
					var req struct {
						Path string `json:"path"`
					}
					_ = json.NewDecoder(r.Body).Decode(&req)
					if req.Path == bootLockPath(topic) {
						if tc.lockPresent {
							fmt.Fprint(w, `{"content":""}`)
						} else {
							http.Error(w, noFileReply, http.StatusNotFound)
						}
						return
					}
					http.Error(w, noFileReply, http.StatusNotFound)
				case strings.HasSuffix(r.URL.Path, "/AddAsyncFollowupBackgroundComposer"):
					followups.Add(1)
					fmt.Fprint(w, `{}`)
				default:
					fmt.Fprint(w, `{}`)
				}
			}))
			defer srv.Close()
			stubRPC(t, srv)
			oldAddr := AddressTimeout
			AddressTimeout = 3 * time.Second
			t.Cleanup(func() { AddressTimeout = oldAddr })

			rv := &BootRendezvous{
				TailcatRendezvous: &TailcatRendezvous{Timing: &ntfy.Client{PollEvery: 5 * time.Millisecond}, listen: listenLocal(nil)},
				agent:             "bc-noholdboot",
				topic:             topic,
				write:             func(context.Context, string, string, string) error { return nil },
			}
			go func() {
				for statusPolls.Load() < 3 || (!tc.lockPresent && followups.Load() == 0) {
					time.Sleep(5 * time.Millisecond)
				}
				for rv.ln == nil {
					time.Sleep(5 * time.Millisecond)
				}
				rv.mu.Lock()
				rv.addr = wantAddr
				arrived := rv.arrived
				rv.mu.Unlock()
				if arrived != nil {
					select {
					case arrived <- struct{}{}:
					default:
					}
				}
			}()
			s := &session.Session{ID: "20261226-030100", Backend: "grok", Repo: "o/r", Branch: "main", Topic: topic, Profile: "shell", NoHold: true}
			err := provisionCloudBoot(t.Context(), grok{}, s, Env{Rendezvous: rv, PubKey: bootTestKey, NoHold: true}, grokWaitS, func(_ context.Context, s *session.Session, _ string) (string, error) {
				s.Agent = "bc-noholdboot"
				return "Boot SSH did not start. Run the full SSH setup now.\nFULL_BOOTSTRAP", nil
			})
			if err != nil {
				t.Fatalf("provisionCloudBoot: %v", err)
			}
			if s.Addr != wantAddr {
				t.Fatalf("s.Addr = %q, want %q", s.Addr, wantAddr)
			}
			if got := followups.Load(); got != tc.wantFollowups {
				t.Fatalf("followups = %d, want %d", got, tc.wantFollowups)
			}
		})
	}
}

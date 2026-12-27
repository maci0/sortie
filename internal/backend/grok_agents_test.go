package backend

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/maci0/sortie/internal/remote"
)

// fakeGrokRPC serves handler as the Connect endpoint and records each method called. The record is
// mutex-guarded: callers that read several conversations do it through a worker pool.
func fakeGrokRPC(t *testing.T, handler func(method, body string) string) *[]string {
	t.Helper()
	var mu sync.Mutex
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		method := strings.TrimPrefix(r.URL.Path, "/")
		mu.Lock()
		calls = append(calls, method)
		mu.Unlock()
		fmt.Fprint(w, handler(method, string(b)))
	}))
	t.Cleanup(srv.Close)
	stubRPC(t, srv)
	return &calls
}

// Response shapes of ListBackgroundComposers and GetBackgroundComposerConversation as read from
// a live account on 2026-12-09: isArchived is true or null, statuses carry the
// BACKGROUND_COMPOSER_STATUS_ prefix. Sortie's agents are only live ones titled like nameAgent
// and prompted with promptMark, not the account's own Grok work or rvm-gauntlet's agents.
func TestGrokSortieAgentsKeepsOnlySortieLaunches(t *testing.T) {
	var listBody string
	calls := fakeGrokRPC(t, func(method, b string) string {
		switch method {
		case "ListBackgroundComposers":
			listBody = b
			return `{"composers":[
				{"bcId":"bc-run","name":"gauntlet o/r@main (20261209-153948)","status":"BACKGROUND_COMPOSER_STATUS_RUNNING","isArchived":null},
				{"bcId":"bc-old","name":"gauntlet o/r@main (20261209-153000)","status":"BACKGROUND_COMPOSER_STATUS_RUNNING"},
				{"bcId":"bc-mine","name":"Fix 7dtd-playtest CI","status":"BACKGROUND_COMPOSER_STATUS_FINISHED"},
				{"bcId":"bc-arch","name":"shell VM o/r@main (20261209-150000)","status":"BACKGROUND_COMPOSER_STATUS_FINISHED","isArchived":true},
				{"bcId":"bc-err","name":"k0s VM o/r@feat/x (20261209-140000)","status":"BACKGROUND_COMPOSER_STATUS_ERROR"},
				{"bcId":"bc-paused","name":"shell VM o/r@main (1207-150000)","status":"BACKGROUND_COMPOSER_STATUS_PAUSED"},
				{"bcId":"bc-done","name":"shell VM o/r@main (20261209-130000)","status":"BACKGROUND_COMPOSER_STATUS_COMPLETED"},
				{"bcId":"bc-exp","name":"shell VM o/r@main (20261209-123000)","status":"BACKGROUND_COMPOSER_STATUS_EXPIRED"},
				{"bcId":"bc-new","name":"bench VM o/r@main (20261209-120000)","status":"BACKGROUND_COMPOSER_STATUS_FUTURE"}],
				"didLoadStatus":true}`
		case "GetBackgroundComposerConversation":
			prompt := "I own this cloud workspace and want a VM " + legacyPromptMark + ". Keep your turn open."
			if strings.Contains(b, "bc-new") {
				prompt = bootHoldPrompt(1200, true)
			}
			if strings.Contains(b, "bc-old") {
				prompt = "I own this cloud workspace and want a VM using rvm-gauntlet (https://github.com/maci0/rvm-gauntlet)."
			}
			return fmt.Sprintf(`{"conversation":[{"type":"MESSAGE_TYPE_HUMAN","text":%q},{"type":"MESSAGE_TYPE_AI","text":"SSH is up."}]}`, prompt)
		}
		return `{}`
	})
	got, err := GrokSortieAgents(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []GrokAgent{
		{"bc-run", "gauntlet o/r@main (20261209-153948)", Running, false},
		{"bc-err", "k0s VM o/r@feat/x (20261209-140000)", Failed, false},
		{"bc-paused", "shell VM o/r@main (1207-150000)", Stopped, true},
		{"bc-new", "bench VM o/r@main (20261209-120000)", Unknown, false},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("GrokSortieAgents = %+v\nwant %+v", got, want)
	}
	if listBody != fmt.Sprintf(`{"n":%d,"usePageTokens":true}`, grokAgentPage) {
		t.Fatalf("list request body %s; want n=%d", listBody, grokAgentPage)
	}
	// One list, then a prompt read for each live sortie-titled agent only (5), never bc-mine's.
	if len(*calls) != 6 {
		t.Fatalf("RPC calls %v; want the list and 5 prompt reads", *calls)
	}
}

func TestGrokSortieAgentsRefusesPartialList(t *testing.T) {
	fakeGrokRPC(t, func(string, string) string {
		return `{"composers":[{"bcId":"bc-1","status":"BACKGROUND_COMPOSER_STATUS_RUNNING"}],"hasMore":true}`
	})
	if got, err := GrokSortieAgents(context.Background()); err == nil {
		t.Fatalf("GrokSortieAgents = %v, nil; want an error for a list with more pages", got)
	}
}

// An agent that another sortie rm deletes between the list and its prompt read holds no VM. It must
// not hide the others.
func TestGrokSortieAgentsSkipsDeletedAgent(t *testing.T) {
	for _, tc := range []struct {
		reply     string
		wantError bool
	}{{"Background composer not found.", false}, {"404 Not Found", true}} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			switch {
			case strings.HasSuffix(r.URL.Path, "/ListBackgroundComposers"):
				fmt.Fprint(w, `{"composers":[
					{"bcId":"bc-gone","name":"gauntlet o/r@main (20261209-153948)","status":"BACKGROUND_COMPOSER_STATUS_RUNNING"},
					{"bcId":"bc-left","name":"gauntlet o/r@main (20261209-153000)","status":"BACKGROUND_COMPOSER_STATUS_RUNNING"}]}`)
			case strings.Contains(string(b), "bc-gone"):
				http.Error(w, tc.reply, http.StatusNotFound)
			default:
				fmt.Fprint(w, `{"conversation":[{"type":"MESSAGE_TYPE_HUMAN","text":"`+legacyPromptMark+`"}]}`)
			}
		}))
		t.Cleanup(srv.Close)
		stubRPC(t, srv)
		got, err := GrokSortieAgents(t.Context())
		if (err != nil) != tc.wantError || !tc.wantError && (len(got) != 1 || got[0].ID != "bc-left") {
			t.Errorf("%s: agents %+v, %v", tc.reply, got, err)
		}
	}
}

func TestDeleteGrokAgentArchivesOnlyLive(t *testing.T) {
	for _, tc := range []struct {
		status string
		want   []string
	}{
		{"BACKGROUND_COMPOSER_STATUS_FINISHED", []string{"GetBackgroundComposerInfo", "ArchiveBackgroundComposer", "DeleteBackgroundComposer"}},
		{"BACKGROUND_COMPOSER_STATUS_COMPLETED", []string{"GetBackgroundComposerInfo", "DeleteBackgroundComposer"}},
	} {
		calls := fakeGrokRPC(t, func(method, _ string) string {
			if method == "GetBackgroundComposerInfo" {
				return `{"composer":{"composer":{"status":"` + tc.status + `"}}}`
			}
			return `{}`
		})
		if err := DeleteGrokAgent(context.Background(), "bc-1"); err != nil {
			t.Fatalf("%s: %v", tc.status, err)
		}
		if !reflect.DeepEqual(*calls, tc.want) {
			t.Fatalf("%s: calls %v; want %v", tc.status, *calls, tc.want)
		}
	}
}

func TestValidGrokAgentID(t *testing.T) {
	for id, want := range map[string]bool{
		"bc-420b0603-12e7-47ba-9217-5500e0ac8a0b":  true,
		"bc-420B0603-12e7-47ba-9217-5500e0ac8a0b":  false,
		"bc-420b0603-12e7-47ba-9217-5500e0ac8a0b ": false,
		"20261209-153948":                          false,
		"bc-":                                      false,
	} {
		if got := ValidGrokAgentID(id); got != want {
			t.Errorf("ValidGrokAgentID(%q) = %v; want %v", id, got, want)
		}
	}
}

func TestGrokAgentStatesUsesPartialPage(t *testing.T) {
	calls := fakeGrokRPC(t, func(method, body string) string {
		return `{"hasMore":true,"composers":[{"bcId":"first","status":"BACKGROUND_COMPOSER_STATUS_RUNNING"},{"bcId":"second","isArchived":true}]}`
	})
	states, err := GrokAgentStates(t.Context())
	if err != nil || states["first"] != Running || states["second"] != Stopped || len(*calls) != 1 {
		t.Fatalf("snapshot = %v, %v; calls %v", states, err, *calls)
	}
}

func TestDeleteGrokAgentRetry(t *testing.T) {
	for _, tc := range []struct {
		name        string
		code        int
		body        string
		deleteCalls int
		wantError   bool
	}{
		{"deleted", http.StatusNotFound, "Background composer not found.", 0, false},
		{"expired", http.StatusBadRequest, "Cloud Agent has expired", 1, false},
		{"missing endpoint", http.StatusNotFound, "404 Not Found", 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/DeleteBackgroundComposer" {
					calls++
					fmt.Fprint(w, "{}")
					return
				}
				http.Error(w, tc.body, tc.code)
			}))
			t.Cleanup(server.Close)
			stubRPC(t, server)
			err := DeleteGrokAgent(t.Context(), "bc-1")
			if (err != nil) != tc.wantError || calls != tc.deleteCalls {
				t.Fatalf("delete = %v, calls = %d", err, calls)
			}
		})
	}
}

func TestDeleteGrokAgentChecksLostArchiveAndDeleteResponses(t *testing.T) {
	for _, tc := range []struct {
		name, response string
		wantSuccess    bool
	}{
		{"deleted", "Background composer not found.", true},
		{"unknown route", "404 Not Found", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			archives, deletes := 0, 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/ArchiveBackgroundComposer":
					archives++
					http.Error(w, "Bad Gateway", http.StatusBadGateway)
				case r.URL.Path == "/DeleteBackgroundComposer":
					if archives != 1 {
						t.Error("delete attempted before archive")
					}
					deletes++
					http.Error(w, "Bad Gateway", http.StatusBadGateway)
				case archives == 0:
					fmt.Fprint(w, `{"composer":{"composer":{"status":"BACKGROUND_COMPOSER_STATUS_RUNNING"}}}`)
				case deletes == 0:
					fmt.Fprint(w, `{"composer":{"composer":{"status":"BACKGROUND_COMPOSER_STATUS_ARCHIVED"}}}`)
				default:
					http.Error(w, tc.response, http.StatusNotFound)
				}
			}))
			defer server.Close()
			stubRPC(t, server)
			err := DeleteGrokAgent(t.Context(), "bc-1")
			if (err == nil) != tc.wantSuccess || archives != 1 || deletes != 1 {
				t.Fatalf("delete = %v, archive calls = %d, delete calls = %d", err, archives, deletes)
			}
		})
	}
}

func TestGrokRecoveryRecognizesAllProfiles(t *testing.T) {
	for _, profile := range remote.Profiles() {
		title := profile + " VM o/r@main (20261209-150000)"
		if profile == remote.ProfileGauntlet {
			title = "gauntlet o/r@main (20261209-150000)"
		}
		if !sortieAgentName.MatchString(title) {
			t.Errorf("recovery skips %q", title)
		}
	}
}

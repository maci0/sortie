package backend

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/maci0/sortie/internal/session"
)

// An unrecognized provider status must be Unknown, never Stopped:
// Release skips Archive on Stopped, so a new live enum value mapped to
// Stopped would strand a running VM. Known terminal suffixes stay Stopped.
func TestGrokStatusUnknownProviderStatus(t *testing.T) {
	for _, tc := range []struct {
		status string
		want   Status
	}{
		{"COMPOSER_STATUS_COMPLETED", Stopped},
		{"COMPOSER_STATUS_CANCELLED", Stopped},
		{"COMPOSER_STATUS_ARCHIVED", Stopped},
		{"COMPOSER_STATUS_SUCCEEDED", Stopped},
		{"COMPOSER_STATUS_EXPIRED", Stopped},
		{"COMPOSER_STATUS_FINISHED", Finished},
		// PAUSED: turn over, Release archives it (Unknown would block
		// Release forever). QUEUED: live but unstarted; provisional Running
		// keeps Release/archival reachable on the same terms.
		{"COMPOSER_STATUS_PAUSED", Stopped},
		{"COMPOSER_STATUS_QUEUED", Running},
		{"SOME_FUTURE_LIVE_STATE", Unknown},
		{"", Unknown},
	} {
		t.Run(tc.status, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprintf(w, `{"composer":{"composer":{"status":%q,"isArchived":false}}}`, tc.status)
			}))
			defer srv.Close()
			stubRPC(t, srv)
			if got := (grok{}).Status(context.Background(), &session.Session{Agent: "a"}); got != tc.want {
				t.Errorf("Status(%q) = %v, want %v", tc.status, got, tc.want)
			}
		})
	}
}

// A finished or paused agent's VM is still up until Grok recycles it, so rm must
// archive it rather than treat it as already released.
func TestGrokReleaseArchivesFinishedAgent(t *testing.T) {
	for _, status := range []string{"BACKGROUND_COMPOSER_STATUS_FINISHED", "BACKGROUND_COMPOSER_STATUS_PAUSED"} {
		t.Run(status, func(t *testing.T) { testGrokReleaseArchives(t, status) })
	}
}

func testGrokReleaseArchives(t *testing.T, status string) {
	var archived atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "ArchiveBackgroundComposer") {
			archived.Store(true)
			fmt.Fprint(w, `{}`)
			return
		}
		fmt.Fprintf(w, `{"composer":{"composer":{"status":%q}}}`, status)
	}))
	defer srv.Close()
	stubRPC(t, srv)
	if err := (grok{}).Release(context.Background(), &session.Session{Agent: "a"}); err != nil {
		t.Fatalf("Release = %v", err)
	}
	if !archived.Load() {
		t.Errorf("Release did not archive a %s agent", status)
	}
}

// Resume sends the hold follow-up only to a finished agent, naming it and the wait command.
func TestGrokResumeOnlyFinished(t *testing.T) {
	for _, tc := range []struct {
		status string
		want   bool
	}{
		{"BACKGROUND_COMPOSER_STATUS_FINISHED", true},
		{"BACKGROUND_COMPOSER_STATUS_RUNNING", false},
		{"BACKGROUND_COMPOSER_STATUS_COMPLETED", false},
	} {
		t.Run(tc.status, func(t *testing.T) {
			// Resume locks in the cache dir; keep it out of the real $HOME.
			t.Setenv("XDG_CACHE_HOME", t.TempDir())
			var mu sync.Mutex
			var followups []map[string]any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "AddAsyncFollowupBackgroundComposer") {
					var body map[string]any
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Error(err)
					}
					mu.Lock()
					followups = append(followups, body)
					mu.Unlock()
					fmt.Fprint(w, `{"runId":"run-1","followupId":"f-1"}`)
					return
				}
				fmt.Fprintf(w, `{"composer":{"composer":{"status":%q}}}`, tc.status)
			}))
			defer srv.Close()
			stubRPC(t, srv)
			got, err := (grok{}).Resume(context.Background(), &session.Session{Agent: "bc-1"})
			if err != nil || got != tc.want {
				t.Fatalf("Resume = %v, %v; want %v, nil", got, err, tc.want)
			}
			mu.Lock()
			defer mu.Unlock()
			if !tc.want {
				if len(followups) != 0 {
					t.Errorf("sent %d follow-ups to a %s agent", len(followups), tc.status)
				}
				return
			}
			fstr, _ := followups[0]["followup"].(string)
			if len(followups) != 1 || followups[0]["bcId"] != "bc-1" || !strings.Contains(fstr, "wait command") || !strings.Contains(fstr, HoldingFile) {
				t.Errorf("follow-ups = %v, want one to bc-1 naming the wait command", followups)
			}
		})
	}
}

// A failed follow-up is an error, not a claimed resume.
func TestGrokResumeFollowupFails(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "AddAsyncFollowupBackgroundComposer") {
			http.Error(w, `{"code":"internal"}`, http.StatusInternalServerError)
			return
		}
		fmt.Fprint(w, `{"composer":{"composer":{"status":"BACKGROUND_COMPOSER_STATUS_FINISHED"}}}`)
	}))
	defer srv.Close()
	stubRPC(t, srv)
	if got, err := (grok{}).Resume(context.Background(), &session.Session{Agent: "bc-1"}); err == nil || got {
		t.Fatalf("Resume = %v, %v; want false and an error", got, err)
	}
}

func TestGrokPrunableKeepsPausedAndFinished(t *testing.T) {
	for _, tc := range []struct {
		status         string
		archived, want bool
	}{
		{"COMPOSER_STATUS_RUNNING", true, true},
		{"COMPOSER_STATUS_CANCELLED", false, true},
		{"COMPOSER_STATUS_ARCHIVED", false, true},
		{"COMPOSER_STATUS_EXPIRED", false, true},
		{"COMPOSER_STATUS_PAUSED", false, false},
		{"COMPOSER_STATUS_FINISHED", false, false},
		{"COMPOSER_STATUS_RUNNING", false, false},
	} {
		t.Run(tc.status, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !strings.HasSuffix(r.URL.Path, "GetBackgroundComposerInfo") {
					t.Errorf("unexpected RPC: %s", r.URL.Path)
				}
				fmt.Fprintf(w, `{"composer":{"composer":{"status":%q,"isArchived":%t}}}`, tc.status, tc.archived)
			}))
			defer srv.Close()
			stubRPC(t, srv)
			if got, err := (grok{}).Prunable(context.Background(), &session.Session{Agent: "a"}); err != nil || got != tc.want {
				t.Fatalf("Prunable = %t, %v; want %t", got, err, tc.want)
			}
		})
	}
}

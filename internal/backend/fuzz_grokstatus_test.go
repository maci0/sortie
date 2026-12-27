package backend

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/session"
)

// FuzzGrokStatusErr fuzzes (grok{}).StatusErr over the provider's
// GetBackgroundComposerInfo JSON, the untrusted document mapping a cloud
// agent to Running/Finished/Failed/Stopped/Unknown. Stopped is the
// dangerous value: Release skips Archive on it, so a live or malformed
// status mapped there strands a running VM with no handle (Running/
// Finished/Failed stay archivable). Oracle, re-derived from the raw bytes:
// archived always Stopped; _RUNNING/_CREATING/_QUEUED Running; _ERROR
// Failed; _FINISHED Finished; _COMPLETED/_CANCELLED/_ARCHIVED/_SUCCEEDED/
// _EXPIRED/_PAUSED Stopped; empty, any other string, or malformed/wrong-typed JSON
// Unknown with a cause. No other Status may appear.
func FuzzGrokStatusErr(f *testing.F) {
	for _, b := range []string{
		`{"composer":{"composer":{"status":"BACKGROUND_COMPOSER_STATUS_RUNNING"}}}`,
		`{"composer":{"composer":{"status":"BACKGROUND_COMPOSER_STATUS_FINISHED"}}}`,
		`{"composer":{"composer":{"status":"BACKGROUND_COMPOSER_STATUS_COMPLETED"}}}`,
		`{"composer":{"composer":{"status":"BACKGROUND_COMPOSER_STATUS_EXPIRED"}}}`,
		`{"composer":{"composer":{"status":"BACKGROUND_COMPOSER_STATUS_PAUSED"}}}`,
		`{"composer":{"composer":{"status":"BACKGROUND_COMPOSER_STATUS_QUEUED"}}}`,
		`{"composer":{"composer":{"status":"BACKGROUND_COMPOSER_STATUS_ERROR"}}}`,
		`{"composer":{"composer":{"status":"SOME_FUTURE_LIVE_STATE"}}}`,
		`{"composer":{"composer":{"status":"","isArchived":true}}}`,
		`{"composer":{"composer":{"status":"X_RUNNING","isArchived":true}}}`,
		`{}`,
		`{"composer":null}`,
		`{"composer":{"composer":{"status":42}}}`,
		`{"composer":{"composer":{"isArchived":"yes","status":"BACKGROUND_COMPOSER_STATUS_RUNNING"}}}`,
		``,
		`not json`,
		`[]`,
	} {
		f.Add([]byte(b))
	}
	f.Fuzz(func(t *testing.T, body []byte) {
		if len(body) > 4096 {
			return
		}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write(body)
		}))
		defer srv.Close()
		stubRPC(t, srv)
		// rpc retries the read-only GetBackgroundComposerInfo (retry.Network: 5
		// attempts, 2s+ backoff); zero the backoff so a malformed body burns no
		// seconds per seed (the mapping is per-response).
		oldSleep, oldBackoff := rpcSleep, rpcBackoffBase
		rpcBackoffBase = 0
		rpcSleep = func(ctx context.Context, d time.Duration) error { return nil }
		t.Cleanup(func() { rpcSleep, rpcBackoffBase = oldSleep, oldBackoff })

		got, err := (grok{}).StatusErr(context.Background(), &session.Session{Agent: "bc-1"})

		// Independent oracle over the raw bytes.
		var doc struct {
			Composer struct {
				Composer struct {
					Status     string `json:"status"`
					IsArchived bool   `json:"isArchived"`
				} `json:"composer"`
			} `json:"composer"`
		}
		decErr := json.Unmarshal(body, &doc)
		var want Status
		var wantErr bool
		switch {
		case decErr != nil:
			want, wantErr = Unknown, true
		case doc.Composer.Composer.IsArchived:
			want = Stopped
		default:
			s := doc.Composer.Composer.Status
			switch {
			case strings.HasSuffix(s, "_RUNNING"), strings.HasSuffix(s, "_CREATING"), strings.HasSuffix(s, "_QUEUED"):
				want = Running
			case strings.HasSuffix(s, "_ERROR"):
				want = Failed
			case strings.HasSuffix(s, "_FINISHED"):
				want = Finished
			case s == "":
				want, wantErr = Unknown, true
			case strings.HasSuffix(s, "_COMPLETED"), strings.HasSuffix(s, "_CANCELLED"),
				strings.HasSuffix(s, "_ARCHIVED"), strings.HasSuffix(s, "_SUCCEEDED"),
				strings.HasSuffix(s, "_EXPIRED"), strings.HasSuffix(s, "_PAUSED"):
				want = Stopped
			default:
				want, wantErr = Unknown, true
			}
		}
		if got != want {
			t.Fatalf("StatusErr(%s) = %v, want %v (decode err %v)", body, got, want, decErr)
		}
		if wantErr && err == nil {
			t.Fatalf("StatusErr(%s) = %v with nil error, want Unknown with cause", body, got)
		}
		if !wantErr && err != nil {
			t.Fatalf("StatusErr(%s) = %v, %v; want nil error for known status", body, got, err)
		}
		// Fail-closed: only the known terminal suffixes (or isArchived)
		// reach Stopped, and only on a clean decode. An enum edit that
		// widens Stopped must update this oracle and this check together.
		if decErr == nil && got == Stopped && !doc.Composer.Composer.IsArchived {
			s := doc.Composer.Composer.Status
			if !(strings.HasSuffix(s, "_COMPLETED") || strings.HasSuffix(s, "_CANCELLED") ||
				strings.HasSuffix(s, "_ARCHIVED") || strings.HasSuffix(s, "_SUCCEEDED") ||
				strings.HasSuffix(s, "_EXPIRED") || strings.HasSuffix(s, "_PAUSED")) {
				t.Fatalf("StatusErr(%s) = Stopped for non-terminal status %q", body, s)
			}
		}
		// Status() agrees with StatusErr().
		if st := (grok{}).Status(context.Background(), &session.Session{Agent: "bc-1"}); st != got {
			t.Fatalf("Status(%s) = %v, StatusErr = %v", body, st, got)
		}
	})
}

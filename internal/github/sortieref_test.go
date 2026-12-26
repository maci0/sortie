package github

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/retry"
)

// TestSortieRef drives the git-ref rendezvous calls against a fake API: a missing ref reads as "",
// a present one returns its commit message, a 403 is permanent, a ref naming a non-commit is
// refused, and delete treats an already-gone ref (422) as deleted.
func TestSortieRef(t *testing.T) {
	const sha = "f2553c5c08eafa5cb68357429674285336ee8e52"
	var refStatus, delStatus int
	refType := "commit"
	message := "tailcat=tcADDR\n"
	deleteMessage := "Reference does not exist"
	deleted := 0
	c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/repos/o/r/git/ref/sortie/sortie-abc":
			if refStatus != 0 {
				w.WriteHeader(refStatus)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"object": map[string]string{"type": refType, "sha": sha}})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/o/r/git/commits/"+sha:
			_ = json.NewEncoder(w).Encode(map[string]string{"message": message})
		case r.Method == http.MethodDelete && r.URL.Path == "/repos/o/r/git/refs/sortie/sortie-abc":
			deleted++
			w.WriteHeader(delStatus)
			if delStatus == http.StatusUnprocessableEntity {
				_ = json.NewEncoder(w).Encode(map[string]string{"message": deleteMessage})
			}
		default:
			w.WriteHeader(http.StatusTeapot)
		}
	}))
	ctx := context.Background()

	refStatus = http.StatusNotFound
	if msg, err := c.SortieRefMessage(ctx, "o/r", "sortie-abc"); msg != "" || err != nil {
		t.Fatalf("missing ref = %q, %v; want \"\", nil", msg, err)
	}
	refStatus = http.StatusForbidden
	if _, err := c.SortieRefMessage(ctx, "o/r", "sortie-abc"); !retry.IsPermanent(err) {
		t.Fatalf("403 = %v, want a permanent error", err)
	}
	refStatus = 0
	if msg, err := c.SortieRefMessage(ctx, "o/r", "sortie-abc"); msg != "tailcat=tcADDR\n" || err != nil {
		t.Fatalf("present ref = %q, %v", msg, err)
	}
	message = ""
	if _, err := c.SortieRefMessage(ctx, "o/r", "sortie-abc"); !retry.IsPermanent(err) {
		t.Fatalf("empty commit message = %v, want a permanent error", err)
	}
	refType = "tag"
	if _, err := c.SortieRefMessage(ctx, "o/r", "sortie-abc"); !retry.IsPermanent(err) {
		t.Fatalf("non-commit ref = %v, want a permanent error", err)
	}
	if _, err := c.SortieRefMessage(ctx, "o/../r", "sortie-abc"); err == nil {
		t.Fatal("malformed repo accepted")
	}

	for _, st := range []int{http.StatusNoContent, http.StatusUnprocessableEntity, http.StatusNotFound} {
		delStatus = st
		if err := c.DeleteSortieRef(ctx, "o/r", "sortie-abc"); err != nil {
			t.Errorf("delete with %d = %v, want nil", st, err)
		}
	}
	delStatus = http.StatusUnprocessableEntity
	deleteMessage = "Validation failed"
	if err := c.DeleteSortieRef(ctx, "o/r", "sortie-abc"); err == nil {
		t.Error("validation failure treated as a missing ref")
	}
	delStatus = http.StatusForbidden
	if err := c.DeleteSortieRef(ctx, "o/r", "sortie-abc"); err == nil {
		t.Error("delete with 403 = nil, want an error")
	}
	if deleted != 5 {
		t.Errorf("delete calls = %d, want 5", deleted)
	}
}

// A 403 that asks to wait is GitHub's secondary rate limit, and the caller's poll budget can end
// during that wait. As a permanent error it ended a launch whose machine was already starting,
// where a 429 kept polling.
func TestSortieRefRateLimitIsNotPermanent(t *testing.T) {
	c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(http.StatusForbidden)
	}))
	c.retryPolicy = nil
	c.sleep = func(context.Context, time.Duration) error { return context.DeadlineExceeded }
	if _, err := c.SortieRefMessage(t.Context(), "o/r", "sortie-abc"); !errors.Is(err, context.DeadlineExceeded) || retry.IsPermanent(err) {
		t.Errorf("rate-limited 403 at the poll deadline = %v, want an error the poll retries", err)
	}
}

// GitHub answers every git ref call on a repository without commits with this 409. It ended a launch
// whose machine was about to push the first ref, and then kept rm from forgetting the session.
func TestSortieRefInEmptyRepo(t *testing.T) {
	status, body := http.StatusConflict, `{"message":"Git Repository is empty.","status":"409"}`
	c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	if msg, err := c.SortieRefMessage(t.Context(), "o/r", "sortie-abc"); msg != "" || err != nil {
		t.Errorf("ref in an empty repo = %q, %v; want \"\", nil", msg, err)
	}
	if err := c.DeleteSortieRef(t.Context(), "o/r", "sortie-abc"); err != nil {
		t.Errorf("delete in an empty repo = %v, want nil", err)
	}
	body = `{"message":"Conflict"}`
	if _, err := c.SortieRefMessage(t.Context(), "o/r", "sortie-abc"); !retry.IsPermanent(err) {
		t.Errorf("other 409 = %v, want a permanent error", err)
	}
	if err := c.DeleteSortieRef(t.Context(), "o/r", "sortie-abc"); err == nil {
		t.Error("other 409 on delete = nil, want an error")
	}
}

func TestSortieRefRejectsInvalidName(t *testing.T) {
	called := false
	c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	}))
	for _, bad := range []string{"", ".", "..", "a/b", `a\b`, "bad\nref"} {
		if _, err := c.SortieRefMessage(t.Context(), "o/r", bad); err == nil || !retry.IsPermanent(err) {
			t.Errorf("SortieRefMessage(%q) = %v, want permanent error", bad, err)
		}
		if err := c.DeleteSortieRef(t.Context(), "o/r", bad); err == nil {
			t.Errorf("DeleteSortieRef(%q) = nil, want error", bad)
		}
	}
	if called {
		t.Error("HTTP request was sent for an invalid sortie ref name")
	}
}

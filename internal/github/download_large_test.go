package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/maci0/sortie/internal/retry"
)

// A large error body is drained (bounded) for connection reuse like the
// other clients, but the snippet stays capped: the full body must not
// reach the error string or memory.
func TestDownloadStatusErrorLargeBodyTruncated(t *testing.T) {
	big := strings.Repeat("e", 1<<20)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		fmt.Fprint(w, big)
	}))
	defer srv.Close()
	c := New("")
	c.allowLoopback = true
	c.retryPolicy = &retry.Policy{Attempts: 1}
	_, err := c.download(context.Background(), srv.URL+"/x")
	var se *statusError
	if !errors.As(err, &se) || se.Code != http.StatusBadGateway {
		t.Fatalf("err = %v, want statusError 502", err)
	}
	if len(se.Body) > 512 {
		t.Errorf("statusError.Body len = %d, want <= 512 (snippet cap)", len(se.Body))
	}
}

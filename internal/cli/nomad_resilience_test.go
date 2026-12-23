//go:build unix

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"syscall"
	"testing"
	"time"
)

func jobLogServer(t *testing.T, allocs string, log http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/job/gpu-test":
			fmt.Fprint(w, `{"ID":"gpu-test","Version":3}`)
		case strings.HasSuffix(r.URL.Path, "/allocations"):
			fmt.Fprint(w, allocs)
		default:
			log(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// rebase sends nomadHTTP requests to the test server.
type rebase struct {
	host string
	http.RoundTripper
}

func (b rebase) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.URL.Scheme, r.URL.Host = "http", b.host
	return b.RoundTripper.RoundTrip(r)
}

func TestJobLogsOutliveClientTimeout(t *testing.T) {
	const alloc = `[{"ID":"44444444-3333-2222-1111-000000000000","JobVersion":3,"CreateIndex":5,"TaskStates":{"renderer":{}}}]`
	const timeout = 200 * time.Millisecond
	srv := jobLogServer(t, alloc, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("follow") == "true" {
			time.Sleep(2 * timeout) // headers arrive with the first output
		}
		fmt.Fprintln(w, "first")
		w.(http.Flusher).Flush()
		time.Sleep(2 * timeout)
		fmt.Fprintln(w, "last")
	})
	for _, args := range [][]string{{"gpu-test"}, {"gpu-test", "-f"}} {
		opts, err := new(App).parseNomadLogArgs(args)
		if err != nil {
			t.Fatal(err)
		}
		client := &http.Client{Transport: rebase{srv.Listener.Addr().String(), http.DefaultTransport}, Timeout: timeout}
		body, err := openNomadJobLog(t.Context(), client, nomadHTTP, opts)
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		got, err := io.ReadAll(body)
		body.Close()
		if err != nil || string(got) != "first\nlast\n" {
			t.Errorf("%v: log = %q, %v", args, got, err)
		}
	}
}

func TestNomadReadsLargeAllocationLists(t *testing.T) {
	one := `{"ID":"44444444-3333-2222-1111-000000000000","JobVersion":3,"Pad":"` + strings.Repeat("x", 3<<10) + `"}`
	list := "[" + strings.Repeat(one+",", 1999) + one + "]"
	client := &http.Client{Transport: nomadTestTransport(func(*http.Request) (string, error) { return list, nil })}
	allocs, err := readNomadJobAllocs(t.Context(), client, "gpu-test")
	if err != nil || len(allocs) != 2000 {
		t.Fatalf("%d allocations, %v", len(allocs), err)
	}
}

func TestNomadUnavailableMarksTransientFailures(t *testing.T) {
	for _, tc := range []struct {
		status int
		want   bool
	}{{http.StatusInternalServerError, true}, {http.StatusTooManyRequests, true}, {http.StatusForbidden, false}, {http.StatusNotFound, false}} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(tc.status) }))
		client := &http.Client{Transport: rebase{srv.Listener.Addr().String(), http.DefaultTransport}}
		_, err := readNomadJob(t.Context(), client, "gpu-test")
		srv.Close()
		if err == nil || errors.As(err, new(nomadUnavailable)) != tc.want {
			t.Errorf("HTTP %d: %v", tc.status, err)
		}
	}
	client := &http.Client{Transport: nomadTestTransport(func(*http.Request) (string, error) { return "", syscall.ECONNREFUSED })}
	if _, err := readNomadJob(t.Context(), client, "gpu-test"); !errors.As(err, new(nomadUnavailable)) {
		t.Errorf("refused connection: %v", err)
	}
}

func TestLockInstallDirStopsWaitingOnCancel(t *testing.T) {
	dir := t.TempDir()
	unlock, err := lockInstallDir(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, err := lockInstallDir(ctx, dir); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waiting lock = %v", err)
	}
}

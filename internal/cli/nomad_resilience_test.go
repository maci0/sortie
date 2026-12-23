//go:build unix

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/session"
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

func TestJobWaitRidesOutLeaderOutage(t *testing.T) {
	const name = "sortie-XXXXXXXXXXXX"
	a := App{Out: io.Discard, Err: io.Discard, Store: session.Store{Dir: t.TempDir()}}
	dir := filepath.Join(a.Store.Dir, "nomad")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	lease, err := os.OpenFile(filepath.Join(dir, "lease"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	if _, err := lease.WriteString(name); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(lease.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	old := localNomad
	t.Cleanup(func() { localNomad = old })
	var now time.Time
	var outage time.Duration
	var failure error
	a.Now = func() time.Time { return now }
	a.Sleep = func(ctx context.Context, d time.Duration) error { now = now.Add(d); return ctx.Err() }
	localNomad = &http.Client{Transport: nomadTestTransport(func(r *http.Request) (string, error) {
		since := now.Sub(time.Time{})
		status := "running"
		if since > outage {
			status = "dead"
		}
		switch r.URL.Path {
		case "/v1/agent/self":
			return fmt.Sprintf(`{"Config":{"NodeName":%q}}`, name), nil
		case "/v1/status/leader":
			if since > 0 && since <= outage {
				return "", failure
			}
			return `"127.0.0.1:4647"`, nil
		case "/v1/job/render":
			return fmt.Sprintf(`{"ID":"render","Type":"batch","Status":%q,"TaskGroups":[{"Name":"g","Count":1}]}`, status), nil
		case "/v1/job/render/allocations":
			return `[{"Name":"render.g[0]","TaskGroup":"g","ClientStatus":"complete"}]`, nil
		}
		return "", fmt.Errorf("unexpected Nomad endpoint %s", r.URL.Path)
	})}
	for _, tc := range []struct {
		name    string
		outage  time.Duration
		failure error // nil: an unreadable reply, which waiting cannot fix
		waited  time.Duration
		ok      bool
	}{
		{"short outage", time.Minute, syscall.ECONNRESET, time.Minute + time.Second, true},
		{"long outage", 2 * waitOutage, syscall.ECONNRESET, waitOutage + time.Second, false},
		{"permanent failure", time.Minute, nil, time.Second, false},
	} {
		now, outage, failure = time.Time{}, tc.outage, tc.failure
		err := a.managedJob(t.Context(), "wait", []string{"render"})
		if waited := now.Sub(time.Time{}); (err == nil) != tc.ok || waited != tc.waited {
			t.Errorf("%s: %v after %s, want %s", tc.name, err, waited, tc.waited)
		}
	}
}

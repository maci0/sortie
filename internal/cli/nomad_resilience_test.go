//go:build unix

package cli

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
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

	"golang.org/x/crypto/ssh"

	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/sshtest"
	"github.com/maci0/sortie/internal/vm"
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

// Nomad ends the response as if the log were complete when it loses the worker, as after the sleep of a laptop.
func TestJobLogsFollowReportsAnEndedStream(t *testing.T) {
	const name = "sortie-XXXXXXXXXXXX"
	var out strings.Builder
	a := App{Out: &out, Err: io.Discard, Store: session.Store{Dir: t.TempDir()}}
	dir := filepath.Join(a.Store.Dir, "nomad")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	copyTestWrite(t, filepath.Join(dir, "lease"), name, 0600)
	lease, err := os.Open(filepath.Join(dir, "lease"))
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	if err := syscall.Flock(int(lease.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	old := localNomad
	t.Cleanup(func() { localNomad = old })
	localNomad = &http.Client{Transport: nomadTestTransport(func(r *http.Request) (string, error) {
		switch {
		case r.URL.Path == "/v1/agent/self":
			return fmt.Sprintf(`{"Config":{"NodeName":%q}}`, name), nil
		case r.URL.Path == "/v1/status/leader":
			return `"127.0.0.1:4647"`, nil
		case r.URL.Path == "/v1/job/render":
			return `{"ID":"render"}`, nil
		case r.URL.Path == "/v1/job/render/allocations":
			return `[{"ID":"44444444-3333-2222-1111-000000000000","TaskStates":{"renderer":{}}}]`, nil
		}
		return "frame 1\n", nil
	})}
	for _, args := range [][]string{{"render"}, {"-f", "render"}} {
		out.Reset()
		err := a.managedJob(t.Context(), "logs", args)
		if (err == nil) != (len(args) == 1) || out.String() != "frame 1\n" {
			t.Errorf("logs %v = %q, %v", args, out.String(), err)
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

// The profile already runs while the launch waits for its node, so a lost connection must not end the launch.
func TestNomadRegistrationAfterLostConnection(t *testing.T) {
	_, other, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(other)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, exitCode, hostKey string
		want                    []string // in the error, none for a registered worker
	}{
		{name: "worker registered"},
		{name: "worker exited", exitCode: "7", want: []string{"exited before registration (status 7)", "RPC connection refused"}},
		{name: "another host key", hostKey: strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey()))), want: []string{"lost the connection", "host key"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, server, bin := t.TempDir(), t.TempDir(), t.TempDir()
			t.Setenv("HOME", client)
			t.Setenv("SORTIE_SSH_KEY", "")
			t.Setenv("SSH_AUTH_SOCK", "")
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			vm.SetDialSleep(nil)
			srv := sshtest.Start(t, client, server)
			s := &session.Session{ID: "1207-150000", Backend: "ssh", Transport: session.TransportSSH, Addr: srv.Addr, User: "tester", Profile: "nomad"}
			nomad, dir := filepath.Join(server, ".sortie", "nomad", nomadVersion), filepath.Join(server, ".sortie", s.ID)
			if err := errors.Join(os.MkdirAll(nomad, 0700), os.MkdirAll(dir, 0700)); err != nil {
				t.Fatal(err)
			}
			copyTestWrite(t, filepath.Join(bin, "timeout"), "#!/bin/sh\nshift\nexec \"$@\"\n", 0700) // macOS has none
			copyTestWrite(t, filepath.Join(nomad, "nomad"), `#!/bin/sh
echo '{"ID":"node","Status":"ready","Meta":{"sortie_session_id":"`+s.ID+`"}}'
`, 0700)
			copyTestWrite(t, filepath.Join(dir, "run.log"), "RPC connection refused\n", 0600)
			if tc.exitCode != "" {
				copyTestWrite(t, filepath.Join(dir, "exit-code"), tc.exitCode, 0600)
			}
			v, err := vm.Dial(t.Context(), connOf(s))
			if err != nil {
				t.Fatal(err)
			}
			v.Close()
			s.HostKey = tc.hostKey
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			a := App{Out: io.Discard, Err: io.Discard, Sleep: func(ctx context.Context, _ time.Duration) error { return ctx.Err() }}
			err = a.waitNomadWorker(ctx, v, s)
			if (err == nil) != (len(tc.want) == 0) || errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("wait = %v", err)
			}
			for _, want := range tc.want {
				if err != nil && !strings.Contains(err.Error(), want) {
					t.Errorf("wait = %v, want %q", err, want)
				}
			}
			if n := srv.Conns(); n != 2 {
				t.Errorf("%d connections, want 2", n)
			}
		})
	}
}

func TestNomadErrorsSayWhatIsWrong(t *testing.T) {
	answer := func(status int, body string) *http.Client {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		}))
		t.Cleanup(srv.Close)
		return &http.Client{Transport: rebase{srv.Listener.Addr().String(), http.DefaultTransport}}
	}
	_, _, err := registerNomadJobBytes(t.Context(), answer(http.StatusBadRequest, "Failed to parse job:\ninput.hcl:3\x1b[31m\n"), nil)
	if want := "parse Nomad HCL jobspec: Failed to parse job: input.hcl:3\ufffd[31m (HTTP 400)"; err == nil || err.Error() != want {
		t.Errorf("bad jobspec: %v, want %s", err, want)
	}
	_, err = readNomadJob(t.Context(), answer(http.StatusNotFound, "job not found"), "gpu-test")
	if want := `no Nomad job named "gpu-test" (see sortie job ls)`; err == nil || err.Error() != want {
		t.Errorf("missing job: %v, want %s", err, want)
	}
	if _, err := readNomadJobspec("missing.hcl"); err == nil || err.Error() != "missing.hcl: no such file" {
		t.Errorf("missing jobspec: %v", err)
	}
}

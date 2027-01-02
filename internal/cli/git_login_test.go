package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/backend"
	"github.com/maci0/sortie/internal/session"
)

type fakeLoginBackend struct {
	failingBackend
	renew, end, wake func() error
}

func (f fakeLoginBackend) Wake(context.Context, *session.Session) error { return f.wake() }

func (f fakeLoginBackend) RenewGitLogin(context.Context, *session.Session) (func(context.Context) error, error) {
	return func(context.Context) error { return f.end() }, f.renew()
}

const fresh, reader, stale, sha = "ghs-fresh", "ghs-reader", "ghs-stale", "0123456789012345678901234567890123456789"

// fakeGitHub serves the repository of f.s to git and refuses the login stale. The function it returns writes a login
// for it to the machine, as Grok does.
func fakeGitHub(t *testing.T, f *fixture) (write func(token, path string)) {
	t.Helper()
	// Repositories below /public/ are open to read. A push always needs a login, and reader may not push.
	github := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, public := strings.CutPrefix(r.URL.Path, "/public")
		push := r.URL.Query().Get("service") == "git-receive-pack"
		_, token, _ := r.BasicAuth()
		switch {
		case token != fresh && token != reader && (push || !public):
			w.Header().Set("WWW-Authenticate", `Basic realm="GitHub"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		case token == reader && push:
			w.WriteHeader(http.StatusForbidden)
			return
		}
		switch path {
		case "/" + f.s.Repo + "/info/refs":
			if push {
				w.Header().Set("Content-Type", "application/x-git-receive-pack-advertisement")
				ref := sha + " refs/heads/main\x00report-status delete-refs\n"
				_, _ = fmt.Fprintf(w, "001f# service=git-receive-pack\n0000%04x%s0000", len(ref)+4, ref)
				return
			}
			_, _ = w.Write([]byte(sha + "\trefs/heads/main\n"))
		case "/" + f.s.Repo + "/HEAD":
			_, _ = w.Write([]byte("ref: refs/heads/main\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(github.Close)
	return func(token, path string) {
		t.Helper()
		// The empty helper drops the system's: macOS's keychain helper would wait for a person.
		url := strings.Replace(github.URL, "://", "://x-access-token:"+token+"@", 1) + path
		if err := os.WriteFile(filepath.Join(f.srv.Home, ".gitconfig"), []byte("[credential]\n\thelper =\n[url \""+url+"\"]\n\tinsteadOf = https://github.com/\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// git-login starts a turn only if GitHub refuses the login on the machine, ends every turn it started,
// believes git rather than the provider, and never shows the login, which stands in the URLs of git's messages.
func TestGitLogin(t *testing.T) {
	f := newFixture(t)
	write := fakeGitHub(t, f)
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	f.app.Now = func() time.Time { return now }
	f.app.Sleep = func(ctx context.Context, d time.Duration) error {
		if d != gitLoginPoll { // the SSH connection's own keepalive
			<-ctx.Done()
			return ctx.Err()
		}
		now = now.Add(d)
		return nil
	}
	renewals, ends := 0, 0
	var renew func() error
	old := wakeBackendFor
	wakeBackendFor = func(*session.Session) (backend.Backend, error) {
		return fakeLoginBackend{
			renew: func() error { renewals++; return renew() },
			end:   func() error { ends++; return nil },
		}, nil
	}
	t.Cleanup(func() { wakeBackendFor = old })

	for _, tc := range []struct {
		name, token, path string
		renew             func() error
		login, err        string
		renewals, ends    int
	}{
		{"still valid", fresh, "/", nil, loginValid, "", 0, 0},
		{"may only read", reader, "/", nil, loginValid, "", 0, 0},
		{"renewed", stale, "/", func() error { write(fresh, "/"); return nil }, loginRenewed, "", 1, 1},
		{"public, still valid", fresh, "/public/", nil, loginValid, "", 0, 0},
		{"public, renewed", stale, "/public/", func() error { write(fresh, "/public/"); return nil }, loginRenewed, "", 1, 1},
		{"accepted without effect", stale, "/", func() error { return nil }, "", "not renewed: GitHub refuses the machine's login", 1, 1},
		{"no turn started", stale, "/", func() error { return errors.New("agent is running") }, "", "agent is running", 1, 0},
		{"repository gone", fresh, "/elsewhere/", nil, "", "cannot read o/repo, for another reason than its login", 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			write(tc.token, tc.path)
			renewals, ends, renew = 0, 0, tc.renew
			err := f.run("-o", "json", "git-login", f.s.ID)
			if renewals != tc.renewals || ends != tc.ends {
				t.Errorf("asked for %d turns and ended %d, want %d and %d", renewals, ends, tc.renewals, tc.ends)
			}
			var got gitLoginResult
			if tc.err == "" {
				if err != nil || json.Unmarshal(f.out.Bytes(), &got) != nil || got != (gitLoginResult{f.s.ID, tc.login}) {
					t.Errorf("git-login = %v, stdout %q, want %s", err, f.out, tc.login)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.err) || f.out.Len() != 0 {
				t.Errorf("git-login = %v, stdout %q, want %q", err, f.out, tc.err)
			}
			shown := f.out.String() + f.err.String() + strings.Join(f.srv.Commands(), "\n")
			if err != nil {
				shown += err.Error()
			}
			if strings.Contains(shown, "ghs-") {
				t.Errorf("the login is shown: %s", shown)
			}
		})
	}

	write(fresh, "/")
	if err := f.run("-o", "json", "git-login", f.s.ID, "nobody"); err == nil || !strings.Contains(err.Error(), "nobody") ||
		strings.TrimSpace(f.out.String()) != `{"results":[{"id":"`+f.s.ID+`","login":"valid"}]}` {
		t.Errorf("git-login of two sessions, one unknown = %v, stdout %q", err, f.out)
	}

	write(stale, "/")
	renew = func() error { write(fresh, "/"); return nil }
	if err := f.run("exec", "--git-login", f.s.ID, "git ls-remote https://github.com/o/repo HEAD"); err != nil || !strings.HasPrefix(f.out.String(), sha) {
		t.Errorf("exec --git-login = %v, stdout %q, want the command to read the repository", err, f.out)
	}
	write(stale, "/")
	renew = func() error { return errors.New("agent is running") }
	if err := f.run("exec", "--git-login", f.s.ID, "echo ran"); err == nil || f.out.Len() != 0 {
		t.Errorf("exec --git-login without a login = %v, stdout %q, want no command run", err, f.out)
	}

	wakeBackendFor = old
	if err := f.run("git-login", f.s.ID); err == nil || !strings.Contains(err.Error(), "the ssh backend puts no GitHub login on its machines") {
		t.Errorf("git-login on ssh = %v", err)
	}
}

// keepalive and the service renew an expired login by themselves, but only with --git-login, never before the VM is
// awake, and with one turn per gitLoginRest if the login stays refused.
func TestKeepaliveGitLogin(t *testing.T) {
	stop := errors.New("stop")
	for _, command := range [][]string{{"keepalive", "--no-turn"}, {"service", "run"}} {
		t.Run(command[0], func(t *testing.T) {
			f := newFixture(t)
			write := fakeGitHub(t, f)
			now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
			f.app.Now = func() time.Time { return now }
			polls, renewals, ends := 0, 0, 0
			var renew, wake func() error
			var atPoll func(poll int) error
			f.app.Sleep = func(ctx context.Context, d time.Duration) error {
				switch {
				case d == gitLoginPoll:
					now = now.Add(d)
					return nil
				case d > 3*time.Minute && d <= 5*time.Minute:
					now = now.Add(d)
					polls++
					return atPoll(polls)
				}
				<-ctx.Done() // the SSH connection's own keepalive
				return ctx.Err()
			}
			f.s.Agent = "bc-1"
			if err := f.app.Store.Save(f.s); err != nil {
				t.Fatal(err)
			}
			old := wakeBackendFor
			wakeBackendFor = func(*session.Session) (backend.Backend, error) {
				return fakeLoginBackend{
					renew: func() error { renewals++; return renew() },
					end:   func() error { ends++; return nil },
					wake:  func() error { return wake() },
				}, nil
			}
			t.Cleanup(func() { wakeBackendFor = old })
			run := func(flags ...string) {
				t.Helper()
				polls, renewals, ends = 0, 0, 0
				wake = func() error { return nil }
				if err := f.run(append(append(slices.Clone(command), flags...), f.s.ID)...); !errors.Is(err, stop) {
					t.Fatalf("%q = %v, want stop", command, err)
				}
				if strings.Contains(f.err.String()+strings.Join(f.srv.Commands(), "\n"), "ghs-") {
					t.Errorf("the login is shown: %s", f.err)
				}
			}

			// Renewed when it expires, left alone while it works.
			renew = func() error { write(fresh, "/"); return nil }
			write(fresh, "/")
			atPoll = func(poll int) error {
				if want := map[bool]int{true: 1}[poll > 2]; renewals != want || ends != want {
					t.Errorf("after poll %d: %d turns started, %d ended, want %d", poll, renewals, ends, want)
				}
				if poll == 2 {
					write(stale, "/")
				}
				if poll == 4 {
					return stop
				}
				return nil
			}
			run("--git-login")
			if got := strings.Count(f.err.String(), f.s.ID+": renewed the GitHub login"); got != 1 {
				t.Errorf("renewal reported %d times: %s", got, f.err)
			}

			// A login that stays refused gets one turn per gitLoginRest, not one per poll.
			renew = func() error { return nil }
			write(stale, "/")
			began := now
			atPoll = func(int) error {
				if now.Sub(began) > 100*time.Minute {
					return stop
				}
				return nil
			}
			run("--git-login")
			if renewals != 2 || ends != 2 || polls < 15 {
				t.Errorf("%d polls in %s started %d turns and ended %d, want 2", polls, now.Sub(began), renewals, ends)
			}
			if !strings.Contains(f.err.String(), "GitHub login: not renewed: GitHub refuses the machine's login") {
				t.Errorf("no reason for the refused login: %s", f.err)
			}

			// No turn was started, so the next poll tries again.
			renew = func() error { return errors.New("agent is running") }
			atPoll = func(poll int) error {
				if poll == 3 {
					return stop
				}
				return nil
			}
			run("--git-login")
			if renewals != 3 || ends != 0 {
				t.Errorf("a busy agent was asked %d times and ended %d times, want 3 and 0", renewals, ends)
			}

			// Not without the flag, and not on a VM that did not wake.
			run()
			if renewals != 0 {
				t.Errorf("%d turns without --git-login, want 0", renewals)
			}
			atPoll = func(int) error { return stop }
			renewals = 0
			wake = func() error { return errors.New("no machine") }
			if err := f.run(append(slices.Clone(command), "--git-login", f.s.ID)...); !errors.Is(err, stop) || renewals != 0 {
				t.Errorf("a VM that did not wake: %v, %d turns, want stop and 0", err, renewals)
			}
		})
	}
	wantUsage(t, &App{Store: session.Store{Dir: t.TempDir()}}, "keepalive --git-login a", "--git-login requires --no-turn")
}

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
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/backend"
	"github.com/maci0/sortie/internal/session"
)

type fakeLoginBackend struct {
	failingBackend
	renew, pause func() error
}

func (f fakeLoginBackend) RenewGitLogin(context.Context, *session.Session) error { return f.renew() }
func (f fakeLoginBackend) Pause(context.Context, *session.Session) error         { return f.pause() }

// git-login starts a turn only if GitHub refuses the login on the machine, ends every turn it started,
// believes git rather than the provider, and never shows the login, which stands in the URLs of git's messages.
func TestGitLogin(t *testing.T) {
	f := newFixture(t)
	const fresh, reader, stale, sha = "ghs-fresh", "ghs-reader", "ghs-stale", "0123456789012345678901234567890123456789"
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
	defer github.Close()
	write := func(token, path string) {
		t.Helper()
		// The empty helper drops the system's: macOS's keychain helper would wait for a person.
		url := strings.Replace(github.URL, "://", "://x-access-token:"+token+"@", 1) + path
		if err := os.WriteFile(filepath.Join(f.srv.Home, ".gitconfig"), []byte("[credential]\n\thelper =\n[url \""+url+"\"]\n\tinsteadOf = https://github.com/\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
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
	renewals, pauses := 0, 0
	var renew func() error
	old := wakeBackendFor
	wakeBackendFor = func(*session.Session) (backend.Backend, error) {
		return fakeLoginBackend{
			renew: func() error { renewals++; return renew() },
			pause: func() error { pauses++; return nil },
		}, nil
	}
	t.Cleanup(func() { wakeBackendFor = old })

	for _, tc := range []struct {
		name, token, path string
		renew             func() error
		login, err        string
		renewals, pauses  int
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
			renewals, pauses, renew = 0, 0, tc.renew
			err := f.run("-o", "json", "git-login", f.s.ID)
			if renewals != tc.renewals || pauses != tc.pauses {
				t.Errorf("asked for %d turns and ended %d, want %d and %d", renewals, pauses, tc.renewals, tc.pauses)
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

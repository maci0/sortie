package cli

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/maci0/sortie/internal/remote"
	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/textbound"
	"github.com/maci0/sortie/internal/vm"
)

const (
	// gitLoginWait is how long git-login waits for the provider to replace a refused login.
	gitLoginWait = time.Minute
	gitLoginPoll = time.Second // the turn goes on until the new login is seen
)

// What git-login found: GitHub accepted the login as it was, or accepts it since the renewal.
const (
	loginValid   = "valid"
	loginRenewed = "renewed"
)

// errLoginRefused marks a login that GitHub refuses, which is how an expired one looks.
var errLoginRefused = errors.New("GitHub refuses the machine's login")

// gitLoginRenewer starts an agent turn, in which the provider replaces an expired login. end ends that turn, but
// not a later one that Sortie started.
type gitLoginRenewer interface {
	RenewGitLogin(context.Context, *session.Session) (end func(context.Context) error, err error)
}

type gitLoginResult struct {
	ID    string `json:"id"`
	Login string `json:"login"`
}

func init() {
	addCommand((*App).gitLogin, "git-login [ID...]",
		"Renew the GitHub login that Grok puts on its VMs, if GitHub no longer accepts it. The login lasts an hour, and Grok replaces an expired one only at the start of an agent turn. A VM whose login still works costs nothing. Any other costs a short turn, which Sortie ends as soon as GitHub accepts the new login. In two measurements sortie usage was unchanged afterwards; whether Grok bills the cut-off model request is unknown. An agent that is in a turn is left alone: end the turn with sortie pause first.",
		"git-login worker", "idempotent", []schemaArg{idsArg}, str("id"), str("login"))
	schemaCommands[len(schemaCommands)-1].Extensions = map[string]any{"x-multiple-output": []schemaField{{Name: "results", Type: "array", Items: &schemaItems{Type: "object", Fields: []schemaField{str("id"), str("login")}}}}}
}

func (a *App) gitLogin(ctx context.Context, args []string) error {
	show := func(r gitLoginResult) error {
		if a.json {
			return a.emit(r)
		}
		_, err := fmt.Fprintf(a.Out, "%s  %s\n", r.ID, r.Login)
		return err
	}
	if len(args) < 2 {
		return a.withSession(ctx, args, func(s *session.Session) error {
			login, err := a.ensureGitLogin(ctx, s)
			if err != nil {
				return err
			}
			return show(gitLoginResult{s.ID, login})
		})
	}
	targets, failed, err := a.resolveAll(ctx, args)
	if err != nil {
		return err
	}
	logins, errs := make([]string, len(targets)), make([]error, len(targets))
	runBoundedCtx(ctx, len(targets), listProbes, func(i int) {
		logins[i], errs[i] = a.ensureGitLogin(ctx, targets[i])
	})
	if err := ctx.Err(); err != nil {
		return err
	}
	results := []gitLoginResult{}
	for i, s := range targets {
		if errs[i] != nil {
			failed = append(failed, fmt.Errorf("session %s: %w", s.ID, errs[i]))
			continue
		}
		r := gitLoginResult{s.ID, logins[i]}
		results = append(results, r)
		if !a.json {
			failed = append(failed, show(r))
		}
	}
	if a.json {
		failed = append(failed, a.emit(map[string]any{"results": results}))
	}
	return errors.Join(failed...)
}

// ensureGitLogin renews the GitHub login on the machine of s if GitHub refuses it, and returns loginValid or
// loginRenewed. Both mean that git on the machine has just read the repository and that GitHub accepts the login.
func (a *App) ensureGitLogin(ctx context.Context, s *session.Session) (string, error) {
	b, err := wakeBackendFor(s)
	if err != nil {
		return "", err
	}
	r, ok := b.(gitLoginRenewer)
	if !ok {
		return "", fmt.Errorf("the %s backend puts no GitHub login on its machines", s.Backend)
	}
	if s.Repo == "" {
		return "", errors.New("the session has no GitHub repository to try the login on")
	}
	v, err := a.dialVM(ctx, s)
	if err != nil {
		return "", err
	}
	defer v.Close()
	if err := checkGitLogin(ctx, v, s.Repo); err == nil {
		return loginValid, nil
	} else if !errors.Is(err, errLoginRefused) {
		return "", err
	}
	end, err := r.RenewGitLogin(ctx, s)
	if err != nil {
		return "", err
	}
	defer func() {
		// An interrupt must not leave the turn running either.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), probeTimeout)
		defer cancel()
		if err := end(ctx); err != nil {
			a.writeErrLocked(fmt.Sprintf("warning: %s: the agent turn that renews the login could not be ended early, so it ends after its reply: %s\n", s.ID, textbound.SingleLine(textbound.RedactHome(err.Error()))))
		}
	}()
	for deadline := a.now().Add(gitLoginWait); ; {
		if err := a.sleep(ctx, gitLoginPoll); err != nil {
			return "", err
		}
		err := checkGitLogin(ctx, v, s.Repo)
		if err == nil {
			a.record(s, "git-login", nil)
			return loginRenewed, nil
		}
		if !errors.Is(err, errLoginRefused) {
			return "", err
		}
		if !a.now().Before(deadline) {
			return "", fmt.Errorf("not renewed: %w, %s after the request for a new one", err, gitLoginWait)
		}
	}
}

// checkGitLogin has git on the machine read repo and try a push to it. Git reads a public repository without the
// login, but GitHub asks for it before any push. The push names a branch to delete that does not exist, and
// --dry-run sends no change. A login that may only read is accepted. The machine answers with one word, since the
// URLs in git's messages can hold the login.
func checkGitLogin(ctx context.Context, v *vm.VM, repo string) error {
	answer, err := v.OutputCtx(ctx, `cd && d=$(mktemp -d) && git init -q "$d" 2>/dev/null || { rm -rf "$d"; echo "cannot create a temporary repository" >&2; exit 1; }
export LC_ALL=C GIT_TERMINAL_PROMPT=0
url=`+remote.Quote("https://github.com/"+repo)+`
answer=failed
if out=$(git ls-remote "$url" HEAD 2>&1 >/dev/null); then
	answer=ok
	out=$(git -C "$d" push --dry-run --no-verify "$url" :refs/heads/sortie-no-such-branch 2>&1)
fi
rm -rf "$d"
case $out in *"Authentication failed"*|*"could not read Username"*) answer=refused;; esac
echo "$answer"`)
	switch {
	case err != nil:
		return fmt.Errorf("try the machine's GitHub login: %w", err)
	case answer == "ok":
		return nil
	case answer == "refused":
		return errLoginRefused
	}
	return fmt.Errorf("git on the machine cannot read %s, for another reason than its login", repo)
}

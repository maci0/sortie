package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/maci0/sortie/internal/github"
	"github.com/maci0/sortie/internal/gitrepo"
	"github.com/maci0/sortie/internal/remote"
	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/textbound"
	"github.com/maci0/sortie/internal/vm"
)

func gitRefRepo(ctx context.Context) (string, error) {
	origin, err := gitrepo.GitCtx(ctx, "remote", "get-url", "origin")
	if err != nil {
		return "", fmt.Errorf("--rendezvous=gitref needs a GitHub origin: %w", err)
	}
	repo, ok := gitrepo.ParseGitHubRemote(origin)
	if !ok {
		return "", errors.New("--rendezvous=gitref needs a GitHub origin")
	}
	return repo, github.ValidRepo(repo)
}

const launchDiagnosticBytes = 4096

var launchCredentials = regexp.MustCompile(`(?s:-----BEGIN [A-Z ]*PRIVATE KEY-----.*?(?:-----END [A-Z ]*PRIVATE KEY-----|$))|tc[A-Za-z0-9_-]{20,}|gh[pousr]_[A-Za-z0-9_]+|github_pat_[A-Za-z0-9_]+|rpa_[A-Za-z0-9_-]+|(?i:bearer|basic)[ \t]+[^ \t\r\n]+|[a-zA-Z][a-zA-Z0-9+.-]*://[^/\s@]+@`)

type launchDiagnostic struct {
	message string // one line
	text    string // message with the line breaks of remote output
	cause   error
}

func (e launchDiagnostic) Error() string { return e.message }
func (e launchDiagnostic) Unwrap() error { return e.cause }

// errorText is err's message with the line breaks of remote output.
func errorText(err error) string {
	msg := err.Error()
	if d, ok := errors.AsType[launchDiagnostic](err); ok {
		msg = strings.Replace(msg, d.message, d.text, 1)
	}
	return msg
}

func launchError(err error, s *session.Session, l *launch) error {
	secrets := []string{s.Topic, os.Getenv("GH_TOKEN"), os.Getenv("GITHUB_TOKEN"), os.Getenv("CURSOR_API_KEY"), os.Getenv("RUNPOD_API_KEY")}
	if s.Transport == session.TransportTailcat {
		secrets = append(secrets, s.Addr)
	}
	for line := range strings.SplitSeq(string(l.envFile), "\n") {
		// Up to 3 bytes is a setting such as DEBUG=1, not a secret, and occurs all over the message.
		if _, value, ok := strings.Cut(line, "="); ok && len(value) > 3 && !strings.HasPrefix(line, "#") {
			secrets = append(secrets, value)
		}
	}
	slices.SortFunc(secrets, func(a, b string) int { return len(b) - len(a) })
	var replacements []string
	for _, secret := range secrets {
		if secret != "" {
			replacements = append(replacements, secret, "[redacted]")
		}
	}
	msg := strings.NewReplacer(replacements...).Replace(err.Error())
	msg = launchCredentials.ReplaceAllString(msg, "[redacted]")
	var text strings.Builder
	for line := range strings.SplitSeq(textbound.Snippet(textbound.RedactHome(msg)), "\n") {
		if text.Len() > 0 {
			text.WriteByte('\n')
		}
		text.WriteString(textbound.TruncateBytes([]byte(line), launchDiagnosticBytes-text.Len())) // drops line breaks
		if text.Len() >= launchDiagnosticBytes {
			break
		}
	}
	return launchDiagnostic{textbound.SingleLine(text.String()), textbound.Snippet(text.String()), err}
}

func runLaunchCommand(ctx context.Context, v *vm.VM, cmd string, stdin io.Reader) error {
	var output bytes.Buffer
	w := textbound.NewBoundedWriter(&output, textbound.ErrorSnippetBytes)
	sink := drainLaunchOutput{w}
	err := v.RunCtx(ctx, cmd, stdin, sink, sink)
	if err != nil && output.Len() > 0 {
		snippet := output.String()
		if w.Err() != nil {
			snippet = snippet[:strings.LastIndex(snippet, "\n")+1]
		}
		if snippet != "" {
			return fmt.Errorf("%w; remote output:\n%s", err, strings.TrimSpace(snippet))
		}
	}
	return err
}

type drainLaunchOutput struct{ *textbound.Writer }

func (w drainLaunchOutput) Write(p []byte) (int, error) {
	_, _ = w.Writer.Write(p)
	return len(p), nil
}

func launchLog(v *vm.VM, s *session.Session, err error) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var output bytes.Buffer
	w := textbound.NewBoundedWriter(&output, textbound.ErrorSnippetBytes)
	cmd := "tail -n 20 " + remote.Path(sessionDirPath(s)+"/run.log")
	if v.RunCtx(ctx, cmd, nil, w, nil) == nil && output.Len() > 0 {
		log := output.String()
		// launchError cuts the end, which names the failure. Whole lines go: it cannot redact part of a secret.
		for len(log) > launchDiagnosticBytes*3/4 {
			_, rest, _ := strings.Cut(log, "\n")
			if rest == "" {
				break
			}
			log = rest
		}
		return fmt.Errorf("%w; recent profile log:\n%s", err, strings.TrimSpace(log))
	}
	return err
}

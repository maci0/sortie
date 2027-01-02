package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/textbound"
)

func init() {
	addCommand((*App).service, "service install|uninstall|status|run [--interval DUR] [--git-login] [ID...]",
		"Keep Grok VMs awake with a background service of your account, at no token cost: a systemd user service on Linux, a launchd agent on macOS, a scheduled task on Windows. install registers and starts it; run it again to change the sessions or the interval, or after an update. Without IDs the service covers every saved --no-hold session, including paused ones, and follows launches and removals. With --git-login it also renews the GitHub login of a VM whenever it has expired, which starts a short agent turn. run does the same in the foreground.",
		"service install", "idempotent", []schemaArg{
			{Name: "ACTION", Type: "string", Required: true, Enum: []string{"install", "uninstall", "status", "run"}, Description: "install or remove the service, show its state, or poll in the foreground"},
			{Name: "--interval", Type: "duration", Default: "5m", Description: "with install or run: time between polls; Grok suspends an idle VM after about 10m"},
			{Name: "--git-login", Type: "boolean", Description: "with install or run: renew a GitHub login that has expired, which starts a short agent turn, see git-login"},
			{Name: "--log", Type: "path", Description: "with run: append messages to this file instead of standard error; on Windows, also end with the parent process"},
			{Name: "ID", Type: "string[]", Description: "with install or run: cover only these session IDs or names, also if they are not --no-hold"},
		}, boolean("installed"), str("state"), optStr("log"), schemaField{Name: "linger", Type: "boolean", Nullable: true})
}

func (a *App) service(ctx context.Context, args []string) error {
	action := first(args)
	switch action {
	case "install", "run":
		fs := flag.NewFlagSet("service", flag.ContinueOnError)
		every := durationFlag(fs, "interval", 5*time.Minute, "time between polls")
		gitLogin := fs.Bool("git-login", false, "renew a GitHub login that has expired")
		logFile := ""
		if action == "run" {
			fs.StringVar(&logFile, "log", "", "append messages to this file")
		}
		names, help, err := a.parseMixed(fs, args[1:])
		if help || err != nil {
			return err
		}
		if err := checkInterval(*every); err != nil {
			return err
		}
		for _, name := range names {
			if name == "" {
				return errEmptyID
			}
			if !session.ValidID(name) && !session.ValidName(name) {
				return usageErrf("invalid session id or name")
			}
		}
		if action == "run" {
			if flagWasSet(fs, "log") {
				f, err := os.OpenFile(logFile, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
				if err != nil {
					return err
				}
				defer f.Close()
				a.Err = f
				if runtime.GOOS == "windows" {
					// Stopping the task ends only its conhost, the parent. Wait works there for any process.
					parent, err := os.FindProcess(os.Getppid())
					if err != nil {
						return err
					}
					var stop context.CancelFunc
					ctx, stop = context.WithCancel(ctx)
					defer stop()
					go func() {
						_, _ = parent.Wait()
						stop()
					}()
				}
			}
			return a.serviceRun(ctx, *every, *gitLogin, names)
		}
		return a.serviceInstall(ctx, *every, *gitLogin, names)
	case "uninstall", "status":
		operands, help, err := a.noFlags("service", args[1:])
		if help || err != nil {
			return err
		}
		if len(operands) != 0 {
			return usageErrf("service %s takes no arguments", action)
		}
		if action == "uninstall" {
			return a.serviceUninstall(ctx)
		}
		return a.serviceStatus(ctx)
	}
	return a.badAction("service", "install, uninstall, status or run", args)
}

// serviceRun wakes the covered sessions at every poll until ctx ends, and with gitLogin renews their GitHub logins.
// It reads the store again each time.
func (a *App) serviceRun(ctx context.Context, every time.Duration, gitLogin bool, names []string) error {
	covered := -1
	loginTurns := map[string]time.Time{}
	reported := map[string]string{} // the last warning per session, so a lasting failure is logged once
	warn := func(key, text string) {
		if reported[key] != text {
			reported[key] = text
			a.writeErrLocked("warning: " + text + "\n")
		}
	}
	for {
		next := a.now().Add(every)
		all, err := a.Store.List()
		if err != nil {
			warn("", textbound.SingleLine(textbound.RedactHome(err.Error())))
		} else {
			delete(reported, "")
		}
		if err == nil || len(all) > 0 { // else the store could not be read
			targets := serviceTargets(all, names)
			for _, name := range names {
				if !slices.ContainsFunc(targets, func(s *session.Session) bool { return s.ID == name || s.Name == name }) {
					warn(name, name+": no saved Grok session with this ID or name, waiting for one")
				} else {
					delete(reported, name)
				}
			}
			if len(targets) != covered {
				covered = len(targets)
				a.step("keeping %s awake, polled every %s", plural(covered, "Grok VM"), every)
			}
			errs := a.pollKeepalive(ctx, targets, func(ctx context.Context, s *session.Session, _ string) error {
				return a.control(ctx, s, "wake")
			})
			if err := ctx.Err(); err != nil {
				return err
			}
			var awake []*session.Session
			for i, s := range targets {
				key := "wake " + s.ID
				if errs[i] == nil {
					awake = append(awake, s)
					if reported[key] != "" {
						delete(reported, key)
						a.step("%s: awake again", s.ID)
					}
				} else if !errors.As(errs[i], new(session.NotFoundError)) { // removed since the listing
					warn(key, s.ID+": keepalive failed: "+textbound.SingleLine(textbound.RedactHome(errs[i].Error())))
				}
			}
			if gitLogin {
				errs := a.renewGitLogins(ctx, every, awake, loginTurns)
				if err := ctx.Err(); err != nil {
					return err
				}
				for i, s := range awake {
					if key := "login " + s.ID; errs[i] == nil {
						delete(reported, key)
					} else {
						warn(key, s.ID+": "+textbound.SingleLine(textbound.RedactHome(errs[i].Error())))
					}
				}
			}
		}
		if err := a.sleep(ctx, max(0, next.Sub(a.now()))); err != nil {
			return err
		}
	}
}

// serviceTargets selects the sessions in names, or every no-hold session without names.
func serviceTargets(all []*session.Session, names []string) []*session.Session {
	var targets []*session.Session
	for _, s := range all {
		wanted := s.NoHold
		if len(names) > 0 {
			wanted = slices.Contains(names, s.ID) || s.Name != "" && slices.Contains(names, s.Name)
		}
		if wanted && canWake(s) {
			targets = append(targets, s)
		}
	}
	return targets
}

func (a *App) serviceInstall(ctx context.Context, every time.Duration, gitLogin bool, names []string) error {
	m, err := a.serviceManager()
	if err != nil {
		return err
	}
	old, err := m.installed(ctx)
	if err != nil {
		return err
	}
	for _, name := range names {
		s, err := a.resolve(ctx, name)
		if err != nil {
			return err
		}
		if !canWake(s) {
			return fmt.Errorf("session %s is not a Grok VM, which is all the service can keep awake", s.ID)
		}
	}
	exe, stateHome, err := a.startupPaths()
	if err != nil {
		return err
	}
	args := []string{"service", "run", "--interval=" + every.String()}
	if gitLogin {
		args = append(args, "--git-login")
	}
	config, state := m.config(exe, stateHome, append(args, names...))
	if old != "" && !strings.Contains(old, state) {
		return errors.New("the installed service uses a different state directory; run sortie service uninstall first")
	}
	if err := m.install(ctx, config, old != ""); err != nil {
		return err
	}
	return a.serviceStatus(ctx)
}

func (a *App) serviceUninstall(ctx context.Context) error {
	m, err := a.serviceManager()
	if err != nil {
		return err
	}
	old, err := m.installed(ctx)
	if err != nil {
		return err
	}
	if old != "" {
		if err := m.uninstall(ctx); err != nil {
			return err
		}
	}
	return a.serviceStatus(ctx)
}

func (a *App) serviceStatus(ctx context.Context) error {
	m, err := a.serviceManager()
	if err != nil {
		return err
	}
	config, err := m.installed(ctx)
	if err != nil {
		return err
	}
	result := struct {
		Installed bool    `json:"installed"`
		State     string  `json:"state"`
		Log       *string `json:"log"`
		Linger    *bool   `json:"linger"`
	}{Installed: config != "", State: "inactive"}
	log := "journalctl --user -u " + systemdUnit
	if path := m.log(); path != "" {
		result.Log = &path
		log = textbound.DisplayPath(path)
	}
	if serviceOS == "linux" {
		result.Linger = lingers(ctx)
	}
	if result.Installed {
		if result.State, err = m.state(ctx); err != nil {
			return err
		}
	}
	if a.json {
		return a.emit(result)
	}
	if !result.Installed {
		fmt.Fprintln(a.Out, "service not installed")
		return nil
	}
	fmt.Fprintln(a.Out, "service", textbound.SingleLine(result.State))
	a.note("log: " + log)
	if result.Linger != nil && !*result.Linger {
		a.note(`it stops when you log out; to keep it running: loginctl enable-linger "$USER"`)
	}
	return nil
}

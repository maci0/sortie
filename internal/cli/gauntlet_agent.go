package cli

import (
	"context"
	"errors"
	"strings"

	"github.com/maci0/sortie/internal/remote"
	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/vm"
)

// configureGauntlet fixes the worker and bounds the run even when usage is unavailable.
func (f *runFlags) configureGauntlet() error {
	if f.gauntletAgent == "" {
		return nil
	}
	if f.profile != "" {
		return usageErrf("--gauntlet-agent requires the gauntlet profile")
	}
	switch f.gauntletAgent {
	case "microagent":
		return nil
	case "agy":
	default:
		return usageErrf("--gauntlet-agent must be microagent or agy")
	}
	if f.replicas > 1 || f.envFile != "" || len(f.env) > 0 {
		return usageErrf("agy needs one interactive worker without --env-file or -e")
	}
	args := f.gauntlet
	if len(args) > 0 && args[0] == "review" {
		args = args[1:]
	} else if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		return usageErrf("agy supports gauntlet review only")
	}
	for _, arg := range args {
		if !strings.HasPrefix(arg, "-") {
			continue
		}
		key, _, _ := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		switch key {
		case "", "agents", "a", "bin", "agent-cmd", "once", "1", "max-loops", "n", "quota-stop-pct", "resume", "preset", "fallback", "suggest-agent", "commit-agent":
			return usageErrf("agy manages the agent, one review loop and quota guard; remove conflicting Gauntlet options")
		}
	}
	f.gauntlet = append([]string{"review", "--agents", "agy:gemini-4-neon", "--once", "--quota-stop-pct", "85"}, args...)
	return nil
}

// Install on the worker. Isolate installer shell-profile changes from the user's home.
const installAgy = `set -eu
cd "$1"
# Earlier guards allowed one loop when usage was unknown.
help=$(./gauntlet review --help 2>&1 | tr -s '[:space:]' ' ')
case "$help" in
  *--quota-stop-pct*"fail closed"*) ;;
  *) exit 42 ;;
esac
if [ ! -x ./agy ]; then
  tmp=$(mktemp -d)
  trap 'rm -rf "$tmp"' EXIT
  curl -fsSL --proto '=https' --proto-redir '=https' --max-time 60 https://antigravity.google/cli/install.sh -o "$tmp/install.sh"
  HOME="$tmp" bash "$tmp/install.sh" --dir "$PWD" </dev/null
fi
./agy login --help 2>&1 | grep -q -- '--no-browser'
./agy login --help 2>&1 | grep -q -- '--status'
./agy usage --help 2>&1 | grep -q -- '--json'`

func (a *App) loginAgy(ctx context.Context, v *vm.VM, s *session.Session) error {
	dir := qSessionDir(s) + "/bin"
	a.step("checking Gauntlet quota support and installing Antigravity on the worker")
	// Discard all output except the human login exchange, which goes straight to the terminal.
	if err := v.RunCtx(ctx, "bash -c "+remote.Quote(installAgy)+" bash "+dir, nil, nil, nil); err != nil {
		return errors.New("worker setup failed: require Gauntlet with fail-closed --quota-stop-pct and an agy installation with login and usage support")
	}
	agy := dir + "/agy"
	return handoffAgy(func() error { return v.RunCtx(ctx, agy+" login --status", nil, nil, nil) }, func() error {
		a.step("sign in to Antigravity for Gemini Neon on the worker using its browser instructions; cancel to abort the review")
		return v.Interactive(ctx, "stty -echo && exec "+agy+" login --no-browser")
	})
}

func handoffAgy(status, login func() error) error {
	if status() == nil {
		return nil
	}
	if login() != nil || status() != nil {
		return errors.New("Antigravity worker login cancelled or unconfirmed; Gauntlet was not started")
	}
	return nil
}

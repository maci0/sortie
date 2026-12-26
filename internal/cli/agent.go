package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/maci0/sortie/internal/agent"
	"github.com/maci0/sortie/internal/github"
	"github.com/maci0/sortie/internal/remote"
	"github.com/maci0/sortie/internal/textbound"
	"github.com/maci0/sortie/internal/vm"
)

func agentSpec() (path string, auto bool, err error) {
	raw := strings.Trim(os.Getenv("SORTIE_AGENT"), " \t\r\n")
	switch strings.ToLower(raw) {
	case "", "0", "false", "off":
		return "", false, nil
	case "1", "true":
		return "", true, nil
	}
	if !filepath.IsAbs(raw) {
		return "", false, usageErrf("path in $SORTIE_AGENT is relative (set an absolute path, '1', '0', or unset it)")
	}
	f, err := textbound.OpenNoFollowRegular(raw)
	if err != nil {
		return "", false, fmt.Errorf("SORTIE_AGENT %s: %w", textbound.DisplayPath(raw), textbound.RedactFSErr(err))
	}
	_ = f.Close()
	return raw, false, nil
}

func agentEnabled() bool {
	raw := strings.Trim(os.Getenv("SORTIE_AGENT"), " \t\r\n")
	switch strings.ToLower(raw) {
	case "", "0", "false", "off":
		return false
	default:
		return true
	}
}

func openAgentIfEnabled(ctx context.Context, open func(context.Context, *vm.VM) (*agent.Client, error), v *vm.VM) (*agent.Client, error) {
	if open == nil || !agentEnabled() {
		return nil, nil
	}
	return open(ctx, v)
}

func agentDaemonEnabled() bool {
	if !agentEnabled() {
		return false
	}
	raw := strings.Trim(os.Getenv("SORTIE_AGENT_DAEMON"), " \t\r\n")
	return strings.EqualFold(raw, "1") || strings.EqualFold(raw, "true")
}

var errAgentDaemonNotRunning = errors.New("sortie-agent daemon is not running")

func validAgentToken(s string) bool {
	if s == "" || len(s) > 32 {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') {
			return false
		}
	}
	return true
}

func normalizeRemoteArch(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "x86_64", "amd64":
		return "amd64"
	case "aarch64", "arm64":
		return "arm64"
	default:
		return strings.ToLower(strings.TrimSpace(s))
	}
}

func (a *App) findAgentBinary(goos, goarch string) (string, string) {
	if !validAgentToken(goos) || !validAgentToken(goarch) {
		return "", ""
	}
	asset := "sortie-agent_" + goos + "_" + goarch
	var candidates []string
	if cache, err := cacheDir(); err == nil && a.Version != "" && filepath.IsLocal(a.Version) && !strings.ContainsAny(a.Version, `/\`) {
		candidates = append(candidates, filepath.Join(cache, "agent", a.Version, asset))
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		candidates = append(candidates, filepath.Join(dir, asset))
		if goos == runtime.GOOS && goarch == runtime.GOARCH {
			candidates = append(candidates, filepath.Join(dir, "sortie-agent"))
		}
	}
	if goos == runtime.GOOS && goarch == runtime.GOARCH {
		if p, err := exec.LookPath("sortie-agent"); err == nil {
			candidates = append(candidates, p)
		}
	}
	for _, c := range candidates {
		if sum, err := github.FileSHA256(c); err == nil {
			return c, sum
		}
	}
	return "", ""
}

func (a *App) findLocalAgentBinary() string {
	if path, _ := a.findAgentBinary(runtime.GOOS, runtime.GOARCH); path != "" {
		return path
	}
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		path, _ := a.findAgentBinary("linux", "amd64")
		return path
	}
	return ""
}

func (a *App) locateAgentBinary(ctx context.Context, v *vm.VM) (localPath, sum string, auto bool, err error) {
	explicit, auto, err := agentSpec()
	if err != nil || (!auto && explicit == "") {
		return "", "", auto, err
	}
	if !auto {
		sum, err = github.FileSHA256(explicit)
		if err != nil {
			return "", "", false, fmt.Errorf("SORTIE_AGENT %s: %w", textbound.DisplayPath(explicit), textbound.RedactFSErr(err))
		}
		return explicit, sum, false, nil
	}
	out, err := v.OutputCtx(ctx, "uname -s && uname -m")
	if err != nil {
		return "", "", true, err
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) < 2 {
		return "", "", true, errors.New("could not detect remote OS and arch")
	}
	goos := strings.ToLower(strings.TrimSpace(lines[0]))
	goarch := normalizeRemoteArch(lines[1])
	if !validAgentToken(goos) || !validAgentToken(goarch) {
		return "", "", true, errors.New("remote host reported invalid OS or arch")
	}
	if path, sum := a.findAgentBinary(goos, goarch); path != "" {
		return path, sum, true, nil
	}
	return "", "", true, fmt.Errorf("sortie-agent binary not found for %s/%s", goos, goarch)
}

func (a *App) openAgent(ctx context.Context, v *vm.VM) (*agent.Client, error) {
	return a.openAgentMode(ctx, v, agentDaemonEnabled(), true)
}

func (a *App) openAgentDaemon(ctx context.Context, v *vm.VM, start bool) (*agent.Client, error) {
	return a.openAgentMode(ctx, v, true, start)
}

func (a *App) openAgentMode(ctx context.Context, v *vm.VM, daemon, startDaemon bool) (*agent.Client, error) {
	if !agentEnabled() {
		return nil, nil
	}
	fallback := !daemon || startDaemon
	localPath, sum, auto, err := a.locateAgentBinary(ctx, v)
	if err != nil {
		if auto && fallback {
			a.writeErrLocked("warning: " + textbound.SingleLine(textbound.RedactHome(err.Error())) + "; falling back to SSH shell\n")
			return nil, nil
		}
		return nil, err
	}
	if localPath == "" {
		return nil, nil
	}
	dst := "~/.sortie/bin/sortie-agent-" + sum[:12]
	got, _ := v.OutputCtx(ctx, "if command -v sha256sum >/dev/null; then sha256sum; else shasum -a 256; fi < "+remote.Path(dst)+" 2>/dev/null || true")
	if first(strings.Fields(got)) != sum {
		if err := v.UploadVerifiedCtx(ctx, localPath, dst, 0o755, sum); err != nil {
			if auto && fallback {
				a.writeErrLocked("warning: upload sortie-agent failed; falling back to SSH shell\n")
				return nil, nil
			}
			return nil, err
		}
	}
	var execScript string
	switch {
	case daemon && startDaemon:
		execScript = `_sha() { if command -v sha256sum >/dev/null; then sha256sum; else shasum -a 256; fi; }; _h=$(_sha < "$1") && [ "${_h%% *}" = "$2" ] || exit 1; _d="$HOME/.sortie/agent"; _s="$_d/daemon.sock"; mkdir -p "$_d" && chmod 700 "$_d" || exit 1; if ! "$1" --proxy --sock "$_s" </dev/null >/dev/null 2>&1; then nohup "$1" --daemon --sock "$_s" --state-dir "$_d" </dev/null >/dev/null 2>&1 & _i=0; while [ "$_i" -lt 60 ] && ! "$1" --proxy --sock "$_s" </dev/null >/dev/null 2>&1; do sleep 0.05; _i=$((_i + 1)); done; fi; exec "$1" --proxy --sock "$_s"`
	case daemon:
		execScript = `_sha() { if command -v sha256sum >/dev/null; then sha256sum; else shasum -a 256; fi; }; _h=$(_sha < "$1") && [ "${_h%% *}" = "$2" ] || exit 1; _s="$HOME/.sortie/agent/daemon.sock"; [ -S "$_s" ] || exit 42; exec "$1" --proxy --sock "$_s"`
	default:
		execScript = `_sha() { if command -v sha256sum >/dev/null; then sha256sum; else shasum -a 256; fi; }; _h=$(_sha < "$1") && [ "${_h%% *}" = "$2" ] && exec "$1" --stdio`
	}
	cmd := "sh -c " + remote.Quote(execScript) + " sh " + remote.Path(dst) + " " + remote.Quote(sum)
	stdin, stdout, closeFn, err := v.OpenStdio(ctx, cmd)
	if err != nil {
		if auto && fallback {
			a.writeErrLocked("warning: start sortie-agent failed; falling back to SSH shell\n")
			return nil, nil
		}
		return nil, err
	}
	c := agent.NewClient(stdin, stdout, closeFn)
	var ping agent.PingResult
	if err := c.Call(ctx, "ping", nil, &ping); err != nil {
		c.Close()
		if daemon && !startDaemon && ctx.Err() == nil {
			return nil, fmt.Errorf("%w: %w", errAgentDaemonNotRunning, err)
		}
		if auto && startDaemon {
			a.writeErrLocked("warning: sortie-agent ping failed; falling back to SSH shell\n")
			return nil, nil
		}
		return nil, fmt.Errorf("sortie-agent ping: %w", err)
	}
	return c, nil
}

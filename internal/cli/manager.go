package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/maci0/sortie/internal/execctx"
	"github.com/maci0/sortie/internal/github"
	"github.com/maci0/sortie/internal/gitrepo"
	"github.com/maci0/sortie/internal/textbound"
)

const managerRepo = "maci0/sortie-manager"

func init() {
	addCommand((*App).manager, "manager", "Fetch the latest Sortie Manager release, run it locally and open the browser. Requires Git and the release's pinned Bun on Linux or macOS. Press Ctrl-C to stop.", "manager", "non_idempotent", nil)
}

func (a *App) manager(ctx context.Context, args []string) error {
	if len(args) != 0 {
		return usageErrf("manager takes no arguments")
	}
	if a.json {
		return usageErrf("manager requires text output")
	}
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		return fmt.Errorf("sortie manager requires Linux or macOS")
	}
	bun, err := exec.LookPath("bun")
	if err != nil {
		return fmt.Errorf("install Bun from https://bun.sh to run sortie manager: %w", err)
	}
	cache, err := cacheDir()
	if err != nil {
		return err
	}
	rel, err := github.New("").LatestRelease(ctx, managerRepo)
	if err != nil {
		return fmt.Errorf("find latest Sortie Manager release: %w", err)
	}
	if !cacheReleaseTag(rel.Tag) {
		return fmt.Errorf("invalid Sortie Manager release tag")
	}
	dir, err := a.managerDir(ctx, filepath.Join(cache, "manager"), rel.Tag, bun)
	if err != nil {
		return err
	}
	return a.runManager(ctx, dir, bun)
}

func checkManagerBun(ctx context.Context, dir, bun string) error {
	data, err := os.ReadFile(filepath.Join(dir, "package.json"))
	if err != nil {
		return err
	}
	var pkg struct{ PackageManager string }
	if json.Unmarshal(data, &pkg) != nil || !strings.HasPrefix(pkg.PackageManager, "bun@") {
		return fmt.Errorf("missing Sortie Manager Bun version")
	}
	out, err := execctx.Command(ctx, bun, "--version").Output()
	if err != nil {
		return fmt.Errorf("check Bun version: %w", err)
	}
	if got := strings.TrimSpace(string(out)); "bun@"+got != pkg.PackageManager {
		return fmt.Errorf("Sortie Manager requires %s (installed Bun %s)", pkg.PackageManager, got)
	}
	return nil
}

// Only publish a release after its locked dependencies are installed.
func (a *App) managerDir(ctx context.Context, root, tag, bun string) (string, error) {
	dir := filepath.Join(root, tag)
	if _, err := os.Stat(dir); err == nil {
		return dir, checkManagerBun(ctx, dir, bun)
	} else if !os.IsNotExist(err) {
		return "", err
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp(root, ".install-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	errOut := a.errWriter()
	fmt.Fprintf(errOut, "Installing Sortie Manager %s\n", textbound.SingleLine(tag))
	args := append(gitrepo.SafeConfigArgs(), "-c", "advice.detachedHead=false", "clone", "--quiet", "--depth=1", "--branch", tag, "https://github.com/"+managerRepo+".git", tmp)
	clone := execctx.Command(ctx, "git", args...)
	clone.Dir = root
	clone.Env = append(clone.Environ(), "GIT_TERMINAL_PROMPT=0")
	clone.Stderr = errOut
	if err := clone.Run(); err != nil {
		return "", fmt.Errorf("download Sortie Manager %s: %w", tag, err)
	}
	if err := checkManagerBun(ctx, tmp, bun); err != nil {
		return "", err
	}
	install := execctx.Command(ctx, bun, "install", "--frozen-lockfile", "--ignore-scripts", "--silent")
	install.Dir = tmp
	install.Stdout, install.Stderr = errOut, errOut
	if err := install.Run(); err != nil {
		return "", fmt.Errorf("install Sortie Manager dependencies: %w", err)
	}
	if err := os.Rename(tmp, dir); err != nil {
		if _, statErr := os.Stat(dir); statErr != nil {
			return "", err
		}
		return dir, checkManagerBun(ctx, dir, bun)
	}
	return dir, nil
}

var managerLogin = regexp.MustCompile(`^open (http://127\.0\.0\.1:[0-9]{1,5}/login#[A-Za-z0-9_-]+)$`)

func (a *App) runManager(ctx context.Context, dir, bun string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, bun, "src/server.ts")
	cmd.Dir = dir
	cmd.Env = append(cmd.Environ(), "SORTIE_MANAGER_SORTIE="+exe, "LC_ALL=C", "TZ=UTC")
	cmd.Stderr = a.errWriter()
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = 5 * time.Second
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	lines := bufio.NewScanner(stdout)
	opener := "xdg-open"
	if runtime.GOOS == "darwin" {
		opener = "open"
	}
	for lines.Scan() {
		line := lines.Text()
		if match := managerLogin.FindStringSubmatch(line); match != nil {
			if opener == "" {
				continue
			}
			err := exec.CommandContext(ctx, opener, match[1]).Run()
			opener = ""
			if err == nil || ctx.Err() != nil {
				continue
			}
			fmt.Fprintln(a.errWriter(), "Browser unavailable. Open this private link locally:")
		}
		fmt.Fprintln(a.Out, line)
	}
	if lines.Err() != nil {
		cancel()
	}
	err = cmd.Wait()
	if lines.Err() != nil {
		return lines.Err()
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

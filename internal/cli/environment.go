package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/maci0/sortie/internal/remote"
	"github.com/maci0/sortie/internal/textbound"
	"github.com/maci0/sortie/internal/vm"
)

type ServiceExtras struct {
	ConnectAttempts int `yaml:"connect_attempts"`
	Versions        map[string]string
	Setup           []string
	Cache           []string
	Workdir         string
	TTL             time.Duration
	Restart         string
	Healthcheck     *serviceCheck
	Lock            map[string]string
	ProfileLock     string `yaml:"profile_lock"`
}

type serviceCheck struct {
	Command  string
	Interval time.Duration
	Timeout  time.Duration
}

func (x ServiceExtras) prepareEnvironment(f *runFlags) error {
	if x.ConnectAttempts < 0 || x.ConnectAttempts > 20 {
		return usageErrf("connect_attempts must be 1-20 when set")
	}
	f.connectAttempts = x.ConnectAttempts
	for tool, tag := range x.Versions {
		if f.profile != "" || (tool != "gauntlet" && tool != "microagent") || tag == "" {
			return usageErrf("versions accepts gauntlet and microagent release tags for Gauntlet services")
		}
	}
	f.versions = x.Versions
	if x.ProfileLock != "" {
		if f.profile == "" || f.profile == remote.ProfileShell {
			return usageErrf("profile_lock requires a script profile")
		}
		script, err := loadProfileScript(f.profile, f.profileFile)
		if err != nil {
			return err
		}
		if err := verifyProfileLock(f.profile, x.ProfileLock, script); err != nil {
			return err
		}
		f.profileLock = x.ProfileLock
	}
	if x.TTL < 0 {
		return usageErrf("ttl must be positive")
	}
	if h := x.Healthcheck; h != nil {
		if strings.TrimSpace(h.Command) == "" || strings.ContainsRune(h.Command, 0) || h.Interval < 0 || h.Timeout < 0 {
			return usageErrf("healthcheck needs a command and nonnegative interval and timeout")
		}
	}
	if err := validateCaches(x.Cache); err != nil {
		return err
	}
	f.caches = x.Cache
	f.check = x.Healthcheck
	for _, file := range x.Setup {
		b, err := readLocalFile(file)
		if err != nil {
			return fmt.Errorf("setup: %w", err)
		}
		if len(b) == 0 || bytes.IndexByte(b, 0) >= 0 {
			return usageErrf("expected a nonempty Bash setup script")
		}
		f.setup = append(f.setup, b)
	}
	for name, digest := range x.Lock {
		if name == "" || textbound.HasControl(name) {
			return usageErrf("invalid dependency path")
		}
		data, err := readLocalFile(name)
		if err != nil {
			return err
		}
		if fmt.Sprintf("%x", sha256.Sum256(data)) != digest {
			return usageErrf("dependency checksum mismatch for %s", textbound.DisplayPath(name))
		}
	}
	return nil
}

func (a *App) setupEnvironment(ctx context.Context, v *vm.VM, f runFlags) error {
	if len(f.caches) > 0 {
		if err := a.restoreCaches(ctx, v, f.caches); err != nil {
			return err
		}
	}
	for i, data := range f.setup {
		if err := runLaunchCommand(ctx, v, "bash -eu -s", bytes.NewReader(data)); err != nil {
			return fmt.Errorf("setup script %d failed: %w", i+1, err)
		}
	}
	return nil
}

func (h *serviceCheck) wait(ctx context.Context, v *vm.VM, workdir string) error {
	if h == nil {
		return nil
	}
	interval, timeout := h.Interval, h.Timeout
	if interval == 0 {
		interval = 2 * time.Second
	}
	if timeout == 0 {
		timeout = time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := "bash -eu -s"
	if workdir != "" {
		cmd = "cd " + remote.Path(workdir) + " && " + cmd
	}
	for {
		if err := v.RunCtx(ctx, cmd, strings.NewReader(h.Command+"\n"), nil, nil); err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return errors.Join(errors.New("service healthcheck failed"), ctx.Err())
		case <-time.After(interval):
		}
	}
}

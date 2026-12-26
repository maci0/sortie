package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/maci0/sortie/internal/remote"
	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/textbound"
	"github.com/maci0/sortie/internal/vm"
	"golang.org/x/crypto/ssh"
)

type ServiceExtras struct {
	ConnectAttempts int `yaml:"connect_attempts"`
	Versions        map[string]string
	Setup           []string
	Cache           []string
	Workdir         string
	TTL             manifestDuration
	Restart         string
	NoHold          bool `yaml:"no_hold"`
	Healthcheck     *serviceCheck
	Lock            map[string]string
	ProfileLock     string `yaml:"profile_lock"`
	ProfileName     string `yaml:"profile_name"`
}

type serviceCheck struct {
	Command  string
	Interval manifestDuration
	Timeout  manifestDuration
}

func (x ServiceExtras) prepareEnvironment(f *runFlags, launch bool) error {
	if x.ConnectAttempts < 0 || x.ConnectAttempts > 20 {
		return usageErrf("connect_attempts must be 1-20 when set")
	}
	f.connectAttempts = x.ConnectAttempts
	for _, tool := range slices.Sorted(maps.Keys(x.Versions)) {
		tag := x.Versions[tool]
		if f.profile != "" || (tool != "gauntlet" && tool != "microagent") || tag == "" {
			return usageErrf("versions accepts gauntlet and microagent release tags for Gauntlet services")
		}
	}
	f.versions = x.Versions
	if launch && f.profile == remote.ProfileCustom && x.ProfileName == "" { // running services without one can still be removed
		return usageErrf("profile_name is required when profile is a script path; ls shows it as the profile")
	}
	if x.ProfileName != "" {
		switch {
		case f.profile != remote.ProfileCustom:
			return usageErrf("profile_name requires a script path in profile")
		case !session.ValidName(x.ProfileName):
			return usageErrf("invalid profile_name (%s)", nameRules)
		case remote.KnownProfile(x.ProfileName):
			return usageErrf("profile_name %s is a built-in profile; use another name", x.ProfileName)
		}
		f.profileName = x.ProfileName
	}
	if x.ProfileLock != "" {
		if f.profile == "" || f.profile == remote.ProfileShell {
			return usageErrf("profile_lock requires a script profile")
		}
		if launch {
			script, err := loadProfileScript(f.profile, f.profileFile)
			if err != nil {
				return err
			}
			if err := verifyProfileLock(f.profile, x.ProfileLock, script); err != nil {
				return err
			}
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
	if launch {
		if err := f.loadSetup(x.Setup); err != nil {
			return err
		}
	}
	for _, name := range slices.Sorted(maps.Keys(x.Lock)) {
		digest := x.Lock[name]
		if name == "" || textbound.HasControl(name) {
			return usageErrf("invalid dependency path")
		}
		if len(digest) != sha256.Size*2 || strings.ContainsFunc(digest, func(r rune) bool {
			return !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f')
		}) {
			return usageErrf("lock digest for %s must be a lowercase SHA-256 digest", textbound.DisplayPath(name))
		}
		if !launch {
			continue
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

// loadSetup reads local setup scripts before provisioning, so a bad path starts no machine.
func (f *runFlags) loadSetup(files []string) error {
	for _, file := range files {
		if file == "" {
			return usageErrf("setup: empty script path")
		}
		b, err := readLocalFile(file)
		if err != nil {
			return fmt.Errorf("setup: %w", err)
		}
		if len(b) == 0 || bytes.IndexByte(b, 0) >= 0 {
			return usageErrf("setup: %s is not a nonempty Bash script", textbound.DisplayPath(file))
		}
		f.setup = append(f.setup, b)
	}
	return nil
}

// cloudInitStatus exists once cloud-init has started on this boot, which happens before sshd
// starts. Without it, status --wait would block on a machine where cloud-init never runs.
const cloudInitStatus = "/run/cloud-init/status.json"

// waitCloudInit waits for cloud-init, whose package installs and commands can outlast the start of
// sshd. A cloud-init error does not stop the launch: the machine may still be usable.
func (a *App) waitCloudInit(ctx context.Context, v *vm.VM, statusFile string) error {
	notice := time.AfterFunc(2*time.Second, func() { a.step("waiting for cloud-init to finish") })
	defer notice.Stop()
	err := runLaunchCommand(ctx, v, "if [ -e "+remote.Quote(statusFile)+" ] && command -v cloud-init >/dev/null 2>&1; then cloud-init status --wait; fi", nil)
	exit, ok := errors.AsType[*ssh.ExitError](err)
	if !ok || ctx.Err() != nil {
		return err
	}
	if exit.ExitStatus() != 2 { // 2: finished with recoverable errors
		a.step("cloud-init reported an error, continuing (run cloud-init status --long on the machine)")
	}
	return nil
}

// runScript runs the Bash script that scriptInput sends on standard input. It reads the whole script
// first: a command that reads standard input, such as ssh, would otherwise take the remaining lines
// and skip them. Without the NUL at its end the script was cut off, and none of it runs.
const runScript = `bash -eu -c 'IFS= read -r -d "" sortie_script || { echo "script arrived incomplete, nothing was run" >&2; exit 1; }; exec </dev/null; eval "$sortie_script"'`

// scriptInput ends script with a NUL, which no setup script or healthcheck command may contain.
func scriptInput(script string) io.Reader { return strings.NewReader(script + "\n\x00") }

func (a *App) setupEnvironment(ctx context.Context, v *vm.VM, f runFlags) error {
	if len(f.caches) > 0 {
		if err := a.restoreCaches(ctx, v, f.caches); err != nil {
			return err
		}
	}
	for i, data := range f.setup {
		if err := runLaunchCommand(ctx, v, runScript, scriptInput(string(data))); err != nil {
			return fmt.Errorf("setup script %d failed: %w", i+1, err)
		}
	}
	return nil
}

// wait runs the check until it passes or its timeout ends. A lost connection says nothing about the
// service, so wait dials conn again.
func (h *serviceCheck) wait(ctx context.Context, v *vm.VM, conn vm.Conn, workdir string) error {
	if h == nil {
		return nil
	}
	interval, timeout := time.Duration(h.Interval), time.Duration(h.Timeout)
	if interval == 0 {
		interval = 2 * time.Second
	}
	if timeout == 0 {
		timeout = time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := runScript
	if workdir != "" {
		cmd = "cd " + remote.Path(workdir) + " && " + cmd
	}
	var owned *vm.VM
	defer func() {
		if owned != nil {
			owned.Close()
		}
	}()
	var timer *time.Timer
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	for {
		err := v.RunCtx(ctx, cmd, scriptInput(h.Command), nil, nil)
		if err == nil {
			return nil
		}
		var unanswered error
		if _, exited := errors.AsType[*ssh.ExitError](err); !exited && ctx.Err() == nil {
			unanswered = fmt.Errorf("the last check returned no exit status, the connection may be lost: %w", err)
			v.Close()
			owned = nil
			// Only ctx bounds the attempts. A refused login or host key still ends them at once.
			if v, err = vm.DialAttempts(ctx, conn, math.MaxInt); err != nil {
				return fmt.Errorf("service healthcheck failed: lost the connection to the machine: %w", err)
			}
			owned = v
		}
		if ctx.Err() != nil {
			return errors.Join(errors.New("service healthcheck failed"), unanswered, ctx.Err())
		}
		if timer == nil {
			timer = time.NewTimer(interval)
		} else {
			timer.Reset(interval)
		}
		select {
		case <-ctx.Done():
			return errors.Join(errors.New("service healthcheck failed"), unanswered, ctx.Err())
		case <-timer.C:
		}
	}
}

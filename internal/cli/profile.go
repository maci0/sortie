package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/maci0/sortie/internal/backend"
	"github.com/maci0/sortie/internal/remote"
	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/textbound"
	"github.com/maci0/sortie/internal/vm"
)

// maxProfileFileBytes caps a profile script or --env-file read: each is uploaded whole.
const maxProfileFileBytes = 1 << 20

// envKeyPattern is a shell variable name: launch.sh exports each key, and docker --env-file reads it.
var envKeyPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// checkEnvKey refuses a -e NAME whose value cannot become one env file line: a NAME=VALUE (secrets
// never go on sortie's argv), a non-variable name, an unset or empty variable, or a value with a line
// break. No value appears in an error.
func checkEnvKey(key string) error {
	v := os.Getenv(key)
	switch {
	case strings.Contains(key, "="):
		return usageErrf("-e takes a variable name, not NAME=VALUE, so no value is on sortie's argv: use -e NAME or --env-file")
	case !envKeyPattern.MatchString(key):
		return usageErrf("-e: not a variable name")
	case v == "":
		return usageErrf("-e %s: %s is unset or empty in sortie's environment", key, key)
	case strings.ContainsAny(v, "\n\r"):
		return usageErrf("-e %s: the value has a line break, which the env file cannot carry", key)
	}
	return nil
}

// profileEnv is a script profile's env-file contract, mirrored from its script (profile_k0s.sh,
// profile_nomad.sh, profile_bench.py): the keys it exits 2 without, and the two it needs both or
// neither of. Checking here fails the launch before a machine starts; the script checks only
// after provisioning.
type profileEnv struct {
	required []string
	paired   []string
}

var profileEnvs = map[string]profileEnv{
	remote.ProfileK0s:       {required: []string{"K0S_TOKEN"}},
	remote.ProfileGHRunner:  {required: []string{"GH_RUNNER_URL", "GH_RUNNER_TOKEN"}},
	remote.ProfileBench:     {paired: []string{"GEEKBENCH_LICENSE_EMAIL", "GEEKBENCH_KEY"}},
	remote.ProfileGeekbench: {paired: []string{"GEEKBENCH_LICENSE_EMAIL", "GEEKBENCH_KEY"}},
	"postgres":              {required: []string{"POSTGRES_PASSWORD"}},
	"jupyter":               {required: []string{"JUPYTER_TOKEN"}},
	"vllm":                  {required: []string{"VLLM_MODEL"}},
	"code-server":           {required: []string{"PASSWORD"}},
}

var profileHelp = map[string]struct{ args, description string }{
	"redis":       {"", "Run an installed redis-server on loopback. Set REDIS_PORT to override 6379."},
	"postgres":    {"", "Run PostgreSQL on loopback. Put postgres and initdb on PATH. Set POSTGRES_PORT to override 5432."},
	"jupyter":     {"", "Run an installed jupyter-lab on loopback. Set JUPYTER_PORT to override 8888."},
	"ollama":      {"", "Run an installed Ollama server on loopback. Set OLLAMA_PORT to override 11434."},
	"vllm":        {"", "Serve a model with an installed vLLM on loopback. Set VLLM_PORT to override 8000."},
	"ray":         {"SCRIPT.py [ARGS...]", "Run a Python script with local Ray. Requires Linux user namespaces, unshare, ip and Python with Ray installed."},
	"code-server": {"", "Run an installed code-server on loopback. Set CODE_SERVER_PORT to override 8080."},
	"playwright":  {"", "Run an installed Playwright browser server on loopback. Set PLAYWRIGHT_PORT to override 3000."},
}

// parseEnvFile accepts the format launch.sh and docker run --env-file both read the same
// way: LF lines, each empty, a # comment, or NAME=VALUE with a shell variable name. It
// returns the last assignment per key. Values never appear in an error: they are secrets.
func parseEnvFile(b []byte) (map[string]string, error) {
	if bytes.ContainsAny(b, "\x00\r") {
		return nil, errors.New("contains NUL or CR; use LF line endings")
	}
	vals := make(map[string]string, bytes.Count(b, []byte("\n"))+1)
	for i, line := range bytes.Split(b, []byte("\n")) {
		if len(line) == 0 || line[0] == '#' {
			continue
		}
		key, val, ok := bytes.Cut(line, []byte("="))
		if !ok || !envKeyPattern.Match(key) {
			return nil, fmt.Errorf("line %d is not NAME=VALUE", i+1)
		}
		vals[string(key)] = string(val)
	}
	return vals, nil
}

// checkProfileEnv applies profileEnvs, so a missing or half-set key fails here instead of as exit 2
// on the machine. No value appears in an error: they are secrets.
func checkProfileEnv(profile string, vals map[string]string) error {
	want, ok := profileEnvs[profile]
	if !ok {
		return nil
	}
	for _, key := range want.required {
		if vals[key] == "" {
			return fmt.Errorf("the %s profile needs %s in its env file (an --env-file NAME=VALUE line, or -e %s)", profile, key, key)
		}
	}
	if len(want.paired) == 2 {
		first, second := vals[want.paired[0]] != "", vals[want.paired[1]] != ""
		if first != second {
			return fmt.Errorf("the %s profile needs both %s and %s in its env file, or neither", profile, want.paired[0], want.paired[1])
		}
	}
	return nil
}

// upload is one file a launch copies to the machine.
type upload struct {
	path string
	mode os.FileMode
	data []byte
}

// uploadAll sends uploads and extra jobs concurrently over the one shared SSH connection: a round
// trip apiece would wait out the one before it. Every failure is reported.
func uploadAll(ctx context.Context, v *vm.VM, uploads []upload, jobs ...func() error) error {
	all := make([]func() error, 0, len(uploads)+len(jobs))
	for _, u := range uploads {
		all = append(all, func() error { return v.UploadCtx(ctx, u.path, u.mode, bytes.NewReader(u.data)) })
	}
	all = append(all, jobs...)
	errs := make([]error, len(all))
	var wg sync.WaitGroup
	for i, job := range all {
		wg.Go(func() { errs[i] = job() })
	}
	wg.Wait()
	return errors.Join(errs...)
}

// readProfile loads the script a script profile runs and its env file, before any machine starts.
func (l *launch) readProfile() error {
	f := l.flags
	if f.profile == remote.ProfileShell {
		return nil
	}
	b, err := loadProfileScript(f.profile, f.profileFile)
	if err != nil {
		return err
	}
	if err := verifyProfileLock(f.profile, f.profileLock, b); err != nil {
		return err
	}
	l.profileScript = b
	return l.readEnvFile()
}

// readEnvFile loads and validates --env-file, then appends a NAME=VALUE line per -e from sortie's
// environment, before any machine starts. The -e lines come last, so they win on a duplicate key:
// the machine applies lines in order.
func (l *launch) readEnvFile() error {
	f := l.flags
	var b []byte
	vals := map[string]string{}
	if f.envFile != "" {
		var err error
		if b, err = readLocalFile(f.envFile); err != nil {
			return fmt.Errorf("--env-file: %w", err)
		}
		// Drop one leading UTF-8 BOM (Windows editors): it is not part of the first
		// key, and docker --env-file reads the uploaded bytes, so strip it for both
		// the check and the upload (as in backend.validPubkey and github.checksumFor).
		b = bytes.TrimPrefix(b, []byte{0xef, 0xbb, 0xbf})
		if vals, err = parseEnvFile(b); err != nil {
			return fmt.Errorf("--env-file %s: %w", textbound.DisplayPath(f.envFile), err)
		}
		if len(b) > 0 && b[len(b)-1] != '\n' {
			b = append(b, '\n')
		}
	}
	for _, key := range f.env {
		v := os.Getenv(key) // checkEnvKey refused an unset, empty or multi-line value at parse time
		vals[key] = v
		b = append(b, key+"="+v+"\n"...)
	}
	if f.profile == remote.ProfileNomad {
		ip, err := nomadIP(vals["NOMAD_SERVERS"])
		if err != nil {
			return err
		}
		if ip != "" {
			if _, err = nomadIdle(); err != nil {
				return err
			}
			l.nomadIP = ip
			b = append(b, "NOMAD_SERVERS="+ip+":4647\n"...)
		}
	}
	if err := checkProfileEnv(f.profile, vals); err != nil {
		return err
	}
	l.envFile = b
	return nil
}

// readLocalFile reads a regular file without following a final symlink (the env file carries
// secrets), up to maxProfileFileBytes.
func readLocalFile(p string) ([]byte, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return nil, err
	}
	f, err := textbound.OpenNoFollowRegular(abs)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", textbound.DisplayPath(abs), textbound.RedactFSErr(err))
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxProfileFileBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", textbound.DisplayPath(abs), textbound.RedactFSErr(err))
	}
	if len(b) > maxProfileFileBytes {
		return nil, fmt.Errorf("%s is over %d bytes", textbound.DisplayPath(abs), maxProfileFileBytes)
	}
	return b, nil
}

// launchProfile uploads a script profile's files and starts it in tmux on the machine.
func (a *App) launchProfile(ctx context.Context, v *vm.VM, s *session.Session, l *launch) error {
	d := sessionDirPath(s)
	args := s.Args
	// Geekbench reuses bench's script: --geekbench-only selects the CPU-only run.
	if s.Profile == remote.ProfileGeekbench {
		args = append([]string{"--geekbench-only"}, args...)
	}
	vars := remote.Vars{
		ID: s.ID, Dir: d, Keep: s.Keep, Cloud: l.backend.Cloud(), Release: backend.ReleaseFile,
		Image: s.Image, Args: args, Workdir: l.flags.workdir, Pull: l.flags.pull,
	}
	uploads := []upload{
		{d + "/vars", 0o600, vars.Render()},
		{d + "/launch.sh", 0o700, remote.Launch()},
		{d + "/profile", 0o700, l.profileScript},
	}
	if l.envFile != nil {
		uploads = append(uploads, upload{d + "/env", 0o600, l.envFile})
	}
	if err := uploadAll(ctx, v, uploads); err != nil {
		return err
	}
	a.step("starting profile %s", s.Profile)
	launchCtx, cancel := context.WithTimeout(ctx, setupTimeout)
	defer cancel()
	if err := runLaunchCommand(launchCtx, v, "bash "+remote.Path(d+"/launch.sh")); err != nil {
		return fmt.Errorf("profile launch on the machine failed: %w", err)
	}
	return nil
}

func (a *App) profiles() error {
	type profile struct {
		Name     string   `json:"name"`
		Required []string `json:"required"`
		Paired   []string `json:"paired"`
	}
	var items []profile
	for _, name := range launchProfiles() {
		env := profileEnvs[name]
		if a.json {
			items = append(items, profile{name, append([]string{}, env.required...), append([]string{}, env.paired...)})
			continue
		}
		switch {
		case len(env.required) > 0:
			fmt.Fprintf(a.Out, "%-12s requires %s\n", name, strings.Join(env.required, ", "))
		case len(env.paired) > 0:
			fmt.Fprintf(a.Out, "%-12s optional together: %s\n", name, strings.Join(env.paired, ", "))
		default:
			fmt.Fprintln(a.Out, name)
		}
	}
	if a.json {
		return a.emit(struct {
			Items []profile `json:"items"`
		}{items})
	}
	return nil
}

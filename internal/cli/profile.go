package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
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

// envKeyShown is the spelling of a NAME that an error repeats. Another word may be a value typed
// after -e.
var envKeyShown = regexp.MustCompile(`^[A-Z_][A-Z0-9_]*$`)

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
	case v == "" && !envKeyShown.MatchString(key):
		return usageErrf("-e names a variable that is unset or empty in sortie's environment")
	case v == "":
		return usageErrf("-e %s: %s is unset or empty in sortie's environment", key, key)
	case strings.ContainsAny(v, "\n\r") && !envKeyShown.MatchString(key):
		return usageErrf("-e names a variable whose value has a line break, which the env file cannot carry")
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

// profileArg is a profile's argument rule, mirrored from its script, which checks only after
// provisioning. An empty usage means no arguments.
type profileArg struct {
	usage string
	ok    func(args []string) bool
}

var noArgs = profileArg{ok: func(args []string) bool { return len(args) == 0 }}

// profileArgs lists the profiles that do not take every argument list. bench and geekbench ignore
// arguments, except the --geekbench-only that turns bench into geekbench.
var profileArgs = map[string]profileArg{
	remote.ProfileShell:     noArgs,
	remote.ProfileGeekbench: noArgs,
	remote.ProfileBench: {usage: "[--geekbench-only]", ok: func(args []string) bool {
		return len(args) == 0 || len(args) == 1 && args[0] == "--geekbench-only"
	}},
	"code-server":  noArgs,
	"devcontainer": noArgs,
	"docker":       noArgs,
	"gust":         noArgs,
	"jupyter":      noArgs,
	"ollama":       noArgs,
	"paseo":        noArgs,
	"playwright":   noArgs,
	"postgres":     noArgs,
	"redis":        noArgs,
	"relay":        noArgs,
	"vllm":         noArgs,
	"blender":      {"SCENE.blend OUTPUT_DIR FIRST_FRAME LAST_FRAME", func(args []string) bool { return len(args) == 4 }},
	"buildkit":     {"BUILDCTL_BUILD_FLAGS...", func(args []string) bool { return len(args) > 0 }},
	"ray":          {"SCRIPT.py [ARGS...]", func(args []string) bool { return len(args) > 0 && strings.HasSuffix(args[0], ".py") }},
}

// checkProfileArgs applies profileArgs before a machine starts. No argument appears in an error.
// typed says they come from a command line, where a misplaced option of run is likely.
func checkProfileArgs(profile string, args []string, typed bool) error {
	rule, ok := profileArgs[profile]
	if !ok || rule.ok(args) {
		return nil
	}
	want := "takes no arguments"
	if rule.usage != "" {
		want = "needs " + rule.usage
	}
	if typed && slices.ContainsFunc(args, isRunOption) {
		want += "; options go before PROFILE"
	}
	return usageErrf("the %s profile %s (see sortie help profile %[1]s)", profile, want)
}

// isRunOption reports whether arg is spelled like one of run's options.
func isRunOption(arg string) bool {
	if isHelpToken(arg) {
		return true
	}
	if long, ok := strings.CutPrefix(arg, "--"); ok {
		name, _, _ := strings.Cut(long, "=")
		return slices.Contains(runFlagNames(), name)
	}
	if !isFlagArg(arg) {
		return false
	}
	_, long := longRunOption(arg)
	_, short := new(runFlags).expandShort(arg[1:])
	return long || short
}

var profileHelp = map[string]string{
	"gauntlet":     "Clone this repository with a deploy key and run gauntlet on the current branch.",
	"shell":        "Open an interactive shell on the machine without launching a profile script.",
	"k0s":          "Join a k0s cluster as a worker node.",
	"nomad":        "Run a Nomad client worker joined to Sortie's managed server or NOMAD_SERVERS.",
	"bench":        "Run CPU, memory, disk and Geekbench benchmarks.",
	"geekbench":    "Run the Geekbench CPU benchmark only.",
	"blender":      "Render a Blender scene frame range.",
	"ghrunner":     "Register and run an ephemeral GitHub Actions self-hosted runner.",
	"paseo":        "Install and run a Paseo agent daemon.",
	"buildkit":     "Build container images with BuildKit (buildctl).",
	"docker":       "Install and start Docker Engine on the worker. Use --keep to retain a cloud VM after readiness.",
	"gust":         "Prepare a Linux x86-64 worker for Gust: Bubblewrap and swap. Keeps the machine for later builds. Set GUST_SWAP_GIB=0 for no swap.",
	"devcontainer": "Open a devcontainer workspace on the machine.",
	"redis":        "Run an installed redis-server on loopback. Set REDIS_PORT to override 6379.",
	"relay":        "Forward traffic between machines that cannot reach each other: a WireGuard hub, or a Tailscale peer relay with RELAY_MODE=peer-relay and TS_AUTHKEY. Add workers with scripts/relay-join.sh.",
	"postgres":     "Run PostgreSQL on loopback. Put postgres and initdb on PATH. Set POSTGRES_PORT to override 5432.",
	"jupyter":      "Run an installed jupyter-lab on loopback. Set JUPYTER_PORT to override 8888.",
	"ollama":       "Run an installed Ollama server on loopback. Set OLLAMA_PORT to override 11434.",
	"vllm":         "Serve a model with an installed vLLM on loopback. Set VLLM_PORT to override 8000.",
	"ray":          "Run a Python script with local Ray. Requires Linux user namespaces, unshare, ip and Python with Ray installed.",
	"code-server":  "Run an installed code-server on loopback. Set CODE_SERVER_PORT to override 8080.",
	"playwright":   "Run an installed Playwright browser server on loopback. Set PLAYWRIGHT_PORT to override 3000.",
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
			return fmt.Errorf("--env-file: %w", err)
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

var errFileTooLarge = errors.New("file exceeds size limit")

// readRegularFileCapped opens path without following a final symlink, optionally
// checks mode 0600, and reads up to limit bytes.
func readRegularFileCapped(path string, limit int64, private bool) ([]byte, error) {
	f, err := textbound.OpenNoFollowRegular(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if private {
		info, err := f.Stat()
		if err != nil {
			return nil, err
		}
		if info.Mode().Perm()&0o077 != 0 {
			return nil, fmt.Errorf("managed Nomad secret file %s must be private (mode 0600)", textbound.DisplayPath(path))
		}
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errFileTooLarge
	}
	return data, nil
}

// readRegularJSON opens path without following a final symlink and decodes up
// to limit bytes of JSON into dst.
func readRegularJSON[T any](path string, limit int64, dst *T) error {
	f, err := textbound.OpenNoFollowRegular(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return json.NewDecoder(io.LimitReader(f, limit)).Decode(dst)
}

// readLocalFile reads a regular file without following a final symlink (the env file carries
// secrets), up to maxProfileFileBytes.
func readLocalFile(p string) ([]byte, error) {
	if p == "" {
		return nil, usageErrf("empty file path")
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return nil, err
	}
	b, err := readRegularFileCapped(abs, maxProfileFileBytes, false)
	if errors.Is(err, errFileTooLarge) {
		return nil, fmt.Errorf("%s is over %d bytes", textbound.DisplayPath(abs), maxProfileFileBytes)
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", textbound.DisplayPath(abs), textbound.RedactFSErr(err))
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
	if s.Profile == "gust" {
		uploads = append(uploads, upload{d + "/gust-name", 0o600, []byte(s.Name + "\n")})
	}
	if l.envFile != nil {
		uploads = append(uploads, upload{d + "/env", 0o600, l.envFile})
	}
	if err := uploadAll(ctx, v, uploads); err != nil {
		return err
	}
	a.step("starting profile %s", s.ProfileName())
	if err := runLaunchCommand(ctx, v, "bash "+remote.Path(d+"/launch.sh"), nil); err != nil {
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
	const textCol = len("devcontainer  ")
	head := fmt.Sprintf("%-*s%s\n", textCol, "PROFILE", "DESCRIPTION")
	if a.styled() {
		head = paint(styleBold, strings.TrimSuffix(head, "\n")) + "\n"
	}
	width := textWidth
	if columns := a.outWidth(); columns >= textCol+minTextCol {
		width = min(width, columns)
	}
	var text strings.Builder
	text.WriteString(head)
	for _, name := range launchProfiles() {
		env := profileEnvs[name]
		if a.json {
			items = append(items, profile{name, append([]string{}, env.required...), append([]string{}, env.paired...)})
			continue
		}
		fmt.Fprintf(&text, "%-*s%s\n", textCol, name, wrapTextAt(profileHelp[name], textCol, textCol, width))
		switch indent := strings.Repeat(" ", textCol); {
		case len(env.required) > 0:
			text.WriteString(indent + "needs " + strings.Join(env.required, " and ") + "\n")
		case len(env.paired) > 0:
			text.WriteString(indent + "optional: " + strings.Join(env.paired, " with ") + "\n")
		}
	}
	if a.json {
		return a.emit(struct {
			Items []profile `json:"items"`
		}{items})
	}
	_, err := io.WriteString(a.Out, text.String())
	return err
}

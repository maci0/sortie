// Package remote holds the scripts a session runs on its machine and renders their variables.
package remote

import (
	"bytes"
	"embed"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"
)

//go:embed setup.sh
var setup []byte

//go:embed run.sh
var run []byte

//go:embed launch.sh
var launch []byte

//go:embed toolchains.sh
var toolchains []byte

//go:embed relay_hub.sh
var relayHub string

//go:embed relay_worker.sh
var relayWorker string

// profiles holds the built-in script profiles, profile_NAME.EXT, each run through its shebang.
//
//go:embed profile_*.sh profile_*.py
var profiles embed.FS

// Setup is the setup.sh script run on the machine. Like Run and Launch it
// returns a copy, so no caller can mutate the shared embedded bytes.
func Setup() []byte { return bytes.Clone(setup) }

// Run holds the gauntlet profile's remote run.sh script.
func Run() []byte { return bytes.Clone(run) }

// Launch returns launch.sh, which starts a script profile in tmux on the machine.
func Launch() []byte { return bytes.Clone(launch) }

// Toolchains is toolchains.sh: run.sh runs it on a cloud VM, and the grok backend installs it as the
// repo environment's install command, so the repository's pinned toolchains need no agent.
func Toolchains() []byte { return bytes.Clone(toolchains) }

// RelayHub is relay_hub.sh, which gives a worker an address on a running relay. RelayWorker is
// relay_worker.sh, which connects the worker.
func RelayHub() string    { return relayHub }
func RelayWorker() string { return relayWorker }

// Profile names. gauntlet runs setup.sh and run.sh, shell runs nothing, custom runs the user's own
// file, and geekbench runs bench's script (ProfileScript) with --geekbench-only.
const (
	ProfileGauntlet  = "gauntlet"
	ProfileShell     = "shell"
	ProfileCustom    = "custom"
	ProfileGeekbench = "geekbench"
	// Profiles that own a script reading the env file: the launcher checks their contract before a
	// machine starts. Geekbench reads the same file through bench's script, and profileEnvs carries
	// its pair too.
	ProfileBench    = "bench"
	ProfileK0s      = "k0s"
	ProfileNomad    = "nomad"
	ProfileGHRunner = "ghrunner"
	ProfileRelay    = "relay"
)

// ProfileScript returns the built-in script for a script profile, false for any other name.
func ProfileScript(name string) ([]byte, bool) {
	if !KnownProfile(name) {
		return nil, false // also keeps glob metacharacters out of the pattern below
	}
	if name == ProfileGeekbench {
		name = "bench"
	}
	matches, err := fs.Glob(profiles, "profile_"+name+".*")
	if err != nil || len(matches) != 1 {
		return nil, false
	}
	b, err := profiles.ReadFile(matches[0])
	return b, err == nil
}

// profileNames is Profiles' list, built once at init: KnownProfile runs per loaded
// session (session.validate), and the embedded set never changes, so a per-call
// ReadDir plus sort is wasted work. Profiles clones it, so callers may edit theirs.
var profileNames = func() []string {
	names := []string{ProfileGauntlet, ProfileShell, ProfileCustom, ProfileGeekbench}
	entries, _ := profiles.ReadDir(".") // embedded: cannot fail
	for _, e := range entries {
		base := strings.TrimSuffix(e.Name(), path.Ext(e.Name()))
		names = append(names, strings.TrimPrefix(base, "profile_"))
	}
	slices.Sort(names)
	return names
}()

// Profiles lists every profile name, sorted; custom is selected only by a script path given to run.
func Profiles() []string { return slices.Clone(profileNames) }

// KnownProfile checks profileNames directly to avoid the copy in Profiles.
// Sessions record the known default, gauntlet, as an empty Profile.
func KnownProfile(name string) bool { return slices.Contains(profileNames, name) }

// SessionDir holds one session's files on the machine: scripts, binaries, keys, log, exit status.
// It lives here, not in a backend: cloud and ssh backends share it.
const SessionDir = "~/.sortie/{id}"

// Vars holds session settings sourced by the scripts.
type Vars struct {
	ID, Dir, Repo, Branch, Workdir string
	GitName, GitEmail              string
	HaveKey, Keep, Cloud, Agy      bool
	Release                        string // release file a cloud VM's agent watches
	Pull                           string
	Image                          string // container image launch.sh runs the profile in; empty: on the machine
	Args                           []string
}

// Render returns Vars as bash assignments: strings quoted (a leading ~/ becomes "$HOME"/),
// bools as 1 or an empty string, Args as an array.
func (v Vars) Render() []byte {
	var b strings.Builder
	line := func(k, val string) { fmt.Fprintf(&b, "%s=%s\n", k, val) }
	line("ID", Quote(v.ID))
	line("D", Path(v.Dir))
	line("REPO", Quote(v.Repo))
	line("BRANCH", Quote(v.Branch))
	line("WORKDIR", Path(v.Workdir))
	line("GN", Quote(v.GitName))
	line("GE", Quote(v.GitEmail))
	line("HAVE_KEY", flag(v.HaveKey))
	line("KEEP", flag(v.Keep))
	line("CLOUD", flag(v.Cloud))
	line("RELEASE", Path(v.Release))
	line("IMAGE", Quote(v.Image))
	line("PULL", Quote(v.Pull))
	line("SORTIE_AGY", flag(v.Agy))
	q := make([]string, len(v.Args))
	for i, a := range v.Args {
		q[i] = Quote(a)
	}
	line("ARGS", "("+strings.Join(q, " ")+")")
	return []byte(b.String())
}

// flag renders a bool the way the scripts test it: non-empty is true.
func flag(on bool) string {
	if on {
		return "1"
	}
	return "''"
}

// Quote single-quotes s for bash.
func Quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// Path quotes a remote path, keeping ~ and a leading ~/ expandable as "$HOME".
func Path(p string) string {
	if p == "~" {
		return `"$HOME"`
	}
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		return `"$HOME"/` + Quote(rest)
	}
	return Quote(p)
}

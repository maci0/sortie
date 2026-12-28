package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/maci0/sortie/internal/backend"
	"github.com/maci0/sortie/internal/execctx"
	"github.com/maci0/sortie/internal/github"
	"github.com/maci0/sortie/internal/gitrepo"
	"github.com/maci0/sortie/internal/remote"
	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/textbound"
	"github.com/maci0/sortie/internal/vm"
)

// maxPubKeyBytes caps doctor's sibling .pub read: a public key is one short line.
// The caller ignores the read error (losing only the mismatch warning), so an
// oversized sibling reads as absent, not a doctor failure.
const maxPubKeyBytes = 16 << 10

// grokSortieAgents lists the live Grok agents sortie launched; tests swap it for a fixed list.
var grokSortieAgents = backend.GrokSortieAgents

// RunPod doctor probes; tests swap them for fixed responses.
var (
	runPodAccountBalance = backend.RunPodAccountBalance
	runPodAccountQuota   = backend.RunPodAccountQuota
	runPodSortiePods     = backend.RunPodSortiePods
)

// check is one doctor line: a failed check makes doctor exit 1, a warning does not.
type check struct {
	name string
	err  error
	warn bool
}

// grokAgentChecks lists untracked Grok agents launched by Sortie for removal with rm --force AGENT,
// which refuses an Unknown one.
func (a *App) grokAgentChecks(ctx context.Context) []check {
	const name = "Grok agents sortie launched"
	agents, err := grokSortieAgents(ctx)
	if err != nil {
		return []check{{name: name, err: err, warn: true}}
	}
	sessions, err := a.Store.List()
	if err != nil {
		return []check{{name: name, err: err, warn: true}}
	}
	tracked := map[string]bool{}
	for _, s := range sessions {
		if s.Backend == "grok" && s.Agent != "" {
			tracked[s.Agent] = true
		}
	}
	var untracked []check
	for _, ag := range agents {
		if tracked[ag.ID] {
			continue
		}
		state := string(ag.Status)
		if ag.Paused {
			state = "paused"
		} else if ag.Status == backend.Finished {
			state = "idle"
		}
		advice := fmt.Sprintf("sortie rm --force %s releases it and deletes its conversation", ag.ID)
		if ag.Status == backend.Unknown {
			advice = "sortie rm refuses a state it does not recognize; check the agent in the Grok dashboard"
		}
		untracked = append(untracked, check{
			name: fmt.Sprintf("Grok agent %s (%s) %q", ag.ID, state, ag.Name),
			err:  errors.New("no session tracks it; " + advice), warn: true})
	}
	if len(untracked) == 0 {
		return []check{{name: name + ": every live one has a session"}}
	}
	return untracked
}

// runpodPodChecks lists untracked RunPod pods whose names start with sortie- so users
// can terminate leaked GPU spend.
func (a *App) runpodPodChecks(ctx context.Context) []check {
	const name = "RunPod pods sortie launched"
	pods, err := runPodSortiePods(ctx)
	if err != nil {
		return []check{{name: name, err: err, warn: true}}
	}
	sessions, err := a.Store.List()
	if err != nil {
		return []check{{name: name, err: err, warn: true}}
	}
	tracked := map[string]bool{}
	for _, s := range sessions {
		if s.Backend == "runpod" && s.Agent != "" {
			tracked[s.Agent] = true
		}
	}
	var untracked []check
	for _, p := range pods {
		if tracked[p.ID] {
			continue
		}
		detail := cmp.Or(p.Status, "UNKNOWN")
		if p.GPU != "" {
			if p.GPUCount > 1 {
				detail += fmt.Sprintf(", %dx %s", p.GPUCount, p.GPU)
			} else {
				detail += ", " + p.GPU
			}
		}
		if p.CostPerHour > 0 {
			detail += fmt.Sprintf(", $%.2f/hr", p.CostPerHour)
		}
		untracked = append(untracked, check{
			name: fmt.Sprintf("RunPod pod %s (%s) %q", p.ID, detail, p.Name),
			err:  errors.New("no session tracks it; remove or terminate it in the RunPod console to avoid unintended GPU spend"),
			warn: true,
		})
	}
	if len(untracked) == 0 {
		return []check{{name: name + ": every live one has a session"}}
	}
	return untracked
}

// doctor reports whether a run with these flags could start, without starting anything.
func (a *App) doctor(ctx context.Context, args []string) error {
	// Only the flags that change what doctor checks: the rest change a run, not its preconditions,
	// so accepting them would claim a check that cannot reflect them.
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.String("backend", "", "backend")
	host := fs.String("host", "", "ssh server")
	provider := fs.String("provider", "", "external provider")
	profile := fs.String("profile", remote.ProfileGauntlet, "profile")
	all := fs.Bool("all", false, "check everything")
	fs.BoolVar(all, "a", false, "short for --all")
	help, err := a.parseNoArgs(fs, args, "doctor takes no arguments; name a profile with --profile (see sortie doctor --help)")
	if help || err != nil {
		return err
	}
	prof := textbound.TrimEnvToken(*profile)
	if prof == "" {
		return usageErrf("--profile needs a value")
	}
	if !slices.Contains(launchProfiles(), prof) {
		if near := closest(prof, launchProfiles()); near != "" {
			return usageErrf("unknown --profile; did you mean %q? (see sortie profiles)", near)
		}
		return usageErrf("unknown --profile; use one of %s", strings.Join(launchProfiles(), ", "))
	}
	// The set flags become run's; --profile becomes its PROFILE, after "--". With --all, --host and
	// --provider apply to their own backends' checks, not to the selected backend.
	var runArgs []string
	var emptyErr error
	fs.Visit(func(fl *flag.Flag) {
		if (fl.Name == "host" || fl.Name == "provider") && textbound.TrimEnvToken(fl.Value.String()) == "" && emptyErr == nil {
			emptyErr = usageErrf("--%s needs a value", fl.Name)
		}
		if fl.Name == "backend" || !*all && (fl.Name == "host" || fl.Name == "provider") {
			runArgs = append(runArgs, "--"+fl.Name+"="+fl.Value.String())
		}
	})
	if emptyErr != nil {
		return emptyErr
	}
	f, err := parseRunOptions(append(runArgs, "--", prof))
	if err != nil {
		return err
	}
	if err := checkExperimentalBackend(f.backend); err != nil {
		return err
	}
	if *all {
		if h := textbound.TrimEnvToken(*host); h != "" {
			f.host = h
		}
		if p := foldBackendName(textbound.TrimEnvToken(*provider)); p != "" {
			f.provider = p
		}
	}
	// prepare's split: only gauntlet needs the token, microagent config and git
	// identity; gauntlet and every grok launch need a clean repo.
	gauntlet := f.profile == ""
	needRepo := gauntlet || f.backend == "grok"
	home, herr := textbound.HomeDir()
	// With no home, the per-backend files below name no operator path: report the
	// cause instead of probing an anchor (a planted file there would pass while a
	// launch refuses), as the microagent config check does.
	var homeErr error
	if herr != nil {
		homeErr = fmt.Errorf("home directory: %w", herr)
	}
	onPath := func(bin string) error {
		_, err := exec.LookPath(bin)
		if errors.Is(err, exec.ErrNotFound) {
			return errors.New("not found")
		}
		return err
	}
	exists := func(p string) error {
		_, err := os.Stat(p)
		if err != nil {
			return textbound.RedactFSErr(err)
		}
		return nil
	}
	// homeFile checks one of a backend's files under home; with no home it reports
	// the cause instead of statting a cwd-relative path.
	homeFile := func(rel string) error {
		if homeErr != nil {
			return homeErr
		}
		return exists(filepath.Join(home, rel))
	}
	// Built before the key check so it matches the backend, as prepare does (it fails exactly
	// when a launch would): a cloud VM accepts only the key file (FileKeyPubAndErr), an ssh server
	// also ssh-agent keys (HasUsableKey), a provider's machine those but certificates (UsablePubKey).
	b, berr := backend.New(f.backend, f.options())
	// The checks that leave the machine (gh token, git repo and identity, the Grok agent list, an
	// SSH probe) are independent, so they run while the local checks below are built: doctor then
	// costs its slowest probe, not their sum.
	var wg sync.WaitGroup
	var terr error
	if gauntlet {
		wg.Go(func() { _, terr = github.TokenCtx(ctx) })
	}
	var rerr, cfgErr error
	var info gitrepo.Info
	var cfg string
	if needRepo {
		wg.Go(func() {
			if info, rerr = gitrepo.CheckCtx(ctx); rerr != nil || !gauntlet {
				return
			}
			// One git call answers both identity rows (as in prepare).
			cfg, cfgErr = gitrepo.GitCtx(ctx, "config", "--get-regexp", "-z", `^user\.(name|email)$`)
		})
	}
	var grokLoginErr error
	var grokChecks []check
	if f.backend == "grok" {
		grokLoginErr = homeFile(".grok/auth.json")
		if grokLoginErr == nil && !*all {
			wg.Go(func() { grokChecks = a.grokAgentChecks(ctx) })
		}
	}
	var serverChecks []check
	if f.backend == "ssh" && berr == nil {
		wg.Go(func() { serverChecks = a.probeServer(ctx, b, *all) })
	}
	var runpodKeySet bool
	var runpodBalance float64
	var runpodBillingMode string
	var runpodBalanceErr error
	var runpodQuota backend.RunPodQuota
	var runpodQuotaErr error
	var runpodPodChecks []check
	if f.backend == "runpod" {
		runpodKeySet = backend.HasRunPodAPIKey()
		if !runpodKeySet {
			runpodBalanceErr = errNoRunPodKey
		} else {
			wg.Go(func() {
				pctx, cancel := context.WithTimeout(ctx, probeTimeout)
				defer cancel()
				runpodBalance, runpodBillingMode, runpodBalanceErr = runPodAccountBalance(pctx)
			})
			wg.Go(func() {
				pctx, cancel := context.WithTimeout(ctx, probeTimeout)
				defer cancel()
				runpodQuota, runpodQuotaErr = runPodAccountQuota(pctx)
			})
			if !*all {
				wg.Go(func() {
					pctx, cancel := context.WithTimeout(ctx, probeTimeout)
					defer cancel()
					runpodPodChecks = a.runpodPodChecks(pctx)
				})
			}
		}
	}
	// Cloud skips HasUsableKey's agent dial; one signer load serves both the SSH-key
	// and derived-public-key checks.
	var keyErr error
	var derivedPub string
	var derivedErr error
	cloud := berr == nil && b.Cloud()
	if cloud {
		derivedPub, derivedErr = vm.FileKeyPubAndErr()
		keyErr = derivedErr
	} else if f.backend == "provider" || f.backend == "runpod" {
		_, keyErr = authorizedPubKey(func() (string, error) { return vm.UsablePubKey(ctx) })
	} else {
		keyErr = vm.HasUsableKey(ctx)
	}
	// cacheDir is a launch/update precondition (a relative XDG_CACHE_HOME fails
	// there), so doctor checks it too; success names where downloads land.
	cache, cacheErr := cacheDir()
	cacheName := "release cache dir"
	if cacheErr == nil {
		cacheName = "release cache dir " + textbound.DisplayPath(cache)
	}
	keyPath := vm.KeyPath()
	// A relative SORTIE_SSH_KEY resolves against the cwd: report that in both key
	// checks (as a launch does) instead of reading a cwd key.
	if kerr := vm.KeyPathErr(); kerr != nil {
		keyErr = kerr
		derivedErr = kerr
		derivedPub = ""
	}
	// auth() dials a relative SSH_AUTH_SOCK cwd-relative, the dependence KeyPathErr
	// refuses for SORTIE_SSH_KEY: report it on the key line for ssh (cloud backends
	// ignore the agent socket).
	if !cloud {
		if serr := vm.AgentSockErr(); serr != nil && keyErr == nil {
			keyErr = serr
		}
	}
	checks := []check{
		{name: "git on PATH", err: onPath("git")},
		{name: "SSH key " + textbound.DisplayPath(keyPath), err: keyCheckErr(keyErr, keyPath)},
	}
	if gauntlet {
		// A default microagent config with no home names no operator file: report
		// the cause instead of probing the temp-dir anchor (a planted file there
		// would pass while a launch refuses).
		microCfg, microErr := microagentConfig()
		if microErr == nil {
			if microErr = checkMicroagentConfig(microCfg); microErr != nil { // the check's name has the path
				if text, ok := strings.CutPrefix(microErr.Error(), "microagent config at "+textbound.DisplayPath(microCfg)+": "); ok {
					microErr = errors.New(text)
				}
			}
		}
		checks = append(checks, check{name: "microagent config " + textbound.DisplayPath(microCfg), err: microErr})
	}
	checks = append(checks, check{name: cacheName, err: cacheErr})
	// DefaultStore ignores a relative XDG_STATE_HOME, so FAIL it here
	// (store-backed commands refuse it at dispatch; doctor runs).
	if serr := session.StateDirErr(); serr != nil {
		checks = append(checks, check{name: "session state dir", err: serr})
	} else {
		checks = append(checks, check{name: "session state dir " + textbound.DisplayPath(a.Store.Dir)})
	}
	if merr := vm.MuxSocketErr(os.Getenv("SORTIE_MUX")); merr != nil {
		checks = append(checks, check{name: "SSH mux socket (SORTIE_MUX)", err: merr})
	}
	if agentEnabled() {
		explicit, auto, aerr := agentSpec()
		switch {
		case aerr != nil:
			checks = append(checks, check{name: "opt-in guest helper (SORTIE_AGENT)", err: aerr})
		case !auto:
			checks = append(checks, check{name: "opt-in guest helper " + textbound.DisplayPath(explicit)})
		default:
			if found := a.findLocalAgentBinary(); found != "" {
				checks = append(checks, check{name: "opt-in guest helper " + textbound.DisplayPath(found)})
			} else {
				checks = append(checks, check{name: "opt-in guest helper (SORTIE_AGENT=1)", err: errors.New("no local sortie-agent binary found; falls back to SSH shell (build with make build-agent)"), warn: true})
			}
		}
		if agentDaemonEnabled() {
			checks = append(checks, check{name: "opt-in guest helper daemon (SORTIE_AGENT_DAEMON=1)"})
		}
	} else if raw := strings.Trim(os.Getenv("SORTIE_AGENT_DAEMON"), " \t\r\n"); strings.EqualFold(raw, "1") || strings.EqualFold(raw, "true") {
		checks = append(checks, check{name: "opt-in guest helper daemon (SORTIE_AGENT_DAEMON)", err: errors.New("ignored while SORTIE_AGENT is disabled"), warn: true})
	}
	wg.Wait()
	if gauntlet {
		checks = append(checks, check{name: "GitHub token", err: tokenCheckErr(terr)})
	}
	if needRepo {
		// Kept out of rerr: the identity and gitref checks do not depend on the name.
		repoErr := rerr
		if name := path.Base(info.Repo); rerr == nil && gauntlet && berr == nil && strings.Contains(b.Workdir(), "{repo}") && slices.Contains(sessionFiles, name) {
			repoErr = fmt.Errorf("cannot check out a repository named %s on %s: sortie uses that name in the session directory", name, f.backend)
		}
		checks = append(checks, check{name: "current dir is a clean, pushed GitHub repo", err: repoErr})
	}
	if gauntlet && rerr == nil {
		name, email := "", ""
		if cfgErr == nil {
			name, email = parseGitIdentity(cfg)
		}
		// Its failure fails both rows. Neither key set is not one, though git exits 1.
		if cfgErr != nil && !gitConfigNoMatch(cfgErr) {
			checks = append(checks, check{name: "git user.name", err: cfgErr}, check{name: "git user.email", err: cfgErr})
		} else {
			for _, id := range []struct{ key, val string }{{"user.name", name}, {"user.email", email}} {
				var err error
				if id.val == "" {
					err = errors.New("git " + id.key + " is not set")
				}
				checks = append(checks, check{name: "git " + id.key, err: err})
			}
		}
	}

	backendName := "backend"
	if berr == nil {
		backendName += " " + f.backend
	}
	checks = append(checks, check{name: backendName, err: berr})
	if cloud {
		// Derive the public half from the private key, as prepare does, so a bad
		// key FAILs here instead of yielding an undialable VM. The check is named
		// after the private key prepare validates.
		var pubErr error
		var derived string
		if derivedErr != nil {
			pubErr = derivedErr
		} else {
			derived, pubErr = backend.ValidatePubKey(derivedPub, keyPath)
		}
		checks = append(checks, check{name: "public key (derived from " + textbound.DisplayPath(keyPath) + ")", err: keyCheckErr(pubErr, keyPath)})
		// A mismatched sibling .pub warns, never fails: prepare ignores it, but
		// other tools (ssh-agent, installers) read it and a stale one misleads
		// hand checks. Open without following symlinks or blocking on a FIFO.
		if b2, sibErr := readRegularFileCapped(keyPath+".pub", maxPubKeyBytes, false); pubErr == nil && sibErr == nil {
			if sibling, serr := backend.ValidatePubKey(string(b2), keyPath); serr == nil && sibling != derived {
				checks = append(checks, check{name: "public key " + textbound.DisplayPath(keyPath+".pub") + " does not match the private key (ignored; regenerate it with ssh-keygen -y -f " + textbound.DisplayPath(keyPath) + " > " + textbound.DisplayPath(keyPath) + ".pub)", err: errors.New("ignored: the public half is derived from the private key"), warn: true})
			}
		}
	}
	switch f.backend {
	case "grok":
		checks = append(checks, check{name: "grok login ~/.grok/auth.json", err: grokLoginErr})
		if grokLoginErr == nil {
			checks = append(checks, grokChecks...)
		}
	case "agy":
		settingsErr := homeFile(".gemini/antigravity-cli/settings.json")
		checks = append(checks,
			check{name: "agy on PATH", err: onPath("agy")},
			check{name: "tmux on PATH", err: onPath("tmux")},
			check{name: "agy settings ~/.gemini/antigravity-cli/settings.json", err: settingsErr})
	case "provider":
		if berr == nil {
			bin := backend.ProviderBinary(f.provider)
			checks = append(checks, check{name: bin + " on PATH", err: onPath(bin)})
		}
	case "runpod":
		if runpodBalanceErr != nil {
			checks = append(checks, check{name: "RunPod API key", err: runpodBalanceErr})
		} else {
			label := fmt.Sprintf("RunPod API key ($%.2f", runpodBalance)
			if runpodBillingMode != "" {
				label += " " + runpodBillingMode
			}
			label += ")"
			checks = append(checks, check{name: label})
		}
		if runpodKeySet {
			if runpodQuotaErr != nil {
				checks = append(checks, check{name: "RunPod account quota", err: runpodQuotaErr, warn: true})
			} else {
				qlabel := fmt.Sprintf("RunPod account quota (%d active GPUs across %d pods", runpodQuota.ActiveGPUs, runpodQuota.ActivePods)
				if runpodQuota.SpendRateLimit != nil {
					qlabel += fmt.Sprintf(", spend rate $%.2f/$%.2f/hr", runpodQuota.SpendRateCurrent, *runpodQuota.SpendRateLimit)
				} else if runpodQuota.SpendRateCurrent > 0 {
					qlabel += fmt.Sprintf(", spend rate $%.2f/hr", runpodQuota.SpendRateCurrent)
				}
				qlabel += ")"
				checks = append(checks, check{name: qlabel})
			}
		}
		if runpodKeySet && !*all {
			checks = append(checks, runpodPodChecks...)
		}
	case "ssh":
		if berr == nil {
			checks = append(checks, serverChecks...)
		}
	}

	if *all {
		checks = append(checks, a.doctorAll(ctx, f, homeFile, onPath, rerr, terr)...)
	}
	return a.reportDoctor(ctx, f.backend, checks)
}

func (a *App) reportDoctor(ctx context.Context, name string, checks []check) error {
	type checkResult struct {
		Name    string  `json:"name"`
		Status  string  `json:"status"`
		Message *string `json:"message"`
	}
	results := make([]checkResult, len(checks))
	failed := 0
	for i, c := range checks {
		status := "ok"
		switch {
		case c.err != nil && c.warn:
			status = "warn"
		case c.err != nil:
			status = "fail"
			failed++
		}
		// One shareable line: c.err may carry raw key/config paths, and
		// terminal escapes must not reach pasted output.
		results[i] = checkResult{Name: textbound.SingleLine(textbound.RedactHome(c.name)), Status: status}
		if c.err != nil {
			results[i].Message = optional(textbound.SingleLine(textbound.RedactHome(c.err.Error())))
		}
	}
	if a.json {
		if err := a.emit(struct {
			Backend string        `json:"backend"`
			OK      bool          `json:"ok"`
			Checks  []checkResult `json:"checks"`
		}{name, failed == 0, results}); err != nil {
			return err
		}
	} else {
		const markCol = len("FAIL  ")
		marks := map[string]string{"ok": "ok", "warn": "warn", "fail": "FAIL"}
		width, styled := a.outWidth(), a.styled() // redirected output keeps one line per check
		for _, r := range results {
			mark, text := marks[r.Status], r.Name
			if r.Message != nil {
				text += ": " + *r.Message
			}
			if width > 2*markCol {
				text = wrapTextAt(text, markCol, markCol, width-1)
			}
			pad := strings.Repeat(" ", markCol-len(mark))
			if styled {
				mark = paint(stateStyle(mark), mark)
			}
			fmt.Fprintln(a.Out, mark+pad+text)
		}
	}
	// An interrupt during a probe (token, git, server) is not a failed check:
	// return it so Main reports interrupted (130), not exit 1.
	if err := ctx.Err(); err != nil {
		return err
	}
	if failed > 0 {
		return withKind(kindCheckFailed, errors.New(plural(failed, "doctor check")+" failed"))
	}
	return nil
}

var errNoRunPodKey = errors.New("RUNPOD_API_KEY is not set, and ~/.runpod/config.toml has no key")

// doctorAll checks optional paths without provisioning or contacting cloud APIs.
func (a *App) doctorAll(ctx context.Context, f runFlags, homeFile, onPath func(string) error, repoErr, tokenErr error) []check {
	var checks []check
	warning := func(name string, err error) {
		checks = append(checks, check{name: name, err: err, warn: true})
	}
	if f.backend != "grok" {
		warning("grok login ~/.grok/auth.json", homeFile(".grok/auth.json"))
	}
	if agyOn, _ := experimentalAgyEnabled(); agyOn && f.backend != "agy" {
		warning("agy on PATH", onPath("agy"))
		warning("tmux on PATH, for agy", onPath("tmux"))
		warning("agy settings ~/.gemini/antigravity-cli/settings.json", homeFile(".gemini/antigravity-cli/settings.json"))
	}
	if f.backend != "agy" && f.backend != "grok" {
		_, err := vm.FileKeyPubAndErr()
		warning("SSH key for cloud VMs "+textbound.DisplayPath(vm.KeyPath()), keyCheckErr(err, vm.KeyPath()))
	}
	var defaults backendDefaults
	if cfgPath, err := configPath(); err == nil {
		if cfg, _, err := loadSortieConfig(cfgPath); err == nil {
			defaults = cfg.backendForContext(cfg.CurrentContext)
		}
	}
	if f.backend != "provider" {
		f.provider = cmp.Or(f.provider, foldBackendName(textbound.TrimEnvToken(os.Getenv("SORTIE_PROVIDER"))), defaults.Provider)
		_, err := backend.New("provider", f.options())
		if err == nil {
			bin := backend.ProviderBinary(f.provider)
			if err = onPath(bin); err != nil {
				err = fmt.Errorf("%s: %w", bin, err)
			}
		}
		warning("external provider on PATH", err)
	}
	if f.backend != "runpod" {
		if !backend.HasRunPodAPIKey() {
			warning("RunPod API key", errNoRunPodKey)
		} else {
			pctx, cancel := context.WithTimeout(ctx, probeTimeout)
			bal, mode, err := runPodAccountBalance(pctx)
			cancel()
			if err != nil {
				warning("RunPod API key", err)
			} else {
				label := fmt.Sprintf("RunPod API key ($%.2f", bal)
				if mode != "" {
					label += " " + mode
				}
				label += ")"
				checks = append(checks, check{name: label})
			}
		}
	}
	if f.backend != "ssh" {
		f.host = cmp.Or(f.host, textbound.TrimEnvToken(os.Getenv("SORTIE_HOST")), defaults.Host)
		ssh, err := backend.New("ssh", f.options())
		if err != nil {
			warning("SSH server", err)
		} else {
			for _, c := range a.probeServer(ctx, ssh, true) {
				warning(c.name, c.err)
			}
		}
	}
	warning("SSH known hosts ~/.ssh/known_hosts", homeFile(".ssh/known_hosts"))
	warning("tailcat rendezvous", errors.New("boot and tailcat, the default channels, need the Tailscale relays; reachability from this machine and the VM is unverified"))
	warning("ntfy rendezvous", errors.New("--rendezvous=ntfy depends on ntfy.sh, which limits and bans busy IP addresses; reachability and VM publishing are unverified"))
	if f.profile != "" {
		if f.backend != "grok" {
			_, repoErr = gitrepo.CheckCtx(ctx)
		}
		_, tokenErr = github.TokenCtx(ctx)
	}
	warning("gitref rendezvous, GitHub repo", repoErr)
	warning("gitref rendezvous, GitHub token", tokenCheckErr(tokenErr))
	warning("gitref rendezvous", errors.New("requires a private GitHub repo and VM push access; both are unverified"))
	warning("boot rendezvous", errors.New("the default on Grok changes the repository's Grok environment; the snapshot build and VM boot step are unverified"))
	warning("tailnet rendezvous, this machine", doctorTailnet(ctx))
	warning("tailnet rendezvous, VM", errors.New("requires a Grok TS_AUTHKEY provider secret and access to the VM; both are unverified"))
	for _, profile := range []string{remote.ProfileK0s, remote.ProfileGHRunner} {
		env := profileEnvs[profile]
		values := make(map[string]string, len(env.required))
		for _, key := range env.required {
			values[key] = os.Getenv(key)
		}
		if len(env.required) > 0 {
			warning(profile+" worker environment", checkProfileEnv(profile, values))
		}
	}
	if f.host == "" {
		warning("worker host prerequisites", errors.New("pass --host to check Linux x86_64, tools and noninteractive sudo on an SSH worker"))
	}
	if strings.ToLower(strings.TrimSpace(os.Getenv("SORTIE_NOMAD_MODE"))) != "external" {
		_, err := nomadIP("")
		if err == nil && ((runtime.GOOS != "linux" && runtime.GOOS != "darwin") || (runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64")) {
			err = errors.New("managed Nomad requires Linux or macOS on amd64 or arm64")
		}
		warning("managed Nomad bind address", err)
		_, err = nomadIdle()
		warning("managed Nomad idle timeout", err)
	} else {
		warning("external Nomad worker configuration", checkEnvKey("NOMAD_SERVERS"))
	}
	warning("kubectl on PATH (optional)", onPath("kubectl"))
	warning("nomad on PATH (optional)", onPath("nomad"))
	warning("paseo on PATH (optional)", onPath("paseo"))
	if vm.MuxSocketErr(os.Getenv("SORTIE_MUX")) == nil {
		if raw := strings.Trim(os.Getenv("SORTIE_MUX"), " \t\r\n"); raw == "off" || raw == "0" {
			warning("optional SSH connection mux (SORTIE_MUX)", errors.New("disabled via SORTIE_MUX"))
		} else if sock, merr := vm.MuxSocket(os.Getenv("XDG_RUNTIME_DIR"), a.Store.Dir); merr == nil && sock != "" {
			mctx, mcancel := context.WithTimeout(ctx, 2*time.Second)
			conns, serr := vm.MuxStatus(mctx, sock)
			mcancel()
			switch {
			case serr == nil:
				checks = append(checks, check{name: fmt.Sprintf("optional SSH connection mux %s (%d pooled)", textbound.DisplayPath(sock), len(conns))})
			case errors.Is(serr, vm.ErrMuxNotRunning):
				warning("optional SSH connection mux "+textbound.DisplayPath(sock), errors.New("stopped; start with sortie mux start"))
			default:
				warning("optional SSH connection mux", serr)
			}
		}
	}
	if !agentEnabled() {
		warning("optional guest helper (SORTIE_AGENT)", errors.New("disabled by default; set SORTIE_AGENT=1 or an absolute binary path to opt in"))
	}
	return checks
}

func doctorTailnet(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var status struct {
		BackendState   string
		CurrentTailnet *struct{ MagicDNSEnabled bool }
	}
	var output strings.Builder
	cmd := execctx.Command(ctx, "tailscale", "status", "--json", "--peers=false")
	bounded := textbound.NewBoundedWriter(&output, 1<<20)
	cmd.Stdout = bounded
	if err := cmd.Run(); errors.Is(err, exec.ErrNotFound) {
		return errors.New("tailscale is not on PATH")
	} else if err != nil {
		return fmt.Errorf("read local tailscale status: %w", err)
	}
	if bounded.Err() != nil || json.Unmarshal([]byte(output.String()), &status) != nil {
		return errors.New("invalid local tailscale status")
	}
	if status.BackendState != "Running" || status.CurrentTailnet == nil || !status.CurrentTailnet.MagicDNSEnabled {
		return errors.New("connect Tailscale and enable MagicDNS on the tailnet")
	}
	return nil
}

// sha256Tool accepts GNU sha256sum (coreutils) or BSD shasum -a 256: the remote
// probe checks the capability, not the command name. Passing does not make a
// macOS/arm64 server runnable: setup.sh refuses hosts other than Linux x86_64
// (gauntlet/microagent are linux_amd64).
const sha256Tool = `(command -v sha256sum >/dev/null || command -v shasum >/dev/null) || printf 'sha256sum/shasum '`

// probeServer connects to an ssh host under probeTimeout and checks remote tool
// prerequisites (bash, git, tmux, curl, SHA-256 tool; jq/xz for Zig projects).
func (a *App) probeServer(ctx context.Context, b backend.Backend, workers bool) []check {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	s := &session.Session{ID: "doctor"}
	if err := b.Provision(ctx, s, backend.Env{}); err != nil {
		return []check{{name: "server", err: err}}
	}
	c := check{name: "server " + s.Addr + " reachable, with bash, git, tmux, curl and a SHA-256 tool (sha256sum or shasum)"}
	v, err := vm.Probe(ctx, connOf(s)) // one attempt: doctor reports reachability, no retry backoff
	if err != nil {
		c.err = err
		return []check{c}
	}
	defer v.Close()
	c.err = doctorRemotePrerequisites(ctx, v, `for t in bash git tmux curl; do command -v "$t" >/dev/null || printf '%s ' "$t"; done; `+sha256Tool)
	if !workers {
		return []check{c}
	}
	const workerProbe = `[ "$(uname -sm)" = "Linux x86_64" ] || printf 'Linux-x86_64 '; for t in sha256sum flock tar; do command -v "$t" >/dev/null || printf '%s ' "$t"; done; [ "$(id -u)" = 0 ] || sudo -n true 2>/dev/null || printf 'root-or-passwordless-sudo '`
	return []check{c, {name: "SSH worker prerequisites (k0s, Nomad, Paseo)", err: doctorRemotePrerequisites(ctx, v, workerProbe), warn: true}}
}

func doctorRemotePrerequisites(ctx context.Context, v *vm.VM, probe string) error {
	missing, err := v.OutputCtx(ctx, probe)
	if err != nil {
		return err
	}
	if missing != "" {
		return errors.New("missing: " + strings.TrimSpace(missing))
	}
	return nil
}

// tokenCheckErr drops what the name of a token check already says.
func tokenCheckErr(err error) error { return dropFromErr(err, "no GitHub token: ") }

// keyCheckErr drops what the name of a key check already says.
func keyCheckErr(err error, path string) error {
	return dropFromErr(err, "no usable SSH key file for a cloud VM: ", textbound.DisplayPath(path)+": ")
}

func dropFromErr(err error, said ...string) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	for _, s := range said {
		msg = strings.Replace(msg, s, "", 1)
	}
	return errors.New(msg)
}

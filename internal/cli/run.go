package cli

import (
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/term"

	"github.com/maci0/sortie/internal/backend"
	"github.com/maci0/sortie/internal/github"
	"github.com/maci0/sortie/internal/gitrepo"
	"github.com/maci0/sortie/internal/ntfy"
	"github.com/maci0/sortie/internal/remote"
	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/textbound"
	"github.com/maci0/sortie/internal/vm"
)

// rollbackTimeout bounds the cleanup after a failed or interrupted launch or a transfer.
// A var so tests can shrink it.
var rollbackTimeout = 2 * time.Minute

// launchLimit bounds preflight and, separately, everything start does, setup scripts and
// clones included. Shell needs no workload setup. Other profiles can spend 30 minutes on
// address discovery alone, then upload inputs and install dependencies.
func (f runFlags) launchLimit() time.Duration {
	if f.profile == remote.ProfileShell {
		return 15 * time.Minute
	}
	return time.Hour
}

// launch is everything a run needs that can be checked before any machine starts.
type launch struct {
	reservedIDs       map[string]bool
	nomadIP           string
	flags             runFlags
	info              gitrepo.Info
	base              string
	backend           backend.Backend
	pubKey            []byte
	microagentConfig  string
	gitName, gitEmail string
	gh                *github.Client
	gauntlet, micro   string // verified local binaries
	gauntletSum, mSum string
	gauntletTag, mTag string
	profileScript     []byte // script profiles: the script launch.sh runs
	envFile           []byte // the validated --env-file, nil when none
	unreached         bool   // no SSH connection succeeded, so the machine holds nothing to wipe
}

func (a *App) run(ctx context.Context, args []string) error {
	defer outliveReader()()
	f, err := parseRunFlags(args)
	if err != nil {
		return err
	}
	if f.help {
		a.cmdHelp("run")
		return nil
	}
	// Validate the backend name (one map lookup) before the terminal check, so a
	// SORTIE_BACKEND/--backend typo is not reported as "attaching needs a terminal",
	// and before the state gate: an unknown backend is a usage error (exit 2), not a
	// state error.
	if _, err := backend.New(f.backend, f.options()); err != nil {
		if !session.KnownBackend(f.backend) {
			return usageErrf("%s%s", err.Error(), didYouMean(f.backend, backend.Names()))
		}
		return usageErrf("%s", err.Error())
	}
	// start saves a session, so run gets dispatch's relative XDG_STATE_HOME gate
	// here, after the usage checks, so usage errors (exit 2) and --help win as for
	// the store commands.
	if a.storeFromEnv {
		if err := session.StateDirErr(); err != nil {
			return err
		}
	}
	if err := checkDownloads(f.downloads); err != nil {
		return err
	}
	if f.dry || f.replicas > 1 {
		return a.replicate(ctx, f)
	}
	return a.runOne(ctx, f)
}

func (f runFlags) managed() bool {
	return len(f.downloads) > 0 || f.timeout > 0 || f.autoRemove || f.ttl > 0 || len(f.publish) > 0
}

func (a *App) runOne(ctx context.Context, f runFlags) error {
	managed := f.managed()
	if f.ttl > 0 {
		f.autoRemove = true
	}

	if managed {
		f.keep = true
	}
	for _, t := range f.uploads {
		if _, err := copyRemotePath(t.remote); err != nil {
			return fmt.Errorf("upload: %w", err)
		}
		if err := pack(ctx, nil, t.local, true); err != nil {
			return uploadErr(t, err)
		}
	}
	if !managed && !f.detach && a.realOut && (!term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stdout.Fd()))) {
		if f.profile == remote.ProfileShell {
			return withKind(kindTTYRequired, errors.New("opening a shell needs a terminal; start with --detach and connect with sortie ssh ID"))
		}
		return withKind(kindTTYRequired, errors.New("attaching needs a terminal; start detached with --detach and follow with 'sortie wait' or 'sortie logs'"))
	}
	deadline := time.Now().Add(f.launchLimit())
	l, err := a.prepare(ctx, f)
	if err != nil {
		return err
	}
	launchCtx := ctx
	if f.ttl > 0 {
		var cancel context.CancelFunc
		launchCtx, cancel = context.WithTimeout(ctx, f.ttl)
		defer cancel()
	}
	// Keep the startup deadline out of the workload and its supervisor plan.
	startup, stopStartup := context.WithDeadline(launchCtx, deadline)
	s, err := a.start(startup, l)
	stopStartup()
	if err != nil {
		return err
	}
	a.record(s, "started", nil)
	ref := cmp.Or(s.Name, s.ID)
	switch {
	case !s.Runs():
		a.step("machine ready in session %s (connect: sortie ssh %s, remove: sortie rm %[2]s)", s.ID, ref)
	case f.detach:
		a.step("%s running in session %s (log: sortie logs %s, attach: sortie attach %[3]s, remove: sortie rm %[3]s)", s.ProfileName(), s.ID, ref)
	default:
		a.step("%s running in session %s (detach: Ctrl-b d, reattach: sortie attach %s, remove: sortie rm %[3]s)", s.ProfileName(), s.ID, ref)
	}
	if f.detach && (managed || f.supervise) {
		if err := a.schedule(launchCtx, s, f); err != nil {
			return fmt.Errorf("session %s launched but monitor failed: %w", s.ID, err)
		}
		a.registerGuestSupervision(launchCtx, s, f)
	} else if managed {
		if f.ttl > 0 {
			deadline, _ := launchCtx.Deadline()
			f.ttl = max(time.Nanosecond, time.Until(deadline.Round(0))) // the wall clock counts sleep
		}
		return a.finishRun(ctx, s, f)
	}
	if f.detach {
		if a.json {
			return a.emit(struct {
				ID      string `json:"id"`
				Backend string `json:"backend"`
				Profile string `json:"profile"`
			}{s.ID, s.Backend, s.ProfileName()})
		}
		_, err := fmt.Fprintln(a.Out, s.ID) // for ID=$(sortie run -d ...), like docker run -d
		return err
	}
	return a.attach(ctx, s)
}

// prepare checks every local precondition and downloads the releases before a machine is started, so a
// mistake costs nothing.
func (a *App) prepare(ctx context.Context, f runFlags) (prepared *launch, err error) {
	if f.gauntletAgent == "agy" && (a.json || !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stdout.Fd()))) {
		return nil, withKind(kindTTYRequired, errors.New("agy login requires an interactive terminal and text output, even with --detach"))
	}
	ctx, cancel := context.WithTimeout(ctx, f.launchLimit())
	defer cancel()
	defer func() {
		if ctx.Err() == context.DeadlineExceeded {
			prepared = nil
			err = fmt.Errorf("launch timed out during preflight: %w", ctx.Err())
		}
	}()
	l := &launch{flags: f}
	if err := l.checkLocal(ctx); err != nil {
		return nil, err
	}
	if f.rendezvous == backend.RendezvousGitRef {
		token, err := github.TokenCtx(ctx)
		if err != nil {
			return nil, err
		}
		l.gh = github.New(token).WithNow(a.Now).WithSleep(a.Sleep)
		// The address carries a pre-shared key, and public refs are world-readable.
		if private, err := l.gh.RepoPrivate(ctx, l.info.Repo); err != nil {
			return nil, fmt.Errorf("--rendezvous=gitref: read %s: %w", l.info.Repo, err)
		} else if !private {
			return nil, fmt.Errorf("--rendezvous=gitref needs a private repo; %s is public", l.info.Repo)
		}
	}
	if f.profile != "" {
		return l, nil
	}
	if l.gh == nil {
		token, err := github.TokenCtx(ctx)
		if err != nil {
			return nil, err
		}
		l.gh = github.New(token).WithNow(a.Now).WithSleep(a.Sleep)
	}
	cache, err := cacheDir()
	if err != nil {
		return nil, err
	}
	if f.gauntletAgent == "agy" {
		a.step("fetching gauntlet release")
	} else {
		a.step("fetching gauntlet and microagent releases")
	}
	// Independent downloads run concurrently.
	var wg sync.WaitGroup
	var gErr, mErr error
	wg.Go(func() {
		l.gauntlet, l.gauntletTag, l.gauntletSum, gErr = l.gh.FetchVersion(ctx, github.Gauntlet, cache, f.versions["gauntlet"])
	})
	if f.gauntletAgent != "agy" {
		wg.Go(func() {
			l.micro, l.mTag, l.mSum, mErr = l.gh.FetchVersion(ctx, github.Microagent, cache, f.versions["microagent"])
		})
	}
	wg.Wait()
	if err := errors.Join(gErr, mErr); err != nil {
		return nil, err
	}
	return l, nil
}

// sessionFiles are the names a Gauntlet run uses in the session directory, where most backends also put
// the checkout. setup.sh refuses the same names.
var sessionFiles = []string{
	"bin", "vars", "env", "setup.sh", "run.sh", "toolchains.sh", "known_hosts", "deploy_key",
	"microagent.toml", "run.log", "running", "exit-code",
}

// checkLocal applies the launch checks that need neither the network nor a write. run --dry-run
// applies them too.
func (l *launch) checkLocal(ctx context.Context) (err error) {
	f := l.flags
	if err := checkExperimentalBackend(f.backend); err != nil {
		return err
	}
	if l.backend, err = backend.New(f.backend, f.options()); err != nil {
		return err
	}
	gitRef := f.rendezvous == backend.RendezvousGitRef
	if gitRef && !l.backend.Cloud() {
		return usageErrf("--rendezvous=gitref requires a cloud backend")
	}
	if f.profile == "" || f.backend == "grok" {
		if l.info, err = gitrepo.CheckCtx(ctx); err != nil {
			return err
		}
		if name := path.Base(l.info.Repo); f.profile == "" && strings.Contains(l.backend.Workdir(), "{repo}") && slices.Contains(sessionFiles, name) {
			return fmt.Errorf("cannot check out a repository named %s on %s: sortie uses that name in the session directory", name, f.backend)
		}
	} else if gitRef {
		if l.info.Repo, err = gitRefRepo(ctx); err != nil {
			return err
		}
	}
	switch {
	case f.profile == "":
		if l.base, err = gitrepo.GitCtx(ctx, "-C", l.info.Top, "rev-parse", "HEAD"); err != nil {
			return err
		}
	case f.backend == "agy":
		if l.info.Top, err = os.Getwd(); err != nil {
			return err
		}
	}
	if err := vm.KeyPathErr(); err != nil {
		return err
	}
	if !l.backend.Cloud() {
		if err := vm.AgentSockErr(); err != nil {
			return err
		}
	}
	if l.backend.Cloud() {
		// The VM authorizes only this key's public half. Derive it from the
		// private key (vm.FileKeyPubAndErr), not the sibling .pub: a mismatched .pub
		// would provision a VM no dial can authenticate to, failing only after agent
		// launch and VM boot. ValidatePubKey gates the line for prompt embedding.
		if l.pubKey, err = authorizedPubKey(vm.FileKeyPubAndErr); err != nil {
			return err
		}
	} else if f.backend == "provider" || f.backend == "runpod" {
		if l.pubKey, err = authorizedPubKey(func() (string, error) { return vm.UsablePubKey(ctx) }); err != nil {
			return err
		}
	} else if err := vm.HasUsableKey(ctx); err != nil {
		// The ssh backend offers the key file plus ssh-agent keys: require at least one before
		// downloads and machine work, not at the first dial.
		return err
	}
	if f.profile != "" {
		return l.readProfile()
	}
	if err := l.readEnvFile(); err != nil {
		return err
	}
	if f.gauntletAgent != "agy" {
		if l.microagentConfig, err = microagentConfig(); err != nil {
			return err
		}
		if err := checkMicroagentConfig(l.microagentConfig); err != nil {
			return err
		}
	}
	// One git process reads both identity values; missing keys are named
	// individually below. -z frames entries as key\nvalue\0: without it a value
	// containing a newline (legal, e.g. user.name "a\nb") is cut at the line
	// break, and the machine commits under a different identity than the local
	// repo resolves.
	cfg, cerr := gitrepo.GitCtx(ctx, "-C", l.info.Top, "config", "--get-regexp", "-z", `^user\.(name|email)$`)
	if cerr != nil && !gitConfigNoMatch(cerr) {
		return fmt.Errorf("read git identity: %w", cerr)
	}
	l.gitName, l.gitEmail = parseGitIdentity(cfg)
	if l.gitName == "" {
		return errors.New("git user.name is not set; commits on the machine need it")
	}
	if l.gitEmail == "" {
		return errors.New("git user.email is not set; commits on the machine need it")
	}
	return nil
}

// authorizedPubKey returns pub's public half, checked by ValidatePubKey, for the machine to
// authorize.
func authorizedPubKey(pub func() (string, error)) ([]byte, error) {
	key, err := pub()
	if err != nil {
		return nil, err
	}
	if _, err := backend.ValidatePubKey(key, vm.KeyPath()); err != nil {
		return nil, err
	}
	return []byte(key), nil
}

// gitConfigNoMatch reports whether err is git's exit-1 "no entries matched" from a
// --get-regexp config read (both keys unset): an absence, not a read failure.
// Anything else (ctx done, git missing, bad config) is a failure the caller must see.
func gitConfigNoMatch(err error) bool {
	var ee *exec.ExitError
	return errors.As(err, &ee) && ee.ExitCode() == 1
}

// parseGitIdentity parses `git config --get-regexp -z` output (key\nvalue\0 per
// entry; git lists system, global, local, so the last match wins). A valueless key
// (no newline) or malformed fragment is skipped, leaving earlier values; a missing
// key returns "" for the caller to report.
func parseGitIdentity(cfg string) (name, email string) {
	for entry := range strings.SplitSeq(cfg, "\x00") {
		key, val, ok := strings.Cut(entry, "\n")
		if !ok {
			continue
		}
		switch key {
		case "user.name":
			name = val
		case "user.email":
			email = val
		}
	}
	return name, email
}

// microagentConfig returns the config path (ASCII-trimmed like SORTIE_SSH_KEY)
// and any missing-home error (uses a nonexistent anchor when HOME is unset).
func microagentConfig() (string, error) {
	if p := strings.Trim(os.Getenv("MICROAGENT_CONFIG"), " \t\r\n"); p != "" {
		return p, nil
	}
	home, err := textbound.HomeDir()
	if err != nil {
		return filepath.Join(os.TempDir(), "sortie-no-home", ".microagent", "config.toml"),
			fmt.Errorf("no home directory for the default microagent config (set HOME or MICROAGENT_CONFIG to an absolute path)")
	}
	return filepath.Join(home, ".microagent", "config.toml"), nil
}

// checkMicroagentConfig requires an absolute, readable, non-symlink regular
// file before provisioning (shared with doctor).
func checkMicroagentConfig(p string) error {
	if !filepath.IsAbs(p) {
		return fmt.Errorf("microagent config at %s is relative (set an absolute path in MICROAGENT_CONFIG or unset it)", textbound.DisplayPath(p))
	}
	f, err := textbound.OpenNoFollowRegular(p)
	if err != nil {
		return fmt.Errorf("microagent config at %s: %w (run microagent setup, or set MICROAGENT_CONFIG)", textbound.DisplayPath(p), textbound.RedactFSErr(err))
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("microagent config at %s: %w (make it readable, or set MICROAGENT_CONFIG)", textbound.DisplayPath(p), textbound.RedactFSErr(err))
	}
	return nil
}

// start creates the session and brings the run up. On any failure, or Ctrl-C, it undoes what it did:
// releases the machine, deletes the deploy key and forgets the session.
func (a *App) start(ctx context.Context, l *launch) (s *session.Session, err error) {
	ctx, cancel := context.WithTimeout(ctx, l.flags.launchLimit())
	defer cancel()
	// Created is persisted and compared with time.Since: store the UTC instant (no monotonic
	// reading, no host zone) so it is identical under any TZ.
	now := a.now().UTC().Round(0)
	// NewID has second resolution: a collision is a same-second (or clock-stepped-back) run, and
	// one second per try could spin through a repeated DST hour, hence the bound. SaveNew links
	// atomically, so an ID a concurrent process wins is retried, not clobbered.
	var op *operationJournal
	for range 3600 {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("session creation: %w", err)
		}
		id := session.NewID(now)
		if l.reservedIDs[id] {
			now = now.Add(time.Second)
			continue
		}
		s = &session.Session{
			NomadIP: l.nomadIP, Name: l.flags.name, Labels: l.flags.labels, ID: id, Backend: l.flags.backend, Provider: l.flags.provider, Repo: l.info.Repo, Dir: l.info.Top, Branch: l.info.Branch,
			Base: l.base, Args: l.flags.gauntlet, Keep: l.flags.keep, NoHold: l.flags.noHold, Profile: l.flags.profile, ScriptName: l.flags.profileName, Image: l.flags.image, Created: now, Rendezvous: recordedRendezvous(l.flags.rendezvous, l.flags.backend, l.backend.Cloud()),
			SortieVersion: a.Version, GauntletVersion: l.gauntletTag, MicroagentVersion: l.mTag,
			CachePaths: l.flags.caches,
		}
		if s.Gauntlet() {
			s.Workdir = backend.Workdir(l.backend, s)
		}
		op, err = a.claimProvision(s)
		if err == nil {
			break
		}
		if !errors.Is(err, session.ErrExists) {
			return nil, err
		}
		now = now.Add(time.Second)
		s = nil
	}
	if s == nil {
		return nil, errors.New("no free session id after 3600 attempts (clock stuck?)")
	}
	defer op.unlock()
	defer a.finishProvision(op, s, l, &err)
	phase := "session preparation"
	defer func() {
		if ctx.Err() == context.DeadlineExceeded {
			if !errors.Is(err, context.DeadlineExceeded) {
				err = errors.Join(context.DeadlineExceeded, err)
			}
			err = fmt.Errorf("session %s launch timed out during %s: %w", s.ID, phase, err)
		}
	}()
	if err := a.reserveBudget(ctx, s); err != nil {
		return s, err
	}
	a.record(s, "provisioning", nil)
	if l.nomadIP != "" {
		if err := a.ensureNomad(ctx, l.nomadIP); err != nil {
			return s, err
		}
	}

	if len(l.envFile) > 0 {
		vals, err := parseEnvFile(l.envFile)
		if err != nil {
			return s, err
		}
		if vals["OTEL_EXPORTER_OTLP_ENDPOINT"] != "" {
			attrs := vals["OTEL_RESOURCE_ATTRIBUTES"]
			if attrs != "" {
				attrs += ","
			}
			l.envFile = append(l.envFile, "\nOTEL_RESOURCE_ATTRIBUTES="+attrs+"sortie.session.id="+s.ID+",sortie.backend="+s.Backend+",sortie.profile="+s.ProfileName()+"\n"...)
		}
	}
	var keyPEM []byte
	machine := "starting a machine on " + s.Backend
	if s.Backend == "ssh" { // the server is already up
		machine = "using the server over ssh"
	}
	if !s.Gauntlet() {
		a.step("%s for profile %s (session %s)", machine, s.ProfileName(), s.ID)
	} else {
		var keyPub string
		keyPEM, keyPub, err = newDeployKey(s.ID)
		if err != nil {
			return s, err
		}
		kid, kerr := l.gh.AddDeployKey(ctx, s.Repo, "sortie "+s.ID, keyPub)
		if kerr != nil {
			// The POST may have created the key while its reply (or
			// AddDeployKey's own reconcile list) failed; without its id the
			// session would leak a write key no rm/rollback can delete. One list
			// by title+pubkey adopts it; only a key never created degrades to
			// keyless.
			if found, ferr := l.gh.FindDeployKey(ctx, s.Repo, "sortie "+s.ID, keyPub); ferr == nil && found != 0 {
				kid, kerr = found, nil
			}
		}
		if kerr != nil {
			a.writeErrLocked(fmt.Sprintf("warning: no deploy key (%s); the machine clones and pushes with whatever GitHub access it has (on Grok: a token that expires an hour after boot, renewed by sortie git-login)\n", launchError(kerr, s, l)))
			keyPEM = nil
		} else {
			s.DeployKeyID = kid
			if err := a.Store.Save(s); err != nil {
				return s, err
			}
		}

		a.step("%s for %s@%s (session %s)", machine, s.Repo, s.Branch, s.ID)
	}
	if err := ctx.Err(); err != nil {
		return s, err
	}
	if err := op.mark(s, opRequested); err != nil {
		return s, err
	}
	v, err := a.bringUp(ctx, op, s, l, &phase)
	if err != nil {
		return s, err
	}
	defer v.Close()
	stopClose := context.AfterFunc(ctx, v.Close)
	defer stopClose()
	if s.NoHold && canWake(s) {
		defer a.resumeWhile(ctx, s)()
	}
	if l.flags.relay != "" {
		phase = "joining the relay"
		address, err := a.joinRelay(ctx, v, s, l.flags.relay)
		if err != nil {
			return s, fmt.Errorf("join the relay: %w", err)
		}
		a.step("joined the relay as %s", address)
		l.addRelayAddress(address)
	}
	phase = "machine setup"
	if err := a.setupEnvironment(ctx, v, l.flags); err != nil {
		return s, err
	}
	if l.flags.check != nil {
		defer func() {
			if err == nil {
				phase = "health check"
				err = l.flags.check.wait(ctx, v, connOf(s), l.flags.workdir)
			}
		}()
	}
	if !s.Runs() {
		return s, ctx.Err()
	}
	if !s.Gauntlet() {
		phase = "profile startup"
		if err := a.launchProfile(ctx, v, s, l); err != nil {
			return s, launchLog(v, s, err)
		}
		if s.Profile == remote.ProfileNomad {
			phase = "Nomad worker registration"
			a.step("waiting for the Nomad worker to register")
			if err := a.waitNomadWorker(ctx, v, s); err != nil {
				return s, launchLog(v, s, err)
			}
		}
		return s, ctx.Err()
	}
	if err := a.install(ctx, v, s, l, keyPEM); err != nil {
		return s, err
	}
	if l.flags.gauntletAgent == "agy" {
		phase = "Antigravity worker login"
		if err := a.loginAgy(ctx, v, s); err != nil {
			return s, err
		}
		phase = "machine setup"
	}
	a.step("preparing the checkout at %s", s.Workdir)
	if err := runLaunchCommand(ctx, v, "bash "+remote.Path(sessionDirPath(s)+"/setup.sh"), nil); err != nil {
		return s, fmt.Errorf("setup on the machine failed: %w", err)
	}
	return s, ctx.Err()
}

const (
	// launchAgents is how many cloud agents one launch asks before a refusal ends it.
	launchAgents = 3
	// holdWait bounds the wait for the agent's decision. Agents took 38 to 55 s from the launch.
	holdWait = 3 * time.Minute
	holdPoll = 2 * time.Second
)

// bringUp returns a machine that nothing of the user's has run on. Agents given the same prompt differ in
// whether they accept it, so a refusal releases that agent and asks a new one. An agent that refused is not
// asked again.
func (a *App) bringUp(ctx context.Context, op *operationJournal, s *session.Session, l *launch, phase *string) (*vm.VM, error) {
	started := time.Now()
	for agents := 1; ; agents++ {
		v, err := a.connect(ctx, op, s, l, phase)
		// An agent can carry out --message and still refuse the wait, so a second one could repeat it.
		if !errors.Is(err, backend.ErrSetupDeclined) || agents == launchAgents || l.flags.message != "" || time.Since(started) > backend.DeclineWindow {
			return v, err
		}
		a.writeErrLocked(fmt.Sprintf("warning: %s\n", launchError(err, s, l)))
		if rerr := a.releaseDeclined(ctx, op, s, l); rerr != nil {
			return nil, errors.Join(err, rerr)
		}
		a.step("asking a new agent (%d of %d)", agents+1, launchAgents)
	}
}

// connect provisions a machine, connects to it and uploads the inputs. If work follows, it then waits for a
// cloud agent to hold the machine. The caller closes the connection, and an error leaves none open.
func (a *App) connect(ctx context.Context, op *operationJournal, s *session.Session, l *launch, phase *string) (_ *vm.VM, err error) {
	*phase = "machine provisioning"
	perr := l.backend.Provision(ctx, s, backend.Env{
		PubKey: string(l.pubKey), Rendezvous: a.rendezvous(s, l.gh), Log: a.errWriter(), Persist: a.Store.Save,
		TopicReader: a.TopicReader, Now: a.Now, TTL: l.flags.ttl, Message: l.flags.message, NoHold: l.flags.noHold, PrepareGrok: func() bool { return a.soleLaunch(s) },
	})
	if err := a.Store.Save(s); err != nil { // records the agent even when Provision failed, for cleanup
		return nil, errors.Join(perr, err)
	}
	if perr != nil {
		if s.Agent != "" && s.Addr == "" && l.backend.Cloud() {
			*phase = "SSH address discovery"
		}
		return nil, perr
	}
	if s.CostPerHour > 0 || s.GPU != "" {
		if berr := a.updateBudgetCost(ctx, s); berr != nil {
			a.writeErrLocked(fmt.Sprintf("warning: could not record cost rate in budget for session %s: %s\n", s.ID, textbound.SingleLine(textbound.RedactHome(berr.Error()))))
		}
	}
	if err := op.mark(s, opSetup); err != nil {
		return nil, err
	}

	if !s.Gauntlet() {
		a.step("connecting to the machine")
	} else if l.flags.gauntletAgent == "agy" {
		a.step("connecting and installing gauntlet %s and agy", l.gauntletTag)
	} else {
		a.step("connecting and installing gauntlet %s, microagent %s", l.gauntletTag, l.mTag)
	}
	*phase = "SSH connection"
	l.unreached = true
	if s.Backend == "ssh" && l.flags.connectAttempts == 0 {
		if err := checkHostname(ctx, s.Addr); err != nil {
			return nil, err
		}
	}
	v, err := vm.DialAttempts(ctx, connOf(s), l.flags.connectAttempts)
	if err != nil {
		return nil, err
	}
	l.unreached = false
	stopClose := context.AfterFunc(ctx, v.Close)
	defer func() {
		stopClose()
		if err != nil {
			v.Close()
		}
	}()
	if s.Backend == "provider" {
		*phase = "cloud-init"
		if err := a.waitCloudInit(ctx, v, cloudInitStatus); err != nil {
			return nil, err
		}
	}
	*phase = "machine setup"
	if l.backend.Cloud() { // tells the agent someone connected, so it holds the VM past orphanAfter
		// Synced: a VM crash before the flush would roll the marker back, the
		// agent would end its turn orphanAfter past boot mid-install, and the
		// session would point at a recycled VM.
		if err := v.RunCtx(ctx, cloudMarkerCmd(backend.ConnectedFile), nil, nil, nil); err != nil {
			return nil, err
		}
	}
	a.record(s, "setup", nil)
	for _, t := range l.flags.uploads {
		if err := copyPath(ctx, v, t, false, true); err != nil {
			return nil, fmt.Errorf("stage input: %w", err)
		}
	}
	if !s.NoHold && (s.Runs() || len(l.flags.setup) > 0) {
		*phase = "wait for the agent to hold the machine"
		if err := a.awaitHold(ctx, v, s, l); err != nil {
			return nil, err
		}
	}
	return v, nil
}

// awaitHold waits until the agent runs the command that keeps its machine up: SSH can start before the agent
// decides. An agent still undecided after holdWait does not stop the launch.
func (a *App) awaitHold(ctx context.Context, v *vm.VM, s *session.Session, l *launch) error {
	b, ok := l.backend.(interface {
		HoldDeclined(context.Context, *session.Session) error
	})
	if !ok || l.flags.message != "" { // --message comes before the wait and can take long
		return nil
	}
	deadline := a.now().Add(holdWait)
	for first := true; ; first = false {
		out, err := v.OutputCtx(ctx, "if [ -e "+remote.Path(backend.HoldingFile)+" ] || [ -e "+remote.Path(backend.LegacyHoldingFile)+" ]; then echo holding; fi")
		if err != nil {
			return err
		}
		if strings.TrimSpace(out) == "holding" {
			return nil
		}
		if err := b.HoldDeclined(ctx, s); err != nil {
			return err
		}
		if !a.now().Before(deadline) {
			a.writeErrLocked(fmt.Sprintf("warning: agent %s has not started to hold the machine after %s; going on\n", s.Agent, holdWait))
			return nil
		}
		if first {
			a.step("waiting for the agent to hold the machine")
		}
		if err := a.sleep(ctx, holdPoll); err != nil {
			return err
		}
	}
}

// releaseDeclined gives an agent back and clears it from s, so the next one gets its own topic. After an
// error s still names what is left for rollback.
func (a *App) releaseDeclined(ctx context.Context, op *operationJournal, s *session.Session, l *launch) error {
	if err := l.backend.Release(ctx, s); err != nil {
		return fmt.Errorf("release declined agent %s: %w", s.Agent, err)
	}
	if s.Rendezvous == backend.RendezvousGitRef && s.Topic != "" {
		if err := l.gh.DeleteSortieRef(ctx, s.Repo, s.Topic); err != nil {
			return fmt.Errorf("delete GitRef in %s: %w", s.Repo, err)
		}
	}
	if err := op.mark(s, opRequested); err != nil {
		return err
	}
	s.Agent, s.Topic, s.Transport, s.Addr = "", "", "", ""
	return a.Store.Save(s)
}

// install uploads the session's files into its directory on the machine.
func (a *App) install(ctx context.Context, v *vm.VM, s *session.Session, l *launch, keyPEM []byte) error {
	d := sessionDirPath(s)
	vars := remote.Vars{
		ID: s.ID, Dir: d, Repo: s.Repo, Branch: s.Branch, Workdir: s.Workdir,
		GitName: l.gitName, GitEmail: l.gitEmail, HaveKey: keyPEM != nil, Keep: s.Keep,
		Cloud: l.backend.Cloud(), Release: backend.ReleaseFile, Args: s.Args, Agy: l.flags.gauntletAgent == "agy",
	}
	files := []upload{
		{d + "/vars", 0o600, vars.Render()},
		{d + "/setup.sh", 0o700, remote.Setup()},
		{d + "/run.sh", 0o700, remote.Run()},
		{d + "/toolchains.sh", 0o700, remote.Toolchains()},
		{d + "/known_hosts", 0o600, []byte(github.HostKey + "\n")},
	}
	if keyPEM != nil {
		files = append(files, upload{d + "/deploy_key", 0o600, keyPEM})
	}
	if l.envFile != nil {
		files = append(files, upload{d + "/env", 0o600, l.envFile})
	}
	uploadGauntlet := func() error { return v.UploadVerifiedCtx(ctx, l.gauntlet, d+"/bin/gauntlet", 0o755, l.gauntletSum) }
	if l.flags.gauntletAgent == "agy" {
		return uploadAll(ctx, v, files, uploadGauntlet)
	}
	// Open (not ReadFile) so the config streams within UploadCtx's byte budget, never
	// buffered whole.
	uploadCfg := func() error {
		// No-follow: the config carries secrets, so a symlinked
		// MICROAGENT_CONFIG must not substitute a planted file
		// (checkMicroagentConfig ran at prepare time).
		cf, err := textbound.OpenNoFollowRegular(l.microagentConfig)
		if err != nil {
			return err
		}
		defer cf.Close()
		return v.UploadCtx(ctx, d+"/microagent.toml", 0o600, cf)
	}
	return uploadAll(ctx, v, files,
		uploadGauntlet,
		func() error { return v.UploadVerifiedCtx(ctx, l.micro, d+"/bin/microagent", 0o755, l.mSum) },
		uploadCfg,
	)
}

// checkHostname fails at once for a name DNS does not know, usually a typo. Dialing it would retry
// for half a minute.
func checkHostname(ctx context.Context, addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil // dialing reports a malformed address
	}
	// RFC 6761 reserves .invalid even behind wildcard DNS proxies.
	name := strings.TrimSuffix(strings.ToLower(host), ".")
	missing := name == "invalid" || strings.HasSuffix(name, ".invalid")
	if !missing {
		_, err = net.DefaultResolver.LookupHost(ctx, host)
		dns, ok := errors.AsType[*net.DNSError](err)
		missing = ok && dns.IsNotFound
	}
	if missing {
		return fmt.Errorf("no such host %s: check --host (sortie does not read ~/.ssh/config)", host)
	}
	return nil
}

// outliveReader keeps sortie running, until the returned call, when the reader of its output is gone. A
// message would otherwise end it by SIGPIPE with a machine to release: Ctrl-C also ends tee in "2>&1 | tee".
func outliveReader() func() {
	broken := make(chan os.Signal, 1)
	signal.Notify(broken, syscall.SIGPIPE)
	return func() { signal.Stop(broken) }
}

// rollback undoes a failed launch on a fresh context, so it also runs after Ctrl-C.
func (a *App) rollback(op *operationJournal, s *session.Session, l *launch) error {
	a.step("launch failed; cleaning up session %s", s.ID)
	ctx, cancel := context.WithTimeout(context.Background(), rollbackTimeout)
	defer cancel()
	var errs []error
	// Closing the agy CLI leaves its VM running until the release file appears. The VM takes its files
	// and processes with it, so a failed stop must not keep it.
	cmd := removeSessionCmd(s, true)
	if s.Backend != "agy" {
		cmd = wipeCmd(s, false)
	}
	if s.Addr != "" && !l.unreached && (s.Backend == "agy" || !l.backend.Cloud() && s.Runs()) {
		// One attempt under its own limit: a silent machine must not use up the time to release it.
		wipe, stop := context.WithTimeout(ctx, rollbackTimeout/2)
		v, err := vm.Probe(wipe, connOf(s))
		if err != nil {
			errs = append(errs, fmt.Errorf("wipe session %s on the machine: dial: %w", s.ID, err))
		} else {
			if err := runLaunchCommand(wipe, v, cmd, nil); err != nil {
				errs = append(errs, fmt.Errorf("wipe session %s on the machine: %w", s.ID, err))
			}
			v.Close()
		}
		stop()
	}
	var release error
	if op.phase != opClaimed { // before the request no machine exists, and Release can fail without its backend's tools
		release = l.backend.Release(ctx, s)
	}
	// A provider or runpod release deletes the machine, wiped or not.
	released := release == nil && (len(errs) == 0 || s.Backend == "provider" || s.Backend == "runpod")
	if err := release; err != nil {
		errs = append(errs, fmt.Errorf("release %s resource %s: %w", s.Backend, s.Agent, err))
	} else if err := a.closeBudget(ctx, s); err != nil {
		errs = append(errs, err)
	}
	if s.DeployKeyID != 0 {
		if err := l.gh.DeleteDeployKey(ctx, s.Repo, s.DeployKeyID); err != nil {
			errs = append(errs, fmt.Errorf("delete deploy key %d in %s: %w", s.DeployKeyID, s.Repo, err))
		}
	}
	// Same sweep as rm: catches a key whose ID never reached the session file
	// (kill between POST and Save). Idempotent.
	if s.Gauntlet() {
		if _, err := l.gh.DeleteDeployKeysByTitle(ctx, s.Repo, "sortie "+s.ID); err != nil && !a.skipKeySweep(ctx, l.gh, s, err) {
			errs = append(errs, fmt.Errorf("sweep deploy keys in %s: %w", s.Repo, err))
		}
	}
	if s.Rendezvous == backend.RendezvousGitRef && s.Topic != "" {
		if err := l.gh.DeleteSortieRef(ctx, s.Repo, s.Topic); err != nil {
			errs = append(errs, fmt.Errorf("delete GitRef in %s: %w (use the topic in the saved session to delete the ref manually)", s.Repo, err))
		}
	}
	if len(errs) == 0 {
		if err := a.Store.Remove(s.ID); err != nil {
			errs = append(errs, fmt.Errorf("remove local session: %w", err))
		} else {
			return nil
		}
	} else if err := a.Store.Save(s); err != nil {
		errs = append(errs, fmt.Errorf("save cleanup state: %w", err))
	} else if released {
		// Otherwise the rm advised below would refuse, unable to inspect a machine that is gone.
		if err := op.mark(s, opReleased); err != nil {
			errs = append(errs, err)
		}
	}
	for i, err := range errs {
		errs[i] = launchError(err, s, l)
	}
	return fmt.Errorf("cleanup incomplete for session %s (retry with sortie rm %s): %w", s.ID, s.ID, errors.Join(errs...))
}

// stopRunCmd stops the run: a script profile first, then the tmux session and any container it started.
// launch.sh records the profile PID. Match its command line, or its parent's when the profile replaced
// itself with exec, before signalling a possibly stale PID.
// Nomad needs SIGTERM because it treats tmux's SIGHUP as a config reload.
func stopRunCmd(s *session.Session) string {
	target := tmuxTarget(s)
	d := qSessionDir(s)
	marker := strings.TrimPrefix(sessionDirPath(s), "~/")
	matches := "-e " + remote.Quote(marker+"/profile")
	kill := `kill -TERM "$pid" 2>/dev/null`
	next := "; "
	if s.Profile == remote.ProfileNomad && s.Image == "" {
		matches += " -e " + remote.Quote(marker+"/nomad-client.hcl")
		kill += ` || { ! grep -qF ` + matches + ` "/proc/$pid/cmdline" 2>/dev/null || sudo -n kill -TERM "$pid"; }`
		next = " && "
	}
	stop := fmt.Sprintf(`if [ ! -e %[1]s/exit-code ] && pid=$(cat %[1]s/profile.pid 2>/dev/null) && { grep -qF %[2]s "/proc/$pid/cmdline" 2>/dev/null || `+
		`{ parent=$(sed -n 's/^PPid:[[:space:]]*//p' "/proc/$pid/status" 2>/dev/null) && grep -qF %[3]s "/proc/$parent/cmdline" 2>/dev/null; }; }; then %[4]s; fi`,
		d, matches, remote.Quote(marker+"/launch.sh"), kill) + next +
		fmt.Sprintf("if tmux has-session -t %s 2>/dev/null; then tmux kill-session -t %s; fi", target, target)
	if s.Image == "" {
		return stop
	}
	filter := remote.Quote("name=^/sortie-" + s.ID + "$")
	// Killing the attached client does not guarantee the Docker daemon stopped
	// the container: confirm the named container is gone before wiping.
	return stop + " && { sortie_docker() { docker \"$@\"; }; " +
		"if ! docker info >/dev/null 2>&1; then sortie_docker() { sudo -n docker \"$@\"; }; fi; " +
		"containers=$(sortie_docker ps -aq --filter " + filter + ") && " +
		"if [ -n \"$containers\" ]; then sortie_docker stop \"$containers\" >/dev/null || " +
		"{ containers=$(sortie_docker ps -aq --filter " + filter + ") && [ -z \"$containers\" ]; }; fi; }"
}

// wipeCmd rolls back a launch, including any process started before the failure.
func wipeCmd(s *session.Session, cloud bool) string {
	return "{ " + stopRunCmd(s) + "; } && " + removeSessionCmd(s, cloud)
}

func cloudMarkerCmd(path string) string {
	return "touch " + remote.Path(path) + " && { sync " + remote.Path(path) + ` "$HOME" 2>/dev/null || sync; }`
}

func removeSessionCmd(s *session.Session, cloud bool) string {
	// A container or a profile using sudo may leave directories only root can empty.
	d := qSessionDir(s)
	cmd := "{ rm -rf " + d + " 2>/dev/null || sudo -n rm -rf " + d + "; }"
	if cloud || s.Backend == "provider" || s.Backend == "runpod" {
		// The machine goes away with its files, so a failed wipe must not keep it.
		cmd = "{ " + cmd + " || true; }"
	}
	if cloud {
		// Sync the release file so a VM crash after rm cannot strand the cloud slot
		// (rm -rf needs no sync).
		cmd += " && " + cloudMarkerCmd(backend.ReleaseFile)
	}
	return cmd
}

// newDeployKey makes a fresh ed25519 key pair, from crypto/rand, for one session's GitHub access.
func newDeployKey(id string) (privPEM []byte, pub string, err error) {
	pk, sk, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, "", err
	}
	block, err := ssh.MarshalPrivateKey(sk, "sortie "+id)
	if err != nil {
		return nil, "", err
	}
	sp, err := ssh.NewPublicKey(pk)
	if err != nil {
		return nil, "", err
	}
	return pem.EncodeToMemory(block), strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sp))), nil
}

// Only the sole pending launch refreshes the repo's shared toolchain install.
func (a *App) soleLaunch(s *session.Session) bool {
	all, err := a.Store.List()
	if err != nil {
		if a.Err != nil && !errors.Is(err, os.ErrNotExist) {
			a.writeErrLocked(fmt.Sprintf("warning: cannot list sessions to refresh the Grok install (%s)\n", textbound.SingleLine(textbound.RedactHome(err.Error()))))
		}
		return false
	}
	now := a.now()
	for _, o := range all {
		if o.ID == s.ID || o.Repo != s.Repo || o.Backend != s.Backend || o.Addr != "" {
			continue
		}
		// A zero Created (legacy/minimal) counts as crashed, never pending
		// forever. A future Created (clock step) is pending, as in sessionAgeAt.
		if o.Created.IsZero() {
			continue
		}
		if now.Sub(o.Created) < backend.BootWindow() {
			return false
		}
	}
	return true
}

// rendezvous is the address channel s records, for one launch.
func (a *App) rendezvous(s *session.Session, gh *github.Client) backend.Rendezvous {
	timing := ntfy.Default().WithSleep(a.Sleep).WithNow(a.Now)
	if s.Rendezvous == backend.RendezvousGitRef {
		return backend.GitRefRendezvous{Timing: timing, GH: gh, Repo: s.Repo}
	}
	if s.Rendezvous == backend.RendezvousTailnet {
		return backend.TailnetRendezvous{Timing: timing}
	}
	tailcat := &backend.TailcatRendezvous{Timing: timing}
	switch s.Rendezvous {
	case backend.RendezvousTailcat:
		return tailcat
	case backend.RendezvousBoot:
		return &backend.BootRendezvous{TailcatRendezvous: tailcat}
	}
	return backend.NtfyRendezvous{Client: timing}
}

// recordedRendezvous is the session field for a --rendezvous value on a backend. "" stands for ntfy there, and for no
// channel on a backend that reports its address directly.
func recordedRendezvous(name, on string, cloud bool) string {
	switch {
	case !cloud || name == backend.RendezvousNtfy:
		return ""
	case name == "" && on == "grok":
		return backend.RendezvousBoot
	case name == "":
		return backend.RendezvousTailcat
	}
	return name
}

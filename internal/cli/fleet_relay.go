package cli

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/maci0/sortie/internal/remote"
	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/textbound"
	"github.com/maci0/sortie/internal/vm"
)

// relayService is the service name and slot of a manifest's relay block.
const relayService = "relay"

// relaySpec is a manifest's relay block: one machine that connects every service of the project.
type relaySpec struct {
	Host, Provider string
	ProviderOpts   map[string]string `yaml:"provider_opts"`
	EnvFile        string            `yaml:"env_file"`
}

// addRelay turns the relay block into a service, so every Compose action covers it.
func (cfg *composeSpec) addRelay() error {
	r := cfg.Relay
	if r == nil {
		return nil
	}
	if _, taken := cfg.Services[relayService]; taken {
		return usageErrf("a manifest with a relay block cannot have a service named relay")
	}
	if _, pooled := cfg.Pools[relayService]; pooled {
		return usageErrf("the relay cannot have a pool")
	}
	s := service{Host: r.Host, Provider: r.Provider, ProviderOpts: r.ProviderOpts, EnvFile: r.EnvFile, Profile: remote.ProfileRelay}
	switch {
	case (r.Host == "") == (r.Provider == ""):
		return usageErrf("relay needs either provider or host")
	case r.Host != "":
		s.Backend = "ssh"
	default:
		s.Backend = "provider"
	}
	cfg.Services[relayService] = s
	return nil
}

// checkRelayMode refuses the Tailscale mode, whose workers join through Tailscale instead.
func checkRelayMode(envFile string) error {
	if envFile == "" {
		return nil
	}
	b, err := readLocalFile(envFile)
	if err != nil {
		return fmt.Errorf("relay: env_file: %w", err)
	}
	vals, err := parseEnvFile(b)
	if err != nil {
		return fmt.Errorf("relay: env_file: %w", err)
	}
	if mode := vals["RELAY_MODE"]; mode != "" && mode != "wg" {
		return usageErrf("the relay block connects services with WireGuard; run RELAY_MODE=%s as a service of its own", textbound.SingleLine(mode))
	}
	return nil
}

func (cfg composeSpec) isRelay(j job) bool { return cfg.Relay != nil && j.service == relayService }

// splitRelay separates the relay's job, if any, from the others.
func (cfg composeSpec) splitRelay(jobs []job) (relay, others []job) {
	for _, j := range jobs {
		if cfg.isRelay(j) {
			relay = append(relay, j)
		} else {
			others = append(others, j)
		}
	}
	return relay, others
}

// relaySession returns the relay session of the project with this label.
func (a *App) relaySession(project string) (*session.Session, error) {
	all, err := a.Store.List()
	if err != nil {
		return nil, err
	}
	slot := job{run: runFlags{name: relayService, labels: []string{project}}}
	head, ambiguous := reconcileHead(slot, all)
	if ambiguous {
		return nil, errors.New("conflicting relay records")
	}
	if head == nil {
		return nil, errors.New("the relay has no session; start it with sortie compose up")
	}
	return head, nil
}

// checkRelay refuses to start workers that could not join: each would get a machine first.
func (a *App) checkRelay(ctx context.Context, jobs []job, dry bool) error {
	i := slices.IndexFunc(jobs, func(j job) bool { return j.run.relay != "" })
	if i < 0 || slices.ContainsFunc(jobs, func(j job) bool { return j.service == relayService }) {
		return nil
	}
	s, err := a.relaySession(jobs[i].run.relay)
	if err != nil || dry {
		return err
	}
	state, err := runState(ctx, s)
	if err != nil {
		return fmt.Errorf("the relay (session %s) does not answer: %w", s.ID, err)
	}
	if state != "running" {
		return fmt.Errorf("the relay (session %s) is not running: %s", s.ID, textbound.SingleLine(state))
	}
	return nil
}

var (
	relayKeyLine  = regexp.MustCompile(`(?m)^relay-key ([A-Za-z0-9+/]{43}=)$`)
	relayPeerLine = regexp.MustCompile(`(?m)^relay-peer (([0-9.]+) [0-9.]+/24 [A-Za-z0-9+/]{43}= [0-9.]+:[0-9]+ [0-9]+)$`)
)

// joinRelay connects the machine of s to its project's relay and returns its address there. The
// address belongs to the Compose slot, so a replacement takes it over.
func (a *App) joinRelay(ctx context.Context, v *vm.VM, s *session.Session, project string) (string, error) {
	hub, err := a.relaySession(project)
	if err != nil {
		return "", err
	}
	slot := s.Name
	for _, label := range s.Labels {
		if name, ok := strings.CutPrefix(label, "compose-slot="); ok {
			slot = name
		}
	}
	key, err := relayScript(ctx, v, remote.RelayWorker(), relayKeyLine, "key")
	if err != nil {
		return "", err
	}
	h, err := vm.Dial(ctx, connOf(hub))
	if err != nil {
		return "", fmt.Errorf("connect to the relay: %w", err)
	}
	defer h.Close()
	peer, err := relayScript(ctx, h, remote.RelayHub(), relayPeerLine, slot, key[1])
	if err != nil {
		return "", fmt.Errorf("on the relay: %w", err)
	}
	_, err = relayScript(ctx, v, remote.RelayWorker(), nil, append([]string{"join"}, strings.Fields(peer[1])...)...)
	return peer[2], err
}

// relayScript runs script with args and returns the submatches of want in its output.
func relayScript(ctx context.Context, v *vm.VM, script string, want *regexp.Regexp, args ...string) ([]string, error) {
	quoted := make([]string, len(args))
	for i, arg := range args {
		quoted[i] = remote.Quote(arg)
	}
	var stdout, stderr bytes.Buffer
	out := drainLaunchOutput{textbound.NewBoundedWriter(&stdout, textbound.ErrorSnippetBytes)}
	errOut := drainLaunchOutput{textbound.NewBoundedWriter(&stderr, textbound.ErrorSnippetBytes)}
	if err := v.RunCtx(ctx, runScript, scriptInput("set -- "+strings.Join(quoted, " ")+"\n"+script), out, errOut); err != nil {
		return nil, fmt.Errorf("%w (remote output: %s)", err, cmp.Or(strings.TrimSpace(stderr.String()), "none"))
	}
	if want == nil {
		return nil, nil
	}
	m := want.FindStringSubmatch(stdout.String())
	if m == nil {
		return nil, errors.New("unexpected answer to the relay setup")
	}
	return m, nil
}

// addRelayAddress passes the address to the workload. A k0s node registers with it unless the env
// file names another.
func (l *launch) addRelayAddress(address string) {
	if l.flags.profile == remote.ProfileShell {
		return
	}
	if l.flags.profile == remote.ProfileK0s {
		if vals, err := parseEnvFile(l.envFile); err == nil && vals["NODE_IP"] == "" {
			l.envFile = append(l.envFile, "NODE_IP="+address+"\n"...)
		}
	}
	l.envFile = append(l.envFile, "SORTIE_RELAY_ADDRESS="+address+"\n"...)
}

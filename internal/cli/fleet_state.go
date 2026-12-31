package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/textbound"
	"gopkg.in/yaml.v3"
)

type poolPolicy struct {
	Min             int
	Max             *int
	IdleAfter       manifestDuration `yaml:"idle_after"`
	MaxReplacements *int             `yaml:"max_replacements"`
}

func (p poolPolicy) max() int {
	if p.Max != nil {
		return *p.Max
	}
	return 256
}

func (p poolPolicy) replacements() int {
	if p.MaxReplacements != nil {
		return *p.MaxReplacements
	}
	return 3
}

type provisionPolicy struct {
	MaxPerPass  int `yaml:"max_per_pass"`
	MaxParallel int `yaml:"max_parallel"`
	MaxSessions int `yaml:"max_sessions"`
}

type composeSpec struct {
	Services     map[string]service
	Pools        map[string]poolPolicy
	Provisioning provisionPolicy
	Relay        *relaySpec
	project      string
	source       []byte
}

func readCompose(file string) (composeSpec, error) {
	var cfg composeSpec
	if _, err := os.Stat(file); errors.Is(err, os.ErrNotExist) {
		return cfg, fmt.Errorf("%s: no such file; create it with sortie compose init, or name one with --file", textbound.DisplayPath(file))
	}
	b, err := readLocalFile(file)
	if err != nil {
		return cfg, err
	}
	d := yaml.NewDecoder(bytes.NewReader(b))
	d.KnownFields(true)
	err = d.Decode(&cfg)
	if err == nil {
		err = d.Decode(new(any)) // io.EOF after a single document
	}
	if at := yamlDurationLines(err); at != "" {
		return cfg, usageErrf("invalid compose file: bad duration, %s%s", durationUnits, at)
	}
	if err != io.EOF || len(cfg.Services) == 0 {
		return cfg, usageErrf("invalid compose file: expected one services mapping with known fields%s", yamlErrorLines(err))
	}
	if err := cfg.addRelay(); err != nil {
		return cfg, err
	}
	for _, name := range slices.Sorted(maps.Keys(cfg.Pools)) {
		p := cfg.Pools[name]
		s, ok := cfg.Services[name]
		if !ok || p.Min < 0 || p.max() < p.Min || p.max() > 256 || p.replacements() < 0 || p.replacements() > 256 || p.IdleAfter < 0 ||
			(p.IdleAfter > 0 && (p.Min != 0 || !s.Reconcile)) || (s.Replicas != nil && (*s.Replicas < p.Min || *s.Replicas > p.max())) {
			return cfg, usageErrf("%s: invalid pool limits, replicas or idle policy", name)
		}
	}
	p := &cfg.Provisioning
	if p.MaxPerPass < 0 || p.MaxPerPass > 256 || p.MaxParallel < 0 || p.MaxParallel > 32 || p.MaxSessions < 0 || p.MaxSessions > 256 {
		return cfg, usageErrf("invalid provisioning limits")
	}
	if p.MaxPerPass == 0 {
		p.MaxPerPass = 256
	}
	if p.MaxParallel == 0 {
		p.MaxParallel = 32
	}
	if p.MaxSessions == 0 {
		p.MaxSessions = 256
	}
	abs, err := filepath.Abs(file)
	if err != nil {
		return cfg, err
	}
	cfg.project = fmt.Sprintf("compose=%x", sha256.Sum256([]byte(abs)))
	cfg.source = b
	return cfg, nil
}

type idleObservation struct {
	Since   time.Time
	Workers string
}

type fleetState struct {
	Desired  map[string]int
	High     map[string]int
	Attempts map[string]int
	Idle     map[string]idleObservation
	Retire   map[string]string
	Sessions map[string]bool
	Started  map[string]bool
	AutoZero map[string]bool
	Retired  map[string]bool
}

func (cfg composeSpec) count(state fleetState, name string) int {
	p := cfg.Pools[name]
	if n, ok := state.Desired[name]; ok {
		return min(p.max(), max(p.Min, n))
	}
	return min(p.max(), max(p.Min, cfg.Services[name].replicas()))
}

func (cfg composeSpec) active(state fleetState, j job) bool {
	return j.index <= cfg.count(state, j.service)
}

func (a *App) fleetStatePath(cfg composeSpec) string {
	return filepath.Join(a.Store.Dir, "fleets", cfg.project)
}

func (a *App) readFleetState(cfg composeSpec) (fleetState, error) {
	st := newFleetState()
	b, err := readRegularFileCapped(a.fleetStatePath(cfg)+".json", maxProfileFileBytes, false)
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if errors.Is(err, errFileTooLarge) {
		return st, errors.New("invalid Compose state")
	}
	if err != nil {
		return st, err
	}
	if json.Unmarshal(b, &st) != nil ||
		st.Desired == nil || st.High == nil || st.Attempts == nil || st.Idle == nil || st.Retire == nil || st.Sessions == nil || st.Started == nil || st.AutoZero == nil || st.Retired == nil {
		return st, errors.New("invalid Compose state")
	}
	for _, counts := range []map[string]int{st.Desired, st.High, st.Attempts} {
		for _, n := range counts {
			if n < 0 || n > 256 {
				return st, errors.New("invalid Compose count")
			}
		}
	}
	return st, nil
}

func (a *App) lockAndReadFleetState(cfg composeSpec) (fleetState, func(), error) {
	unlock, err := a.lockFleet(cfg)
	if err != nil {
		return fleetState{}, nil, err
	}
	st, err := a.readFleetState(cfg)
	if err != nil {
		unlock()
		return fleetState{}, nil, err
	}
	return st, unlock, nil
}

func newFleetState() fleetState {
	return fleetState{
		Desired: map[string]int{}, High: map[string]int{}, Attempts: map[string]int{},
		Idle: map[string]idleObservation{}, Retire: map[string]string{}, Sessions: map[string]bool{}, Started: map[string]bool{}, AutoZero: map[string]bool{}, Retired: map[string]bool{},
	}
}

func (a *App) saveFleetState(cfg composeSpec, st fleetState) error {
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return publishFleetFile(a.fleetStatePath(cfg)+".json", b, false)
}

var errProjectLocked = errors.New("another command holds the lock")

func (a *App) lockFleet(cfg composeSpec) (func(), error) {
	p := a.fleetStatePath(cfg) + ".lock"
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		return nil, err
	}
	if err := os.Mkdir(p, 0700); err != nil {
		if errors.Is(err, os.ErrExist) {
			err = fmt.Errorf("%w (%w)", errProjectLocked, err)
		}
		return nil, fmt.Errorf("lock Compose project: %w", err)
	}
	stop := outliveReader() // the results are printed under the lock
	return func() { _ = os.Remove(p); stop() }, nil
}

func publishFleetFile(p string, b []byte, exclusive bool) error {
	return textbound.WriteFileAtomic(p, b, textbound.AtomicWriteOptions{
		Pattern:   ".compose-*",
		DirPerm:   0o700,
		Exclusive: exclusive,
	})
}

func (st *fleetState) rememberRetirement(j job, head *session.Session, all []*session.Session) {
	st.Retire[j.run.name] = head.ID
	st.retireOlder(j, head, all)
}

// retireOlder keeps every member of j's slot except head out of later choices of the current worker.
func (st *fleetState) retireOlder(j job, head *session.Session, all []*session.Session) {
	for _, s := range all {
		if s.ID != head.ID && composeMember(j, s) {
			st.Retired[s.ID] = true
		}
	}
}

func (st fleetState) current(all []*session.Session) []*session.Session {
	return slices.DeleteFunc(slices.Clone(all), func(s *session.Session) bool { return st.Retired[s.ID] })
}

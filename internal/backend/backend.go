// Package backend provides session machines. Provision establishes SSH access,
// Status reports machine state and Release returns the machine. All other
// operations use backend-independent SSH.
//
// Add a backend in a new file and Register it by name in init.
package backend

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/textbound"
)

// withCtx adds the error of an ended ctx to err. A child killed on cancellation reports only
// "signal: killed", which hides Ctrl-C from the exit code and a timeout from the message.
func withCtx(ctx context.Context, err error) error {
	if err == nil || ctx.Err() == nil || errors.Is(err, ctx.Err()) {
		return err
	}
	return fmt.Errorf("%w: %w", ctx.Err(), err)
}

// Status is the machine state visible to a session.
type Status string

const (
	Running  Status = "running"
	Stopped  Status = "stopped"  // ended, archived, closed, or no run on the host
	Refused  Status = "refused"  // the provider would not start it (plan limit)
	Finished Status = "finished" // the agent ended its turn; its VM runs until the provider recycles it
	Failed   Status = "failed"
	Unknown  Status = "unknown" // the provider or host could not be asked
)

// Valid reports whether s is one of the statuses above, the only ones
// backends return. StatusErrOf maps any other value (a test double, a
// misspelled variant) to Unknown, the direction the fail-closed switches
// in Release/provisionCloud already treat as safe.
func (s Status) Valid() bool { return slices.Contains(StatusNames(), string(s)) }

// StatusNames lists the statuses above.
func StatusNames() []string {
	return []string{string(Running), string(Stopped), string(Refused), string(Finished), string(Failed), string(Unknown)}
}

// ProvisionNotStarted confirms that a failed request created no machine.
// An ambiguous response must leave the operation journal intact.
type ProvisionNotStarted struct{ Err error }

func (e *ProvisionNotStarted) Error() string { return e.Err.Error() }
func (e *ProvisionNotStarted) Unwrap() error { return e.Err }

// Env holds inputs a backend may use during provisioning.
type Env struct {
	PubKey string // authorized_keys line the machine's SSH server must accept
	// Message holds optional cloud agent instructions (--message), checked by ValidateMessage.
	Message string
	// NoHold asks a Grok agent to end its turn once SSH is up (zero hold tokens).
	NoHold bool
	// PrepareGrok, when set, makes a Grok launch prepare the shared environment. True also refreshes its install.
	PrepareGrok func() bool
	Rendezvous  Rendezvous // carries a cloud VM's tailcat address to the launcher
	Log         io.Writer  // progress output
	// Persist, when set, records s (including a just-started cloud Agent) before
	// provisionCloud's long address wait, so a kill there cannot orphan the VM.
	Persist func(*session.Session) error
	// TopicReader supplies ntfy-topic entropy; nil uses crypto/rand. A simulator passes a
	// seeded reader here instead of weakening NewTopic globally.
	TopicReader io.Reader
	// Now supplies the wall clock for persisted instants (grok trust decided_at); nil uses
	// time.Now. A simulator fixes it to replay byte-for-byte.
	Now func() time.Time
	// TTL is the optional run lifetime (--ttl); backends that support server-side
	// auto-stop (RunPod stopAt) use it so a dead launcher still halts billing.
	TTL time.Duration
}

func (e Env) warn(what string, err error) {
	if e.Log != nil {
		fmt.Fprintf(e.Log, "warning: %s: %s\n", what, textbound.SingleLine(textbound.RedactHome(err.Error())))
	}
}

// Backend is one kind of machine. A backend with a readable failure cause also
// implements StatusErr(ctx, s) (Status, error), read through StatusErrOf.
type Backend interface {
	// Cloud reports whether the machine is a disposable VM held by a cloud agent. Cloud machines get a
	// release file that ends the agent's turn; a server you own does not.
	Cloud() bool
	// Workdir gives the remote checkout path after {id} and {repo} substitution.
	Workdir() string
	// Provision makes a machine reachable and records how in s.Transport, s.Addr and s.User. It may
	// record s.Agent before failing, so Release can clean up.
	Provision(ctx context.Context, s *session.Session, env Env) error
	// Status reports the machine's state. status and ls bound it with a one-minute context
	// (probeTimeout); provisionCloud passes its launch context. Implementations should still return promptly.
	Status(ctx context.Context, s *session.Session) Status
	// Release gives the machine back: ends the cloud agent, or nothing for a server you own.
	Release(ctx context.Context, s *session.Session) error
}

// Usage holds token, cache, overhead, and cost counters for one backend session.
type Usage struct {
	CacheReadTokens   uint64   `json:"cache_read_tokens"`
	CacheWriteTokens  uint64   `json:"cache_write_tokens"`
	InputTokens       uint64   `json:"input_tokens"`
	OutputTokens      uint64   `json:"output_tokens"`
	TotalTokens       uint64   `json:"total_tokens"`
	Source            string   `json:"source,omitempty"`
	ModelSteps        uint64   `json:"model_steps,omitempty"`
	Followups         uint64   `json:"followups,omitempty"`
	LaunchTokens      uint64   `json:"launch_tokens,omitempty"`
	FollowupTokens    uint64   `json:"followup_tokens,omitempty"`
	CostUSD           float64  `json:"cost_usd,omitempty"`
	CostPerHour       float64  `json:"cost_per_hour,omitempty"`
	BilledSeconds     uint64   `json:"billed_seconds,omitempty"`
	GPUCostUSD        float64  `json:"gpu_cost_usd,omitempty"`
	DiskCostUSD       float64  `json:"disk_cost_usd,omitempty"`
	GPU               string   `json:"gpu,omitempty"`
	GPUCount          int      `json:"gpu_count,omitempty"`
	AccountBalanceUSD *float64 `json:"account_balance_usd,omitempty"`
}

// ErrUsageUnavailable reports a backend that cannot read agent usage.
var ErrUsageUnavailable = errors.New("usage unavailable")

// UsageOf reads token usage for s from b. A backend without Usage reports
// ErrUsageUnavailable, never a guessed count.
func UsageOf(ctx context.Context, b Backend, s *session.Session) (Usage, error) {
	if ur, ok := b.(interface {
		Usage(context.Context, *session.Session) (Usage, error)
	}); ok {
		return ur.Usage(ctx, s)
	}
	return Usage{}, fmt.Errorf("%w for the %s backend", ErrUsageUnavailable, s.Backend)
}

// Factory builds a backend from its run options.
type Factory func(opts map[string]string) (Backend, error)

var registry = map[string]Factory{}

// Register makes a backend available under name; call it from init. name must
// satisfy session.KnownBackend (the list session files are validated against),
// so a new backend is added there first.
func Register(name string, f Factory) {
	if !session.KnownBackend(name) {
		panic("backend: registration of unknown backend " + name + " (add it to session's known-backend list)")
	}
	if _, dup := registry[name]; dup {
		panic("backend: duplicate registration of " + name)
	}
	registry[name] = f
}

// Names lists the registered backends, sorted. The registry only grows in
// init, so concurrent reads are safe; callers get a fresh slice.
func Names() []string {
	names := make([]string, 0, len(registry))
	for n := range registry {
		names = append(names, n)
	}
	slices.Sort(names)
	return names
}

// New builds the backend called name. An unknown name is quoted (%q, single
// line) in the error, so a typo'd SORTIE_BACKEND is identifiable from it alone.
func New(name string, opts map[string]string) (Backend, error) {
	f, ok := registry[name]
	if !ok {
		return nil, fmt.Errorf("unknown backend %q (one of: %s)", name, strings.Join(Names(), ", "))
	}
	return f(opts)
}

// StatusErrOf reports b's status with its cause when unreadable. A backend
// without StatusErr (test doubles, future kinds) reports plain Status with
// no cause, never a guessed one. An invalid status becomes Unknown.
func StatusErrOf(ctx context.Context, b Backend, s *session.Session) (Status, error) {
	var st Status
	var err error
	if se, ok := b.(interface {
		StatusErr(context.Context, *session.Session) (Status, error)
	}); ok {
		st, err = se.StatusErr(ctx, s)
	} else {
		st = b.Status(ctx, s)
	}
	if !st.Valid() {
		if err == nil {
			err = fmt.Errorf("backend returned unrecognized status %q", string(st))
		}
		return Unknown, err
	}
	return st, err
}

// Workdir resolves b's checkout path for a session.
func Workdir(b Backend, s *session.Session) string {
	r := strings.NewReplacer("{id}", s.ID, "{repo}", s.Repo[strings.LastIndex(s.Repo, "/")+1:])
	return r.Replace(b.Workdir())
}

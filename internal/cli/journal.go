package cli

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/maci0/sortie/internal/backend"
	"github.com/maci0/sortie/internal/github"
	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/textbound"
)

var errOperationBusy = errors.New("operation already in progress")

type operationPhase string

const (
	opClaimed   operationPhase = "claimed"
	opRequested operationPhase = "provision_requested"
	opSetup     operationPhase = "setup"
	opCleaning  operationPhase = "cleanup"
	opDrained   operationPhase = "drained"
	opReleased  operationPhase = "released"
)

type operationRecord struct {
	ID      string         `json:"id"`
	Created time.Time      `json:"created"`
	Phase   operationPhase `json:"phase"`
	Target  string         `json:"target,omitempty"`
	Sweep   bool           `json:"sweep,omitempty"`
	Force   bool           `json:"force,omitempty"`
}

type operationJournal struct {
	app    *App
	path   string
	phase  operationPhase
	sweep  bool
	force  bool
	unlock func()
}

func init() {
	addCommand((*App).journal, "journal [ID] | journal --no-resource ID", "Show pending local operations and their recovery steps.",
		"journal", "idempotent", []schemaArg{
			{Name: "--no-resource", Type: "boolean", Description: "state that you checked the backend and an interrupted launch left no machine there, so rm can clean up the rest"},
			{Name: "ID", Type: "string", Description: "optional session ID or name; after removal, only the numeric ID; required with --no-resource"}},
		schemaField{Name: "items", Type: "array", Items: &schemaItems{Type: "object", Fields: []schemaField{
			str("id"), str("phase"), str("next"),
		}}})
}

func (a *App) journalDir() string { return filepath.Join(a.Store.Dir, "journal") }

func readOperation(path, id string) (operationRecord, error) {
	var r operationRecord
	f, err := textbound.OpenNoFollowRegular(path)
	if errors.Is(err, os.ErrNotExist) {
		return r, nil
	}
	if err != nil {
		return r, textbound.RedactFSErr(err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return r, textbound.RedactFSErr(err)
	}
	if st.Size() > 1024 {
		return r, fmt.Errorf("oversized operation journal for %s", id)
	}
	dec := json.NewDecoder(io.LimitReader(f, 1025))
	dec.DisallowUnknownFields()
	var extra json.RawMessage
	if dec.Decode(&r) != nil || !errors.Is(dec.Decode(&extra), io.EOF) || r.ID != id {
		return r, fmt.Errorf("invalid operation journal for %s", id)
	}
	switch r.Phase {
	case opClaimed, opRequested, opSetup:
		if r.Target == "" {
			return r, nil
		}
	case opCleaning, opDrained, opReleased:
		if len(r.Target) == sha256.Size*2 && textbound.IsHex(r.Target) {
			return r, nil
		}
	}
	return r, fmt.Errorf("invalid operation phase or target for %s", id)
}

func (a *App) lockOperation(id string) (*operationJournal, operationRecord, error) {
	var r operationRecord
	if !session.ValidID(id) || a.Store.Dir == "" {
		return nil, r, errors.New("operation requires a valid session ID and state directory")
	}
	dir := a.journalDir()
	if err := ensureLogDir(dir); err != nil {
		return nil, r, fmt.Errorf("journal directory: %w", textbound.RedactFSErr(err))
	}
	if err := textbound.SyncDir(a.Store.Dir); err != nil {
		return nil, r, textbound.RedactFSErr(err)
	}
	unlock, err := lockJournalFile(filepath.Join(dir, id+".lock"))
	if err != nil {
		return nil, r, fmt.Errorf("lock operation for %s: %w", id, textbound.RedactFSErr(err))
	}
	path := filepath.Join(dir, id+".json")
	r, err = readOperation(path, id)
	if err != nil {
		unlock()
		return nil, r, err
	}
	return &operationJournal{app: a, path: path, phase: r.Phase, sweep: r.Sweep, force: r.Force, unlock: unlock}, r, nil
}

func operationTarget(s *session.Session) string {
	return fmt.Sprintf("%x", sha256.Sum256(fmt.Appendf(nil, "%q", []string{
		s.Backend, s.Provider, s.Agent, s.Addr, s.User, s.Transport, s.HostKey,
		s.Repo, s.Workdir, s.Profile, s.Image, s.Rendezvous, s.Topic,
		fmt.Sprint(s.DeployKeyID),
	})))
}

func journalMatches(r operationRecord, s *session.Session) bool {
	return r.Created.Equal(s.Created) && (r.Target == "" || r.Target == operationTarget(s))
}

func (op *operationJournal) mark(s *session.Session, phase operationPhase) error {
	r := operationRecord{ID: s.ID, Created: s.Created, Phase: phase, Sweep: op.sweep}
	switch phase {
	case opCleaning, opDrained, opReleased:
		r.Target = operationTarget(s)
		r.Force = op.force
	}
	if err := writeMonitorJSON(op.path, r); err != nil {
		return fmt.Errorf("journal %s for %s: %w", phase, s.ID, textbound.RedactFSErr(err))
	}
	op.phase = phase
	op.app.record(s, "journal_"+string(phase), nil)
	return nil
}

func (op *operationJournal) clear() error {
	if err := os.Remove(op.path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return textbound.RedactFSErr(err)
	}
	return textbound.RedactFSErr(textbound.SyncDir(filepath.Dir(op.path)))
}

func (a *App) claimProvision(s *session.Session) (*operationJournal, error) {
	op, r, err := a.lockOperation(s.ID)
	if errors.Is(err, errOperationBusy) {
		return nil, session.ErrExists
	}
	if err != nil {
		return nil, err
	}
	if r.Phase != "" {
		op.unlock()
		return nil, session.ErrExists
	}
	if err = a.Store.SaveNew(s); err == nil {
		op.sweep = s.Gauntlet()
		if err = op.mark(s, opClaimed); err != nil {
			// The launch stops here, and a session left behind would keep its name taken.
			err = errors.Join(err, op.clear(), a.Store.Remove(s.ID))
		}
	}
	if err != nil {
		op.unlock()
		return nil, err
	}
	return op, nil
}

// unknownProvision reports a request that may have created a machine no record names. A cloud launch
// saves its topic first, so without one Grok received no request. An agy handle is its session ID.
func unknownProvision(s *session.Session, phase operationPhase) bool {
	return phase == opRequested && s.Agent == "" && (s.Backend == "provider" || s.Backend == "runpod" || s.Backend == "grok" && s.Topic != "")
}

func unknownProvisionError(id string) error {
	return fmt.Errorf("session %s may have provisioned a resource before recording its handle; inspect the backend, remove what the launch left there, then run sortie journal --no-resource %s", id, id)
}

func (a *App) finishProvision(op *operationJournal, s *session.Session, l *launch, result *error) {
	if *result != nil {
		a.record(s, "launch_failed", nil)
		if _, ok := errors.AsType[*backend.ProvisionNotStarted](*result); ok && op.phase == opRequested && s.Agent == "" {
			// Only local state and deploy keys can remain if rollback is interrupted.
			if err := op.mark(s, opClaimed); err != nil {
				*result = errors.Join(launchError(*result, s, l), err)
				return
			}
		} else if unknownProvision(s, op.phase) {
			*result = errors.Join(launchError(*result, s, l), unknownProvisionError(s.ID))
			return
		}
		rollbackErr := a.rollback(op, s, l)
		*result = errors.Join(launchError(*result, s, l), rollbackErr)
		if rollbackErr != nil {
			return
		}
	}
	if err := op.clear(); err != nil {
		a.writeErrLocked(fmt.Sprintf("warning: could not clear operation journal for %s\n", s.ID))
	}
}

func (a *App) openCleanup(s *session.Session) (*operationJournal, *session.Session, error) {
	op, r, err := a.lockOperation(s.ID)
	if err != nil {
		return nil, nil, err
	}
	current, err := a.Store.Load(s.ID)
	if errors.As(err, new(session.NotFoundError)) {
		op.unlock()
		return nil, nil, nil
	}
	if err == nil && (!current.Created.Equal(s.Created) || r.Phase != "" && !journalMatches(r, current)) {
		err = fmt.Errorf("session %s changed; inspect its state before retrying", s.ID)
	}
	if err == nil && unknownProvision(current, op.phase) {
		err = unknownProvisionError(s.ID)
	}
	if err == nil && op.phase == opRequested && current.Backend == "agy" && current.Agent == "" && current.Topic != "" {
		current.Agent = "sortie-" + current.ID // the handle the launch was about to record
		err = a.Store.Save(current)
	}
	if err != nil {
		op.unlock()
		return nil, nil, err
	}
	return op, current, nil
}

func (op *operationJournal) confirmDrain(s *session.Session, force bool) error {
	if op.phase == opDrained && op.force && !force {
		return fmt.Errorf("session %s reached release with --force; retry with sortie rm --force %s", s.ID, s.ID)
	}
	op.force = force
	return nil
}

func (a *App) beginCleanup(s *session.Session, gh *github.Client) (*operationJournal, *session.Session, error) {
	op, current, err := a.openCleanup(s)
	if err != nil || current == nil {
		return nil, nil, err
	}
	if err := op.checkKeyCleanup(current, gh); err != nil {
		op.unlock()
		return nil, nil, err
	}
	phase := op.phase
	switch {
	case op.phase == opClaimed || op.phase == opRequested && current.Agent == "" && current.Addr == "":
		// No machine was requested, so no guest work can have started. Local records and deploy keys still need cleanup.
		phase = opReleased
	case op.phase == "":
		phase = opCleaning
	case op.phase == opRequested || op.phase == opSetup:
		phase = opCleaning
	}
	if phase != op.phase {
		if err := op.mark(current, phase); err != nil {
			op.unlock()
			return nil, nil, err
		}
	}
	return op, current, nil
}

// pendingRelease refuses to prune a session whose rm reached release: rm may have archived the agent
// itself, with the conversation still to delete. An rm refused before that asked the provider for nothing.
func pendingRelease(id string, phase operationPhase) error {
	if phase == opDrained {
		return fmt.Errorf("session %s has pending removal; retry with sortie rm %s", id, id)
	}
	return nil
}

func (a *App) forgetPrunable(ctx context.Context, s *session.Session, gh *github.Client, keys *keySweep) error {
	op, current, err := a.openCleanup(s)
	if err != nil || current == nil {
		return err
	}
	defer op.unlock()
	if err := pendingRelease(s.ID, op.phase); err != nil {
		return err
	}
	if operationTarget(s) != operationTarget(current) {
		return fmt.Errorf("session %s changed after the provider check; retry prune", s.ID)
	}
	// Prune trusts its terminal-state probe and preserves the provider conversation.
	return a.finishCleanup(ctx, op, current, gh, keys)
}

func (op *operationJournal) checkKeyCleanup(s *session.Session, gh *github.Client) error {
	if (op.sweep || s.DeployKeyID != 0) && gh == nil {
		return fmt.Errorf("deploy key cleanup for session %s requires a GitHub token", s.ID)
	}
	return nil
}

func (a *App) finishCleanup(ctx context.Context, op *operationJournal, s *session.Session, gh *github.Client, keys *keySweep) error {
	if err := op.checkKeyCleanup(s, gh); err != nil {
		return err
	}
	if s.Rendezvous == backend.RendezvousGitRef && s.Topic != "" {
		client := gh
		if client == nil {
			token, err := github.TokenCtx(ctx)
			if err != nil {
				return fmt.Errorf("GitRef cleanup requires a GitHub token: %w", err)
			}
			client = github.New(token).WithNow(a.Now).WithSleep(a.Sleep)
		}
		if err := client.DeleteSortieRef(ctx, s.Repo, s.Topic); err != nil {
			return fmt.Errorf("delete rendezvous ref: %w", err)
		}
	}
	if err := a.forgetSession(ctx, s, gh, keys); err != nil {
		return err
	}
	return op.clear()
}

// stateNoResource records the operator's word that an unidentified provisioning request left nothing
// at the backend.
func (a *App) stateNoResource(id string) error {
	s, err := a.Store.Load(id)
	if err != nil {
		return err
	}
	op, r, err := a.lockOperation(id)
	if err != nil {
		return err
	}
	defer op.unlock()
	if s, err = a.Store.Load(id); err != nil {
		return err
	}
	if !journalMatches(r, s) || r.Phase != opClaimed && !unknownProvision(s, r.Phase) {
		return fmt.Errorf("session %s has no unidentified provisioning request", id)
	}
	return op.mark(s, opClaimed)
}

type journalItem struct {
	ID    string         `json:"id"`
	Phase operationPhase `json:"phase"`
	Next  string         `json:"next"`
}

func (a *App) journal(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("journal", flag.ContinueOnError)
	noResource := fs.Bool("no-resource", false, "no machine exists")
	args, help, err := a.parseMixed(fs, args)
	if help || err != nil {
		return err
	}
	if len(args) > 1 {
		return usageErrf("journal takes at most one ID or name")
	}
	if *noResource && len(args) == 0 {
		return usageErrf("journal --no-resource needs an ID or name")
	}
	var ids []string
	if len(args) == 1 {
		id, err := a.localID(ctx, args[0])
		if err != nil {
			return err
		}
		if *noResource {
			if err := a.stateNoResource(id); err != nil {
				return err
			}
		}
		ids = []string{id}
	} else {
		entries, err := os.ReadDir(a.journalDir())
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return textbound.RedactFSErr(err)
		}
		for _, entry := range entries {
			if id, ok := strings.CutSuffix(entry.Name(), ".json"); ok && session.ValidID(id) {
				ids = append(ids, id)
			}
		}
	}
	items := []journalItem{}
	var bad []error // reported after the operations that can be read
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return err
		}
		r, err := readOperation(filepath.Join(a.journalDir(), id+".json"), id)
		if err != nil {
			bad = append(bad, err)
			continue
		}
		if r.Phase == "" {
			continue
		}
		s, err := a.Store.Load(id)
		next := "inspect session or retry with sortie rm " + id
		switch {
		case errors.As(err, new(session.NotFoundError)):
			next = "inspect local history with sortie history " + id
		case err != nil:
			bad = append(bad, err)
			continue
		case !journalMatches(r, s):
			next = "inspect mismatched local state before taking action"
		case unknownProvision(s, r.Phase):
			next = "inspect backend for an untracked resource, then run sortie journal --no-resource " + id
		case r.Phase == opRequested && s.Agent != "" && s.Addr == "":
			next = "connect to the VM with sortie recover " + id + " or remove it with sortie rm --force " + id
		case r.Phase == opDrained && r.Force:
			next = "complete pending release with sortie rm --force " + id
		case r.Phase == opReleased:
			next = "complete remaining cleanup with sortie rm " + id
		}
		items = append(items, journalItem{id, r.Phase, next})
	}
	if len(items) == 0 && len(bad) > 0 {
		return errors.Join(bad...)
	}
	if a.json {
		return errors.Join(append(bad, a.emit(map[string]any{"items": items}))...)
	}
	if len(items) == 0 {
		a.note("no pending operations")
	}
	if len(items) > 0 {
		t := table{head: []string{"ID", "PHASE", "NEXT"}}
		for _, item := range items {
			t.add(item.ID, string(item.Phase), item.Next)
		}
		if err := a.printTable(&t); err != nil {
			return err
		}
	}
	return errors.Join(bad...)
}

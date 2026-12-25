package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/maci0/sortie/internal/agent"
	"github.com/maci0/sortie/internal/backend"
	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/textbound"
	"github.com/maci0/sortie/internal/vm"
)

const monitorName = "sortie-session-monitor"

// monitorExe is a test seam: a test binary started as a monitor would run every test.
var monitorExe = os.Executable

type monitorPlan struct {
	Created time.Time
	// Deadline stops the workload. Remove then removes the session, as does the workload's end.
	Deadline time.Time
	Remove   bool
	// Expires is a TTL later than Deadline: the stopped session stays until then.
	Expires time.Time
	Publish string
	// PublishMore holds the ports after the first. Plans written before it existed have only Publish.
	PublishMore []string `json:",omitempty"`
	Retries     int
}

func init() {
	addCommand((*App).supervision, "supervisor status|start|enable|disable", "Inspect or resume detached workload monitors, or opt in to restoring pending monitors at startup.", "supervisor status", "idempotent", []schemaArg{{Name: "ACTION", Type: "string", Required: true, Enum: []string{"status", "start", "enable", "disable"}, Description: "list, resume, or configure startup for pending monitors"}}, stringsField("running"), stringsField("pending"), optStr("startup"))
}

func (a *App) schedule(ctx context.Context, s *session.Session, f runFlags) error {
	p := monitorPlan{Created: s.Created}
	if len(f.publish) > 0 {
		p.Publish, p.PublishMore = f.publish[0], f.publish[1:]
	}
	if f.restart == "on-failure" {
		if !s.Runs() || s.Gauntlet() || !s.Keep {
			return usageErrf("--restart=on-failure needs a kept script workload")
		}
		var err error
		if p.Retries, err = restartRetries(); err != nil {
			return err
		}
	}
	if f.ttl > 0 {
		deadline, _ := ctx.Deadline()
		p.Deadline = deadline.Round(0) // compared by the wall clock: timers can stand still during a launch
		p.Remove = true
	}
	if t := time.Now().Add(f.timeout); f.timeout > 0 && (p.Deadline.IsZero() || t.Before(p.Deadline)) {
		p.Expires = p.Deadline
		p.Deadline = t
	}
	return a.startPlan(s, p)
}

func (a *App) registerGuestSupervision(ctx context.Context, s *session.Session, f runFlags) {
	if !agentDaemonEnabled() || !s.Runs() {
		return
	}
	if f.timeout == 0 && f.ttl == 0 && f.restart != "on-failure" {
		return
	}
	spec := agent.SuperviseSpec{
		ID:     s.ID,
		Dir:    sessionDirPath(s),
		Target: "=sortie-" + s.ID + ":",
	}
	if f.restart == "on-failure" {
		if n, err := restartRetries(); err == nil {
			spec.MaxRetries = n
		}
	}
	if f.ttl > 0 {
		if dl, ok := ctx.Deadline(); ok {
			spec.ReleaseAt = dl.Unix()
		} else {
			spec.ReleaseAt = a.now().Add(f.ttl).Unix()
		}
	}
	if f.timeout > 0 {
		t := a.now().Add(f.timeout).Unix()
		if spec.ReleaseAt == 0 || t < spec.ReleaseAt {
			spec.TimeoutAt = t
		}
	}
	if b, err := backendFor(s); err == nil && b.Cloud() {
		spec.Cloud = true
		spec.ReleaseFile = backend.ReleaseFile
	}
	pctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	v, err := vm.Probe(pctx, connOf(s))
	if err != nil {
		a.writeErrLocked("warning: guest supervision registration failed: " + textbound.SingleLine(textbound.RedactHome(err.Error())) + "\n")
		return
	}
	defer v.Close()
	ag, err := a.openAgentDaemon(pctx, v, true)
	if err != nil || ag == nil {
		if err != nil {
			a.writeErrLocked("warning: guest supervision registration failed: " + textbound.SingleLine(textbound.RedactHome(err.Error())) + "\n")
		}
		return
	}
	defer ag.Close()
	if err := ag.Call(pctx, "supervise_set", spec, nil); err != nil {
		a.writeErrLocked("warning: guest supervision registration failed: " + textbound.SingleLine(textbound.RedactHome(err.Error())) + "\n")
	}
}

func (a *App) startPlan(s *session.Session, p monitorPlan) error {
	path := filepath.Join(a.Store.Dir, "supervisor", s.ID)
	if err := writeMonitorJSON(path, p); err != nil {
		return err
	}
	_, err := startMonitor(path, true)
	return err
}

const maxRestartRetries = 20

func restartRetries() (int, error) {
	raw := strings.Trim(os.Getenv("SORTIE_RESTART_RETRIES"), " \t\r\n")
	if raw == "" {
		return 3, nil
	}
	if strings.HasPrefix(raw, "+") {
		return 0, usageErrf("SORTIE_RESTART_RETRIES must be from 1 to %d", maxRestartRetries)
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > maxRestartRetries {
		return 0, usageErrf("SORTIE_RESTART_RETRIES must be from 1 to %d", maxRestartRetries)
	}
	return n, nil
}

func writeMonitorJSON(path string, value any) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".plan-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	err = json.NewEncoder(file).Encode(value)
	if err = errors.Join(err, file.Sync(), file.Close()); err != nil {
		return err
	}
	if err = os.Rename(file.Name(), path); err != nil {
		return err
	}
	return textbound.SyncDir(dir)
}

func (a *App) supervision(ctx context.Context, args []string) error {
	action := first(args)
	switch action {
	case "status", "start", "enable", "disable":
		if len(args) != 1 {
			return usageErrf("supervisor %s takes no arguments", action)
		}
	default:
		return a.badAction("supervisor", "status, start, enable or disable", args)
	}
	result := struct {
		Running []string `json:"running"`
		Pending []string `json:"pending"`
		Startup *string  `json:"startup"`
	}{Running: []string{}, Pending: []string{}}
	if action == "enable" || action == "disable" {
		if err := a.monitorStartup(ctx, action == "enable"); err != nil {
			return err
		}
		state := action + "d"
		if a.json {
			result.Startup = &state
			return a.emit(result)
		}
		fmt.Fprintln(a.Out, "Supervisor startup", state)
		return nil
	}
	dir := filepath.Join(a.Store.Dir, "supervisor")
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, e := range entries {
		if !session.ValidID(e.Name()) {
			continue
		}
		active, err := startMonitor(filepath.Join(dir, e.Name()), args[0] == "start")
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		state := "pending"
		if active {
			state = "running"
			result.Running = append(result.Running, e.Name())
		} else {
			result.Pending = append(result.Pending, e.Name())
		}
		if !a.json {
			fmt.Fprintln(a.Out, e.Name(), state)
		}
	}
	if a.json {
		return a.emit(result)
	}
	if len(result.Pending)+len(result.Running) == 0 {
		a.note("no monitored workloads")
	}
	return nil
}

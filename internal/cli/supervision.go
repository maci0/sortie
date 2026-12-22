package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/textbound"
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
	Retries int
}

func init() {
	addCommand((*App).supervision, "supervisor ACTION", "Inspect or resume detached workload monitors, or opt in to restoring pending monitors at startup.", "supervisor status", "idempotent", []schemaArg{{Name: "ACTION", Type: "string", Enum: []string{"status", "start", "enable", "disable"}, Description: "list, resume, or configure startup for pending monitors"}}, stringsField("running"), stringsField("pending"), optStr("startup"))
}

func (a *App) schedule(ctx context.Context, s *session.Session, f runFlags) error {
	p := monitorPlan{Created: s.Created, Publish: f.publish}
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
		p.Deadline, _ = ctx.Deadline()
		p.Remove = true
	}
	if t := time.Now().Add(f.timeout); f.timeout > 0 && (p.Deadline.IsZero() || t.Before(p.Deadline)) {
		p.Expires = p.Deadline
		p.Deadline = t
	}
	return a.startPlan(s, p)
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
	raw := os.Getenv("SORTIE_RESTART_RETRIES")
	if raw == "" {
		return 3, nil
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
	if anyHelpArg(args) {
		a.cmdHelp("supervisor")
		return nil
	}
	if len(args) != 1 {
		return usageErrf("expected supervisor status, start, enable or disable")
	}
	result := struct {
		Running []string `json:"running"`
		Pending []string `json:"pending"`
		Startup *string  `json:"startup"`
	}{Running: []string{}, Pending: []string{}}
	switch args[0] {
	case "enable", "disable":
		if err := a.monitorStartup(ctx, args[0] == "enable"); err != nil {
			return err
		}
		state := args[0] + "d"
		if a.json {
			result.Startup = &state
			return a.emit(result)
		}
		fmt.Fprintln(a.Out, "Supervisor startup", state)
		return nil
	case "status", "start":
	default:
		return usageErrf("expected supervisor status, start, enable or disable")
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
		fmt.Fprintln(a.Out, "No monitored workloads")
	}
	return nil
}

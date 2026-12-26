package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"time"

	"github.com/maci0/sortie/internal/agent"
	"github.com/maci0/sortie/internal/textbound"
)

func init() {
	addCommand((*App).agentCmd, "agent status|events|metrics|stop [ID]",
		"Inspect or control the opt-in resident sortie-agent daemon on a session's machine. Requires SORTIE_AGENT.",
		"agent status worker", "non_idempotent",
		[]schemaArg{
			{Name: "ACTION", Type: "string", Required: true, Enum: []string{"status", "events", "metrics", "stop"}, Description: "inspect daemon state, buffered events/metrics, or stop the daemon"},
			idArg,
			{Name: "--limit", Type: "integer", Default: 50, Description: "with events or metrics: maximum entries to return"},
			{Name: "--force", Type: "boolean", Description: "with stop: stop even if guest supervision plans are active"},
		},
		str("id"),
		str("action"),
		optStr("daemon_version"),
		schemaField{Name: "pid", Type: "integer", Nullable: true},
		optStr("socket"),
		schemaField{Name: "started_at", Type: "integer", Nullable: true},
		schemaField{Name: "metric_samples", Type: "integer", Nullable: true},
		schemaField{Name: "event_count", Type: "integer", Nullable: true},
		schemaField{Name: "supervised", Type: "array", Items: &schemaItems{Type: "object", Fields: []schemaField{
			str("state"), integer("retries"), boolean("timed_out"), boolean("released"), boolean("done"),
		}}},
		schemaField{Name: "events", Type: "array", Items: &schemaItems{Type: "object", Fields: []schemaField{
			integer("seq"), integer("timestamp"), str("session_id"), str("kind"), str("detail"),
		}}},
		schemaField{Name: "samples", Type: "array", Items: &schemaItems{Type: "object", Fields: []schemaField{
			integer("timestamp"),
		}}},
		schemaField{Name: "stopped", Type: "boolean", Nullable: true},
	)
}

type agentCmdOutput struct {
	ID            string                   `json:"id"`
	Action        string                   `json:"action"`
	DaemonVersion *string                  `json:"daemon_version"`
	PID           *int                     `json:"pid"`
	Socket        *string                  `json:"socket"`
	StartedAt     *int64                   `json:"started_at"`
	MetricSamples *int                     `json:"metric_samples"`
	EventCount    *int                     `json:"event_count"`
	Supervised    []agent.SupervisedStatus `json:"supervised"`
	Events        []agent.Event            `json:"events"`
	Samples       []agent.MetricSample     `json:"samples"`
	Stopped       *bool                    `json:"stopped"`
}

func (a *App) agentCmd(ctx context.Context, args []string) error {
	action := first(args)
	limit := 50
	force := false
	var operands []string
	var help bool
	var err error
	switch action {
	case "status":
		operands, help, err = a.noFlags("agent", args[1:])
	case "events", "metrics":
		fs := flag.NewFlagSet("agent", flag.ContinueOnError)
		fs.IntVar(&limit, "limit", 50, "with events or metrics: maximum entries to return")
		operands, help, err = a.parseMixed(fs, args[1:])
	case "stop":
		fs := flag.NewFlagSet("agent", flag.ContinueOnError)
		fs.BoolVar(&force, "force", false, "with stop: stop even if guest supervision plans are active")
		operands, help, err = a.parseMixed(fs, args[1:])
	default:
		return a.badAction("agent", "status, events, metrics or stop", args)
	}
	if help || err != nil {
		return err
	}
	if len(operands) > 1 {
		return usageErrf("agent %s accepts at most one session ID", action)
	}
	if (action == "events" || action == "metrics") && limit <= 0 {
		return usageErrf("--limit must be positive")
	}
	if !agentEnabled() {
		return errors.New("sortie-agent is opt-in and disabled by default; set SORTIE_AGENT=1 or an absolute binary path")
	}
	id := ""
	if len(operands) == 1 {
		if operands[0] == "" {
			return errEmptyID
		}
		id = operands[0]
	}
	s, err := a.resolve(ctx, id)
	if err != nil {
		return err
	}
	v, err := a.dialVM(ctx, s)
	if err != nil {
		return err
	}
	defer v.Close()
	out := agentCmdOutput{
		ID:         s.ID,
		Action:     action,
		Supervised: []agent.SupervisedStatus{},
		Events:     []agent.Event{},
		Samples:    []agent.MetricSample{},
	}
	if action == "stop" {
		ag, err := a.openAgentDaemon(ctx, v, false)
		if errors.Is(err, errAgentDaemonNotRunning) {
			stopped := true
			out.Stopped = &stopped
			return a.printAgentCmdOutput(out)
		}
		if err != nil {
			return err
		}
		if ag == nil {
			return errors.New("sortie-agent binary not found for remote host; set SORTIE_AGENT=/abs/path/to/sortie-agent")
		}
		defer ag.Close()
		var res agent.DaemonStopResult
		if err := ag.Call(ctx, "daemon_stop", agent.DaemonStopParams{Force: force}, &res); err != nil {
			return err
		}
		out.Stopped = &res.Stopped
		return a.printAgentCmdOutput(out)
	}
	ag, err := a.openAgentDaemon(ctx, v, true)
	if err != nil {
		return err
	}
	if ag == nil {
		return errors.New("sortie-agent binary not found for remote host; set SORTIE_AGENT=/abs/path/to/sortie-agent")
	}
	defer ag.Close()
	switch action {
	case "status":
		var info agent.DaemonInfoResult
		if err := ag.Call(ctx, "daemon_info", nil, &info); err != nil {
			return err
		}
		out.DaemonVersion = optional(info.Version)
		out.PID = &info.PID
		out.Socket = optional(info.Socket)
		out.StartedAt = &info.StartedAt
		out.MetricSamples = &info.MetricSamples
		out.EventCount = &info.EventCount
		if info.Supervised != nil {
			out.Supervised = info.Supervised
		}
	case "events":
		var res agent.EventsResult
		if err := ag.Call(ctx, "events", agent.EventsParams{Limit: limit}, &res); err != nil {
			return err
		}
		if res.Events != nil {
			out.Events = res.Events
		}
	case "metrics":
		var res agent.MetricsHistoryResult
		if err := ag.Call(ctx, "metrics_history", agent.MetricsHistoryParams{Limit: limit}, &res); err != nil {
			return err
		}
		if res.Samples != nil {
			out.Samples = res.Samples
		}
	}
	return a.printAgentCmdOutput(out)
}

func (a *App) printAgentCmdOutput(out agentCmdOutput) error {
	if a.json {
		return a.emit(out)
	}
	switch out.Action {
	case "status":
		ver, pid, ms, ec := "", 0, 0, 0
		if out.DaemonVersion != nil {
			ver = *out.DaemonVersion
		}
		if out.PID != nil {
			pid = *out.PID
		}
		if out.MetricSamples != nil {
			ms = *out.MetricSamples
		}
		if out.EventCount != nil {
			ec = *out.EventCount
		}
		fmt.Fprintf(a.Out, "%s  agent daemon %s (pid=%d)  supervised=%d  metrics=%d  events=%d\n", out.ID, textbound.SingleLine(ver), pid, len(out.Supervised), ms, ec)
		for _, sup := range out.Supervised {
			fmt.Fprintf(a.Out, "  %s  state=%s  retries=%d  timed_out=%t  released=%t  done=%t\n", textbound.SingleLine(sup.Spec.ID), textbound.SingleLine(sup.State), sup.Retries, sup.TimedOut, sup.Released, sup.Done)
		}
	case "events":
		if len(out.Events) == 0 {
			a.note("no daemon events")
			return nil
		}
		for _, ev := range out.Events {
			ts := time.Unix(ev.Timestamp, 0).UTC().Format(time.RFC3339)
			fmt.Fprintf(a.Out, "#%d  %s  %s  %s", ev.Seq, ts, textbound.SingleLine(ev.Kind), textbound.SingleLine(ev.SessionID))
			if ev.ExitCode != nil {
				fmt.Fprintf(a.Out, "  exit=%d", *ev.ExitCode)
			}
			if ev.Detail != "" {
				fmt.Fprintf(a.Out, "  %s", textbound.SingleLine(ev.Detail))
			}
			fmt.Fprintln(a.Out)
		}
	case "metrics":
		if len(out.Samples) == 0 {
			a.note("no metric samples")
			return nil
		}
		for _, s := range out.Samples {
			ts := time.Unix(s.Timestamp, 0).UTC().Format(time.RFC3339)
			fmt.Fprintf(a.Out, "%s  cpu=%d%%  mem=%d/%dKiB  disk=%d/%dKiB  rx=%d  tx=%d\n",
				ts, s.Stats.CPUPercent, s.Stats.MemoryUsedKiB, s.Stats.MemoryTotalKiB,
				s.Stats.DiskUsedKiB, s.Stats.DiskTotalKiB, s.Stats.RxBytes, s.Stats.TxBytes)
		}
	case "stop":
		fmt.Fprintf(a.Out, "%s  agent daemon stopped\n", out.ID)
	}
	return nil
}

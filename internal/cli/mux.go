package cli

import (
	"context"
	"flag"
	"fmt"
	"time"

	"github.com/maci0/sortie/internal/vm"
)

func init() {
	addCommand((*App).mux, "mux start|status|stop",
		"Run or inspect the local SSH connection multiplexer daemon. Requires Linux or macOS.",
		"mux start", "non_idempotent",
		[]schemaArg{
			{Name: "ACTION", Type: "string", Required: true, Enum: []string{"start", "status", "stop"}, Description: "start, inspect, or stop the daemon"},
			{Name: "--idle", Type: "duration", Default: "10m", Description: "with start: close idle connections after this duration"},
			{Name: "--foreground", Type: "boolean", Description: "with start: serve in the foreground until interrupted"},
		},
		schemaField{Name: "running", Type: "boolean"},
		str("socket"),
		schemaField{Name: "connections", Type: "array", Items: &schemaItems{Type: "object", Fields: []schemaField{
			str("id"), str("addr"), str("transport"), integer("users"), integer("idle_seconds"),
		}}})
}

type muxOutput struct {
	Running     bool             `json:"running"`
	Socket      string           `json:"socket"`
	Connections []vm.MuxConnInfo `json:"connections"`
}

func (a *App) mux(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("mux", flag.ContinueOnError)
	idle := durationFlag(fs, "idle", 10*time.Minute, "close idle connections after this duration")
	fg := fs.Bool("foreground", false, "serve in the foreground until interrupted")
	rest, help, err := a.parseMixed(fs, args)
	if help || err != nil {
		return err
	}
	if len(rest) == 0 {
		return usageErrf("expected mux start, status or stop")
	}
	action := rest[0]
	if action != "start" && action != "status" && action != "stop" {
		return usageErrf("expected mux start, status or stop")
	}
	if len(rest) != 1 {
		return usageErrf("mux %s takes no arguments", action)
	}
	idleSet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "idle" {
			idleSet = true
		}
	})
	switch action {
	case "start":
		if err := checkInterval(*idle); err != nil {
			return err
		}
		return a.muxStart(ctx, *idle, *fg)
	case "status":
		if idleSet || *fg {
			return usageErrf("mux status takes no flags")
		}
		return a.muxStatus(ctx)
	case "stop":
		if idleSet || *fg {
			return usageErrf("mux stop takes no flags")
		}
		return a.muxStop(ctx)
	default:
		return usageErrf("expected mux start, status or stop")
	}
}

func (a *App) printMuxOutput(out muxOutput) error {
	if out.Connections == nil {
		out.Connections = []vm.MuxConnInfo{}
	}
	if a.json {
		return a.emit(out)
	}
	if !out.Running {
		fmt.Fprintf(a.Out, "mux stopped (%s)\n", out.Socket)
		return nil
	}
	fmt.Fprintf(a.Out, "mux running (%s): %d pooled\n", out.Socket, len(out.Connections))
	for _, c := range out.Connections {
		fmt.Fprintf(a.Out, "  %s  %s  %s  users=%d  idle=%ds\n", c.ID, c.Transport, c.Addr, c.Users, c.IdleSeconds)
	}
	return nil
}

package cli

import (
	"context"
	"flag"
	"fmt"
	"strconv"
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
	action := first(args)
	switch action {
	case "start":
		fs := flag.NewFlagSet("mux", flag.ContinueOnError)
		idle := durationFlag(fs, "idle", 10*time.Minute, "close idle connections after this duration")
		fg := fs.Bool("foreground", false, "serve in the foreground until interrupted")
		help, err := a.parseNoArgs(fs, args[1:], "mux start takes no arguments")
		if help || err != nil {
			return err
		}
		if *idle <= 0 {
			return usageErrf("--idle expects a positive duration")
		}
		return a.muxStart(ctx, *idle, *fg)
	case "status", "stop":
		operands, help, err := a.noFlags("mux", args[1:])
		if help || err != nil {
			return err
		}
		if len(operands) != 0 {
			return usageErrf("mux %s takes no arguments", action)
		}
		if action == "status" {
			return a.muxStatus(ctx)
		}
		return a.muxStop(ctx)
	default:
		return a.badAction("mux", "start, status or stop", args)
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
		fmt.Fprintln(a.Out, "mux stopped")
		return nil
	}
	fmt.Fprintf(a.Out, "mux running: %s\n", plural(len(out.Connections), "pooled connection"))
	if len(out.Connections) == 0 {
		return nil
	}
	t := table{head: []string{"ID", "TRANSPORT", "ADDRESS", "USERS", "IDLE"}, right: []int{3, 4}}
	for _, c := range out.Connections {
		t.add(c.ID, c.Transport, c.Addr, strconv.Itoa(c.Users), (time.Duration(c.IdleSeconds) * time.Second).String())
	}
	return a.printTable(&t)
}

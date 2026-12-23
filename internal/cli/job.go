package cli

import (
	"context"
	"flag"
	"regexp"
	"strings"

	"github.com/maci0/sortie/internal/textbound"
)

func init() {
	addCommand((*App).job, "job run FILE | ls | logs [-f] [--stderr] [--alloc UUID] [--task NAME] ID | wait ID | stop ID",
		"Manage jobs in the managed Nomad server's default namespace. Run submits an HCL jobspec. Logs selects one allocation and task (text output only). Wait succeeds when a batch job completes. Stop deregisters a job and retains its history.",
		"job run render.nomad.hcl", "non_idempotent", []schemaArg{
			{Name: "ACTION", Type: "string", Required: true, Enum: []string{"run", "ls", "logs", "wait", "stop"}, Description: "job operation"},
			{Name: "FILE", Type: "path", Description: "local HCL jobspec for run"},
			{Name: "ID", Type: "string", Description: "exact Nomad job ID for logs, wait or stop"},
			{Name: "--follow", Short: "-f", Type: "boolean", Description: "with logs: follow the selected task's logs"},
			{Name: "--stderr", Type: "boolean", Description: "with logs: read stderr"},
			{Name: "--alloc", Type: "string", Value: "UUID", Description: "with logs: select a full allocation UUID"},
			{Name: "--task", Type: "string", Value: "NAME", Description: "with logs: select a task by name"},
		}, optStr("id"), optStr("status"), optStr("evaluation_id"), schemaField{Name: "jobs", Type: "array", Nullable: true, Items: &schemaItems{Type: "object", Fields: []schemaField{str("id"), str("type"), str("status")}}})
}

var nomadJobID = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)

type nomadLogOptions struct {
	job, alloc, task string
	follow, stderr   bool
	help             bool
}

type jobResult struct {
	ID         *string       `json:"id"`
	Status     *string       `json:"status"`
	Evaluation *string       `json:"evaluation_id"`
	Jobs       []nomadJobRow `json:"jobs"`
}

type nomadJobRow struct {
	ID     string `json:"id"`
	Type   string `json:"type"`
	Status string `json:"status"`
}

func (a *App) parseNomadLogArgs(args []string) (nomadLogOptions, error) {
	var opts nomadLogOptions
	fs := flag.NewFlagSet("job", flag.ContinueOnError)
	fs.BoolVar(&opts.follow, "follow", false, "follow the log")
	fs.BoolVar(&opts.follow, "f", false, "short for --follow")
	fs.BoolVar(&opts.stderr, "stderr", false, "read stderr")
	fs.StringVar(&opts.alloc, "alloc", "", "allocation UUID")
	fs.StringVar(&opts.task, "task", "", "task name")
	operands, help, err := a.parseMixed(fs, args)
	if help || err != nil {
		opts.help = help
		return opts, err
	}
	inlineVal := func(name string) bool {
		for _, arg := range args {
			if arg == "--" {
				break
			}
			if k, _, ok := strings.Cut(arg, "="); ok && (k == "--"+name || k == "-"+name) {
				return true
			}
		}
		return false
	}
	fs.Visit(func(f *flag.Flag) {
		if err != nil {
			return
		}
		value := f.Value.String()
		if f.Name == "alloc" || f.Name == "task" {
			if strings.TrimSpace(value) == "" || textbound.HasControl(value) || (!inlineVal(f.Name) && value[0] == '-') {
				err = usageErrf("--%s needs a value", f.Name)
			}
		}
	})
	if err != nil {
		return opts, err
	}
	if len(operands) != 1 || !nomadJobID.MatchString(operands[0]) {
		return opts, usageErrf("job logs requires an exact Nomad job ID")
	}
	opts.job = operands[0]
	if opts.alloc != "" {
		opts.alloc = strings.ToLower(opts.alloc)
		if !nomadUUID.MatchString(opts.alloc) {
			return opts, usageErrf("--alloc needs a full allocation UUID")
		}
	}
	return opts, nil
}

func (a *App) job(ctx context.Context, args []string) error {
	action := first(args)
	var operands []string
	switch action {
	case "run", "ls", "wait", "stop":
		var help bool
		var err error
		if operands, help, err = a.noFlags("job", args[1:]); help || err != nil {
			return err
		}
	}
	switch action {
	case "logs":
		opts, err := a.parseNomadLogArgs(args[1:])
		if opts.help || err != nil {
			return err
		}
		if a.json {
			return usageErrf("job logs requires text output")
		}
		operands = args[1:]
	case "ls":
		if len(operands) != 0 {
			return usageErrf("job ls takes no arguments")
		}
	case "run":
		if len(operands) != 1 || operands[0] == "" {
			return usageErrf("job run requires one HCL jobspec file")
		}
	case "wait", "stop":
		if len(operands) != 1 || !nomadJobID.MatchString(operands[0]) {
			return usageErrf("job %s requires an exact Nomad job ID", action)
		}
	default:
		return a.badAction("job", "run, ls, logs, wait or stop", args)
	}
	return a.managedJob(ctx, action, operands)
}

package cli

import (
	"context"
	"regexp"
)

func init() {
	addCommand((*App).job, "job run FILE | ls | logs [-f] [--stderr] [--alloc UUID] [--task NAME] ID | wait ID | stop ID",
		"Manage jobs in the managed Nomad server's default namespace. Run submits an HCL jobspec. Logs selects one allocation and task. Wait succeeds when a batch job completes. Stop deregisters a job and retains its history.",
		"job run render.nomad.hcl", "non_idempotent", []schemaArg{
			{Name: "ACTION", Type: "string", Required: true, Enum: []string{"run", "ls", "logs", "wait", "stop"}, Description: "job operation"},
			{Name: "FILE", Type: "path", Description: "local HCL jobspec for run"},
			{Name: "ID", Type: "string", Description: "exact Nomad job ID for logs, wait or stop"},
			{Name: "--follow", Short: "-f", Type: "boolean", Description: "follow the selected task's logs"},
			{Name: "--stderr", Type: "boolean", Description: "read stderr"},
			{Name: "--alloc", Type: "string", Description: "select a full allocation UUID"},
			{Name: "--task", Type: "string", Description: "select a task by name"},
		}, optStr("id"), optStr("status"), optStr("evaluation_id"), schemaField{Name: "jobs", Type: "array", Nullable: true, Items: &schemaItems{Type: "object", Fields: []schemaField{str("id"), str("type"), str("status")}}})
}

var nomadJobID = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)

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

func (a *App) job(ctx context.Context, args []string) error {
	action := first(args)
	var operands []string
	switch action {
	case "run", "ls", "wait", "stop":
		var err error
		if operands, err = a.noFlags("job", args[1:]); err != nil {
			return err
		}
	}
	switch action {
	case "logs":
		if a.json {
			return usageErrf("job logs requires text output")
		}
		operands = args[1:] // jobLogs parses its flags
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
		return usageErrf("expected job run, ls, logs, wait or stop")
	}
	return a.managedJob(ctx, action, operands)
}

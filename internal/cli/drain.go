package cli

import "context"

func init() {
	addCommand((*App).drainWorker, "drain ID", "Request a graceful drain of a verified managed Nomad worker. Leaves the machine running and returns while allocations migrate.", "drain worker", "idempotent", []schemaArg{{Name: "ID", Type: "string", Required: true, Description: "managed Nomad session ID or name"}}, str("id"), str("node_id"))
}

func (a *App) drainWorker(ctx context.Context, args []string) error {
	if len(args) != 1 || args[0] == "" {
		return usageErrf("drain requires a managed Nomad session ID or name")
	}
	return a.drainNomad(ctx, args[0])
}

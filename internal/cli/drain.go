package cli

import (
	"context"

	"github.com/maci0/sortie/internal/session"
)

func init() {
	addCommand((*App).drainWorker, "drain ID", "Request a graceful drain of a verified managed Nomad worker. Leaves the machine running and returns while allocations migrate.", "drain worker", "idempotent", []schemaArg{{Name: "ID", Type: "string", Required: true, Description: "managed Nomad session ID or name"}}, str("id"), str("node_id"))
}

func (a *App) drainWorker(ctx context.Context, args []string) error {
	if len(args) != 1 {
		return usageErrf("drain requires a managed Nomad session ID or name")
	}
	if args[0] == "" {
		return errEmptyID
	}
	if !session.ValidID(args[0]) && !session.ValidName(args[0]) {
		return usageErrf("invalid session id or name")
	}
	return a.drainNomad(ctx, args[0])
}

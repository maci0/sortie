package cli

import (
	"context"
	"encoding/json"
)

func init() {
	addCommand((*App).node, "node ls | drain UUID | stats UUID",
		"List managed Nomad nodes, request a graceful drain, or read a node's host metrics and device inventory.",
		"node ls", "idempotent", []schemaArg{
			{Name: "ACTION", Type: "string", Required: true, Enum: []string{"ls", "drain", "stats"}, Description: "node operation"},
			{Name: "UUID", Type: "string", Description: "full Nomad node UUID for drain or stats"},
		}, optStr("node_id"), schemaField{Name: "nodes", Type: "array", Nullable: true, Items: &schemaItems{Type: "object", Fields: []schemaField{
			str("id"), str("name"), str("datacenter"), str("status"), str("scheduling_eligibility"), boolean("drain"),
		}}}, schemaField{Name: "stats", Type: "object", Nullable: true, Fields: []schemaField{
			{Name: "host", Type: "object"},
			{Name: "devices", Type: "array", Nullable: true, Items: &schemaItems{Type: "object"}},
		}})
}

type nodeResult struct {
	ID    *string         `json:"node_id"`
	Nodes []nomadNodeRow  `json:"nodes"`
	Stats *nomadNodeStats `json:"stats"`
}

type nomadNodeRow struct {
	ID                    string `json:"id"`
	Name                  string `json:"name"`
	Datacenter            string `json:"datacenter"`
	Status                string `json:"status"`
	SchedulingEligibility string `json:"scheduling_eligibility"`
	Drain                 bool   `json:"drain"`
}

type nomadNodeStats struct {
	Host    json.RawMessage `json:"host"`
	Devices json.RawMessage `json:"devices"`
}

func (a *App) node(ctx context.Context, args []string) error {
	switch first(args) {
	case "ls":
		if len(args) != 1 {
			return usageErrf("node ls takes no arguments")
		}
	case "drain", "stats":
		if len(args) != 2 || args[1] == "" {
			return usageErrf("node %s requires a full Nomad node UUID", args[0])
		}
	default:
		return usageErrf("expected node ls, drain or stats")
	}
	return a.managedNode(ctx, args[0], args[1:])
}

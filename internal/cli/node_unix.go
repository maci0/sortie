//go:build unix

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

func (a *App) managedNode(ctx context.Context, action string, args []string) error {
	client, _, unlock, err := a.lockManagedNomad(ctx)
	if err != nil {
		return err
	}
	result, err := nomadNodeOperation(ctx, client, action, first(args))
	unlock() // before printing: a blocked pipe must not hold the lock
	if err != nil {
		return err
	}
	if a.json {
		return a.emit(result)
	}
	if result.Stats != nil {
		enc := json.NewEncoder(a.Out)
		enc.SetIndent("", "  ")
		return enc.Encode(result.Stats)
	}
	if result.ID != nil {
		_, err := fmt.Fprintf(a.Out, "Drain requested for %s\n", *result.ID)
		return err
	}
	for _, node := range result.Nodes {
		if _, err := fmt.Fprintf(a.Out, "%q\t%q\t%q\t%q\t%q\tdraining=%t\n", node.ID, node.Name, node.Datacenter, node.Status, node.SchedulingEligibility, node.Drain); err != nil {
			return err
		}
	}
	return nil
}

func nomadNodeOperation(ctx context.Context, client *http.Client, action, id string) (nodeResult, error) {
	var result nodeResult
	if action == "ls" {
		var nodes []struct {
			ID, Name, Datacenter, Status, SchedulingEligibility string
			Drain                                               bool
		}
		if err := nomadReadAPI(ctx, client, "nodes", &nodes); err != nil {
			return result, err
		}
		result.Nodes = make([]nomadNodeRow, 0, len(nodes))
		for _, node := range nodes {
			result.Nodes = append(result.Nodes, nomadNodeRow(node))
		}
		return result, nil
	}
	if !nomadUUID.MatchString(id) {
		return result, errors.New("invalid Nomad node UUID")
	}
	path := "node/" + id
	var node struct {
		ID, Status    string
		DrainStrategy *struct{}
		NodeResources struct{ Devices json.RawMessage }
	}
	if err := nomadReadAPI(ctx, client, path, &node); err != nil {
		return result, err
	}
	if node.ID != id {
		return result, errors.New("Nomad did not return the exact node UUID")
	}
	result.ID = &id
	if action == "drain" {
		if node.Status != "ready" {
			return result, errors.New("Nomad node is not ready")
		}
		if node.DrainStrategy != nil {
			return result, nil
		}
		body := strings.NewReader(`{"DrainSpec":{"Deadline":0,"IgnoreSystemJobs":false}}`)
		return result, nomadAPI(ctx, client, http.MethodPost, path+"/drain", body, nil)
	}
	stats := &nomadNodeStats{Devices: node.NodeResources.Devices}
	query := url.Values{"node_id": {id}}
	if err := nomadReadAPI(ctx, client, "client/stats?"+query.Encode(), &stats.Host); err != nil {
		return result, err
	}
	result.Stats = stats
	return result, nil
}

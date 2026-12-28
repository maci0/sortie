//go:build unix

package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/maci0/sortie/internal/textbound"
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
		if a.outWidth() > 0 {
			return a.printFields(nodeStatsFields(*result.ID, *result.Stats))
		}
		enc := json.NewEncoder(a.Out)
		enc.SetIndent("", "  ")
		return enc.Encode(result.Stats)
	}
	if result.ID != nil {
		_, err := fmt.Fprintf(a.Out, "drain requested for %s\n", *result.ID)
		return err
	}
	if len(result.Nodes) == 0 {
		a.note("no nodes")
		return nil
	}
	t := table{head: []string{"ID", "NAME", "DATACENTER", "STATUS", "SCHEDULING", "DRAINING"}, state: []int{3, 4}, optional: []int{5}, spare: []int{2, 4}}
	for _, node := range result.Nodes {
		draining := ""
		if node.Drain {
			draining = "yes"
		}
		t.add(textbound.SingleLine(node.ID), textbound.SingleLine(node.Name), textbound.SingleLine(node.Datacenter),
			textbound.SingleLine(node.Status), textbound.SingleLine(node.SchedulingEligibility), draining)
	}
	return a.printTable(&t)
}

// nodeStatsFields sums up a node's metrics for a terminal. Nomad omits what it cannot measure.
func nodeStatsFields(id string, stats nomadNodeStats) []field {
	var host struct {
		CPU           []struct{ TotalPercent float64 }
		Memory        struct{ Total, Available uint64 }
		AllocDirStats struct{ Size, Used uint64 }
		Uptime        uint64
	}
	var devices []struct {
		Vendor, Type, Name string
		Instances          []struct{ Healthy bool }
	}
	fields := []field{{"node", id}}
	add := func(name, value string) { fields = append(fields, field{name, value}) }
	if json.Unmarshal(stats.Host, &host) == nil {
		if n := len(host.CPU); n > 0 {
			var sum float64
			for _, cpu := range host.CPU {
				sum += cpu.TotalPercent
			}
			add("cpu", fmt.Sprintf("%.0f%% of %s", sum/float64(n), plural(n, "core")))
		}
		if m := host.Memory; m.Total > 0 {
			add("memory", usedOf((m.Total-min(m.Available, m.Total))/1024, m.Total/1024))
		}
		if d := host.AllocDirStats; d.Size > 0 {
			add("disk", usedOf(d.Used/1024, d.Size/1024))
		}
		if host.Uptime > 0 && host.Uptime < math.MaxInt64/uint64(time.Second) {
			add("up", ageText(time.Duration(host.Uptime)*time.Second))
		}
	}
	if len(stats.Devices) > 0 && json.Unmarshal(stats.Devices, &devices) == nil {
		var list []string
		for _, d := range devices {
			healthy := 0
			for _, i := range d.Instances {
				if i.Healthy {
					healthy++
				}
			}
			list = append(list, fmt.Sprintf("%s/%s/%s (%d of %d healthy)", d.Vendor, d.Type, d.Name, healthy, len(d.Instances)))
		}
		add("devices", cmp.Or(textbound.SingleLine(strings.Join(list, ", ")), "none"))
	}
	return fields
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
		return result, nomadMissing(err, "no Nomad node %s (see sortie node ls)", id)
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

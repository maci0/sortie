//go:build unix

package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
)

func TestNodeNomadOperations(t *testing.T) {
	const id = "00000000-1111-2222-3333-444444444444"
	tests := []struct {
		action, nodeDetails string
		wantPost            bool
	}{
		{"ls", "", false},
		{"drain", `"Status":"ready"`, true},
		{"drain", `"Status":"ready","DrainStrategy":{}`, false},
		{"stats", `"Status":"ready","NodeResources":{"Devices":[{"Name":"gpu"}]}`, false},
	}
	for _, tc := range tests {
		t.Run(tc.action, func(t *testing.T) {
			posted := false
			client := &http.Client{Transport: nomadTestTransport(func(r *http.Request) (string, error) {
				switch r.Method + " " + r.URL.Path {
				case "GET /v1/nodes":
					return `[{"ID":"` + id + `","SchedulingEligibility":"eligible"}]`, nil
				case "GET /v1/node/" + id:
					return `{"ID":"` + id + `",` + tc.nodeDetails + `}`, nil
				case "GET /v1/client/stats":
					if r.URL.Query().Get("node_id") != id {
						t.Fatal(r.URL)
					}
					return `{"Memory":{"Used":10}}`, nil
				case "POST /v1/node/" + id + "/drain":
					posted = true
					body, err := io.ReadAll(r.Body)
					if err != nil || !strings.Contains(string(body), `"Deadline":0`) {
						t.Fatalf("drain body=%q err=%v", body, err)
					}
					return "{}", nil
				default:
					t.Fatalf("unexpected node request: %s %s", r.Method, r.URL)
					return "", nil
				}
			})}
			result, err := nomadNodeOperation(t.Context(), client, tc.action, id)
			if err != nil || posted != tc.wantPost {
				t.Fatalf("result=%+v posted=%t err=%v", result, posted, err)
			}
			switch tc.action {
			case "ls":
				if len(result.Nodes) != 1 || result.Nodes[0].SchedulingEligibility != "eligible" {
					t.Fatal(result.Nodes)
				}
			case "stats":
				if result.Stats == nil || string(result.Stats.Host) != `{"Memory":{"Used":10}}` || string(result.Stats.Devices) != `[{"Name":"gpu"}]` {
					t.Fatal(result.Stats)
				}
			}
		})
	}
}

func TestNodeStatsFields(t *testing.T) {
	stats := nomadNodeStats{
		Host:    json.RawMessage(`{"CPU":[{"TotalPercent":10},{"TotalPercent":30}],"Memory":{"Total":4294967296,"Available":1073741824},"AllocDirStats":{"Size":2199023255552,"Used":1099511627776},"Uptime":7200}`),
		Devices: json.RawMessage(`[{"Vendor":"nvidia","Type":"gpu","Name":"RTX 4090","Instances":[{"Healthy":true},{"Healthy":false}]}]`),
	}
	want := []field{{"node", "n1"}, {"cpu", "20% of 2 cores"}, {"memory", "3.0/4.0 GiB"}, {"disk", "1.0/2.0 TiB"}, {"up", "2h0m"}, {"devices", "nvidia/gpu/RTX 4090 (1 of 2 healthy)"}}
	if got := nodeStatsFields("n1", stats); !slices.Equal(got, want) {
		t.Errorf("fields %q, want %q", got, want)
	}
	want = []field{{"node", "n1"}, {"devices", "none"}}
	if got := nodeStatsFields("n1", nomadNodeStats{Host: json.RawMessage(`{}`), Devices: json.RawMessage(`null`)}); !slices.Equal(got, want) {
		t.Errorf("fields without metrics %q, want %q", got, want)
	}
}

package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/maci0/sortie/internal/backend"
	"github.com/maci0/sortie/internal/session"
)

func TestHistoryJSONTimeline(t *testing.T) {
	var out bytes.Buffer
	app := &App{Out: &out, Err: &bytes.Buffer{}, Store: session.Store{Dir: t.TempDir()}, json: true}
	target := &session.Session{ID: "20261211-122115", Backend: "ssh", Profile: "shell"}
	other := &session.Session{ID: "20261211-130000", Backend: "ssh", Profile: "shell"}
	code := 7
	app.record(other, "started", nil)
	app.record(target, "exited", &code)

	if err := app.dispatch(t.Context(), []string{"history", target.ID}); err != nil {
		t.Fatal(err)
	}
	var result struct {
		Items []event `json:"items"`
	}
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 1 || result.Items[0].ID != target.ID || result.Items[0].Action != "exited" ||
		result.Items[0].Code == nil || *result.Items[0].Code != code {
		t.Fatalf("history response = %s", out.Bytes())
	}
}

func TestHistoryRunPodUsageSchemaAndControlValidation(t *testing.T) {
	dir := t.TempDir()
	var out, errb bytes.Buffer
	app := &App{Out: &out, Err: &errb, Store: session.Store{Dir: dir}, json: true}
	s := &session.Session{ID: "20261215-120000", Backend: "runpod", Profile: "shell"}
	bal := 18.5
	app.recordUsage(s, backend.Usage{
		Source:            "runpod-billing",
		CostUSD:           0.88,
		CostPerHour:       0.44,
		BilledSeconds:     7200,
		GPUCostUSD:        0.80,
		DiskCostUSD:       0.08,
		GPU:               "NVIDIA GeForce RTX 4090",
		GPUCount:          1,
		AccountBalanceUSD: &bal,
	})

	// Write a corrupted event with control chars in usage.gpu; history must skip it with a warning.
	bad := `{"time":"2026-12-15T12:05:00Z","id":"20261215-120000","action":"usage","backend":"runpod","profile":"shell","usage":{"source":"runpod-billing","gpu":"bad\u001b[31mgpu"}}`
	if err := os.WriteFile(filepath.Join(dir, "events", "20261215T120500.000000000-bad.json"), []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := app.dispatch(t.Context(), []string{"history", s.ID}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(errb.String(), "warning: skipped invalid event record") {
		t.Fatalf("expected warning for control chars in usage.gpu, stderr = %q", errb.String())
	}
	var result struct {
		Items []event `json:"items"`
	}
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 1 || result.Items[0].Usage == nil || result.Items[0].Usage.CostUSD != 0.88 || result.Items[0].Usage.GPU != "NVIDIA GeForce RTX 4090" {
		t.Fatalf("history items = %+v", result.Items)
	}

	// Verify both history and events schema declare all RunPod cost fields under usage.
	for _, cmd := range []string{"history", "events"} {
		sc := schemaFor(t, cmd)
		var fields []schemaField
		if cmd == "history" {
			fields = sc.OutputFields[0].Items.Fields
		} else {
			fields = sc.OutputFields
		}
		var usageFieldNames []string
		for _, f := range fields {
			if f.Name == "usage" {
				usageFieldNames = fieldNames(f.Fields)
			}
		}
		for _, want := range []string{"cost_usd", "cost_per_hour", "billed_seconds", "gpu_cost_usd", "disk_cost_usd", "gpu", "gpu_count", "account_balance_usd"} {
			if !slices.Contains(usageFieldNames, want) {
				t.Errorf("%s usage schema missing %q: %v", cmd, want, usageFieldNames)
			}
		}
	}
}

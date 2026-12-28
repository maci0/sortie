package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/maci0/sortie/internal/backend"
	"github.com/maci0/sortie/internal/session"
)

func stubFetchRunPodGPUs(t *testing.T, fn func(context.Context, backend.GPUCatalogOptions) ([]backend.RunPodGPU, string, error)) {
	t.Helper()
	old := fetchRunPodGPUs
	fetchRunPodGPUs = fn
	t.Cleanup(func() { fetchRunPodGPUs = old })
}

func sampleRunPodCatalog() []backend.RunPodGPU {
	return []backend.RunPodGPU{
		{
			ID:                 "NVIDIA GeForce RTX 4090",
			DisplayName:        "RTX 4090",
			Manufacturer:       "NVIDIA",
			VRAMGB:             24,
			SecureAvailable:    true,
			CommunityAvailable: true,
			SecurePrice:        0.59,
			CommunityPrice:     0.34,
			MaxSecureCount:     8,
			MaxCommunityCount:  4,
			Availability:       "HIGH",
		},
		{
			ID:                 "NVIDIA A100-SXM4-80GB",
			DisplayName:        "A100 SXM",
			Manufacturer:       "NVIDIA",
			VRAMGB:             80,
			SecureAvailable:    true,
			CommunityAvailable: false,
			SecurePrice:        1.89,
			MaxSecureCount:     8,
			Availability:       "MEDIUM",
		},
		{
			ID:                 "NVIDIA H100 80GB HBM3",
			DisplayName:        "H100 SXM",
			Manufacturer:       "NVIDIA",
			VRAMGB:             80,
			SecureAvailable:    true,
			CommunityAvailable: false,
			SecurePrice:        2.99,
			MaxSecureCount:     8,
			Availability:       "NONE",
		},
		{
			ID:                 "Custom Mystery GPU",
			DisplayName:        "Mystery 32G",
			Manufacturer:       "Other",
			VRAMGB:             32,
			SecureAvailable:    true,
			CommunityAvailable: true,
			SecurePrice:        0.80,
			CommunityPrice:     0.50,
			MaxSecureCount:     2,
			MaxCommunityCount:  2,
			Availability:       "LOW",
		},
	}
}

func TestGPUsJSONMatchesSchemaAndMetrics(t *testing.T) {
	var seenOpts backend.GPUCatalogOptions
	stubFetchRunPodGPUs(t, func(_ context.Context, opts backend.GPUCatalogOptions) ([]backend.RunPodGPU, string, error) {
		seenOpts = opts
		return sampleRunPodCatalog(), "runpod-v2", nil
	})

	out, stderr, code := runJSON(t, session.Store{Dir: t.TempDir()}, "-o", "json", "gpus", "--count", "2", "--cloud", "secure")
	if code != 0 || stderr != "" {
		t.Fatalf("gpus: exit %d stdout %q stderr %q", code, out, stderr)
	}
	if seenOpts.Count != 2 || seenOpts.Cloud != "secure" {
		t.Fatalf("catalog opts = %+v, want count=2 cloud=secure", seenOpts)
	}

	var doc map[string]json.RawMessage
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("gpus JSON %q: %v", out, err)
	}
	schema := schemaFor(t, "gpus")
	if got, want := keys(doc), fieldNames(schema.OutputFields); !slices.Equal(got, want) {
		t.Fatalf("gpus fields %v, schema declares %v", got, want)
	}

	var rawItems []map[string]json.RawMessage
	if err := json.Unmarshal(doc["items"], &rawItems); err != nil || len(rawItems) == 0 {
		t.Fatalf("gpus items = %s, err = %v", doc["items"], err)
	}
	var itemSchemaFields []schemaField
	for _, f := range schema.OutputFields {
		if f.Name == "items" && f.Items != nil {
			itemSchemaFields = f.Items.Fields
		}
	}
	wantItemKeys := fieldNames(itemSchemaFields)
	for i, row := range rawItems {
		if got := keys(row); !slices.Equal(got, wantItemKeys) {
			t.Fatalf("gpus item[%d] fields %v, schema declares %v", i, got, wantItemKeys)
		}
	}

	var parsed gpuOutput
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed.Source != "runpod-v2" || parsed.Workload != "tflops" || parsed.Sort != "value" || parsed.Count != 2 || parsed.SpecNote == "" {
		t.Fatalf("gpus header = %+v", parsed)
	}
	for _, it := range parsed.Items {
		if it.Cloud != "secure" || it.Count != 2 {
			t.Fatalf("item cloud/count = %+v", it)
		}
		if it.ID == "NVIDIA GeForce RTX 4090" && (it.MaxCount != 8 || !it.SpecKnown || it.TotalPricePerHour != 1.18) {
			t.Fatalf("4090 item = %+v", it)
		}
		if it.ID == "Custom Mystery GPU" && (it.SpecKnown || it.FP16TFLOPS != 0 || it.MaxCount != 2) {
			t.Fatalf("mystery item = %+v", it)
		}
	}
}

func TestGPUsFiltersSortsWorkloadsAndTextTable(t *testing.T) {
	stubFetchRunPodGPUs(t, func(_ context.Context, _ backend.GPUCatalogOptions) ([]backend.RunPodGPU, string, error) {
		return sampleRunPodCatalog(), "runpod-graphql", nil
	})

	runText := func(args ...string) (string, string, error) {
		t.Helper()
		var out, errb bytes.Buffer
		a := &App{Out: &out, Err: &errb, Store: session.Store{Dir: t.TempDir()}}
		err := a.dispatch(t.Context(), append([]string{"gpus"}, args...))
		return out.String(), errb.String(), err
	}

	// Text table includes headers, dashes for unknown specs, and source/workload footer.
	stdout, stderr, err := runText("--workload", "llm", "--sort", "price")
	if err != nil || stderr != "" {
		t.Fatalf("text gpus: err=%v stderr=%q", err, stderr)
	}
	for _, want := range []string{"GPU", "CLOUD", "STOCK", "VRAM", "$/HR", "TFLOPS", "TFLOPS/$", "BLENDER/$", "GB/S/$", "SCORE", "RTX 4090", "Mystery 32G", "Source: runpod-graphql  |  Workload: llm  |  Sort: price"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("text output missing %q:\n%s", want, stdout)
		}
	}
	// Mystery 32G has unknown specs and renders '-' for TFLOPS/$ and GB/S/$.
	for line := range strings.SplitSeq(stdout, "\n") {
		if strings.Contains(line, "Mystery 32G") && strings.Count(line, " - ") < 1 && !strings.Contains(line, "  -  ") {
			t.Errorf("unknown GPU row should show '-': %q", line)
		}
	}

	// --available filters out H100 (availability=NONE), --min-vram=48 filters out 4090/Mystery, --limit=1 caps rows.
	var jsonOut bytes.Buffer
	a := &App{Out: &jsonOut, Err: &bytes.Buffer{}, Store: session.Store{Dir: t.TempDir()}, json: true}
	if err := a.dispatch(t.Context(), []string{"gpus", "--available", "--min-vram", "48", "--max-price", "2.00", "--workload", "vram", "--sort", "vram-per-dollar", "--limit", "1"}); err != nil {
		t.Fatal(err)
	}
	var got gpuOutput
	if err := json.Unmarshal(jsonOut.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Items) != 1 || got.Items[0].ID != "NVIDIA A100-SXM4-80GB" {
		t.Fatalf("filtered items = %+v, want only A100 SXM", got.Items)
	}

	// Empty match prints note to stderr in text mode and empty array in JSON mode.
	stdout, stderr, err = runText("--min-vram", "512")
	if err != nil || stdout != "" || !strings.Contains(stderr, "no matching GPUs") {
		t.Fatalf("empty text match: out=%q err=%q rv=%v", stdout, stderr, err)
	}
	jsonOut.Reset()
	if err := a.dispatch(t.Context(), []string{"gpus", "--min-vram", "512"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(jsonOut.String(), `"items":[]`) {
		t.Fatalf("empty JSON match should emit items:[], got %s", jsonOut.String())
	}
}

func TestGPUsValidationAndHelp(t *testing.T) {
	stubFetchRunPodGPUs(t, func(_ context.Context, _ backend.GPUCatalogOptions) ([]backend.RunPodGPU, string, error) {
		return sampleRunPodCatalog(), "runpod-graphql", nil
	})

	cases := []struct {
		args []string
		want string
	}{
		{[]string{"gpus", "extra"}, "gpus takes no arguments"},
		{[]string{"gpus", "--cloud", "secr"}, `did you mean "secure"?`},
		{[]string{"gpus", "--count", "0"}, "--count expects an integer from 1 to 8"},
		{[]string{"gpus", "--count", "9"}, "--count expects an integer from 1 to 8"},
		{[]string{"gpus", "--min-vram", "-1"}, "--min-vram expects a nonnegative integer"},
		{[]string{"gpus", "--max-price", "-0.5"}, "--max-price expects a finite nonnegative number"},
		{[]string{"gpus", "--max-price", "-0"}, "--max-price expects a finite nonnegative number"},
		{[]string{"gpus", "--max-price", "NaN"}, "--max-price expects a finite nonnegative number"},
		{[]string{"gpus", "--max-price", "Inf"}, "--max-price expects a finite nonnegative number"},
		{[]string{"gpus", "--workload", "trainin"}, `did you mean "training"?`},
		{[]string{"gpus", "--sort", "pric"}, `did you mean "price"?`},
		{[]string{"gpus", "--limit", "-2"}, "--limit expects a nonnegative integer"},
	}
	for _, tc := range cases {
		var out, errb bytes.Buffer
		a := &App{Out: &out, Err: &errb, Store: session.Store{Dir: t.TempDir()}}
		err := a.dispatch(t.Context(), tc.args)
		if !errors.As(err, new(usageError)) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%v = %v, want usageError containing %q", tc.args, err, tc.want)
		}
	}

	// Verify --help formatting: no bare =VALUE, <=100 cols per non-Usage line, no repeated default.
	var out, errb bytes.Buffer
	a := &App{Out: &out, Err: &errb, Store: session.Store{Dir: t.TempDir()}}
	if err := a.dispatch(t.Context(), []string{"gpus", "--help"}); err != nil {
		t.Fatalf("gpus --help: %v", err)
	}
	help := out.String()
	if !strings.Contains(help, "Usage: sortie gpus ") {
		t.Fatalf("gpus --help missing usage:\n%s", help)
	}
	if bareValue.FindString(help) != "" {
		t.Fatalf("gpus --help contains bare =VALUE:\n%s", help)
	}
	for line := range strings.SplitSeq(help, "\n") {
		if len(line) > 100 && !strings.HasPrefix(line, "Usage: ") {
			t.Errorf("gpus --help line >100 cols (%d): %s", len(line), line)
		}
		if strings.Count(line, "default ") > 1 {
			t.Errorf("gpus --help line repeats default: %s", line)
		}
	}
}

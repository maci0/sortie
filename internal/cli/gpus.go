package cli

import (
	"cmp"
	"context"
	"flag"
	"fmt"
	"math"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/maci0/sortie/internal/backend"
	"github.com/maci0/sortie/internal/textbound"
)

// fetchRunPodGPUs loads the RunPod GPU catalog; tests replace it.
var fetchRunPodGPUs = backend.FetchRunPodGPUs

const gpuSpecNote = "FP16/FP32 TFLOPS and memory bandwidth from manufacturer specs; blender_score from Blender OpenData Cycles medians; value_score is 0-100 per workload."

var (
	gpuClouds    = []string{"all", "secure", "community"}
	gpuWorkloads = []string{"tflops", "blender", "fp32", "llm", "training", "balanced", "vram"}
	gpuSorts     = []string{"value", "price", "vram", "vram-per-dollar", "tflops-per-dollar", "fp32-per-dollar", "bw-per-dollar", "blender-per-dollar"}
)

func init() {
	gpuItemFields := []schemaField{
		str("id"),
		str("name"),
		str("manufacturer"),
		str("arch"),
		str("cloud"),
		str("availability"),
		integer("vram_gb"),
		integer("count"),
		{Name: "price_per_hour", Type: "number"},
		{Name: "total_price_per_hour", Type: "number"},
		{Name: "vram_per_dollar", Type: "number"},
		{Name: "fp16_tflops", Type: "number"},
		{Name: "tflops_per_dollar", Type: "number"},
		{Name: "fp32_tflops", Type: "number"},
		{Name: "fp32_per_dollar", Type: "number"},
		{Name: "mem_bandwidth_gbs", Type: "number"},
		{Name: "bandwidth_per_dollar", Type: "number"},
		{Name: "blender_score", Type: "number"},
		{Name: "blender_per_dollar", Type: "number"},
		{Name: "value_score", Type: "number"},
		boolean("spec_known"),
		integer("max_count"),
	}
	addCommand((*App).gpus,
		"gpus [--cloud TIER] [--count N] [--min-vram GB] [--max-price USD] [--available] [--workload MODE] [--sort KEY] [--limit N]",
		"List RunPod GPUs ranked by performance per dollar (FP16/FP32 TFLOPS/$, Blender OpenData Cycles score/$, memory bandwidth/$, VRAM/$). Uses the public catalog without RUNPOD_API_KEY, or REST v2 when set.",
		"gpus --workload blender --available",
		"read_only",
		[]schemaArg{
			{Name: "--cloud", Type: "string", Value: "TIER", Default: "all", Enum: gpuClouds, Description: "cloud tier: all, secure, or community"},
			{Name: "--count", Type: "integer", Value: "N", Default: 1, Description: "GPU count per pod, 1-8"},
			{Name: "--min-vram", Type: "integer", Value: "GB", Default: 0, Description: "minimum per-GPU VRAM in GB"},
			{Name: "--max-price", Type: "number", Value: "USD", Default: 0, Description: "maximum hourly USD for count GPUs, 0 disables"},
			{Name: "--available", Type: "boolean", Description: "only GPUs with non-NONE availability"},
			{Name: "--workload", Type: "string", Value: "MODE", Default: "tflops", Enum: gpuWorkloads, Description: "ranking preset: tflops, blender, fp32, llm, training, balanced, or vram"},
			{Name: "--sort", Type: "string", Value: "KEY", Default: "value", Enum: gpuSorts, Description: "sort key: value, price, vram, vram-per-dollar, tflops-per-dollar, fp32-per-dollar, bw-per-dollar, or blender-per-dollar"},
			{Name: "--limit", Type: "integer", Value: "N", Default: 0, Description: "maximum rows to return, 0 shows all"},
		},
		str("source"),
		str("workload"),
		str("sort"),
		integer("count"),
		str("spec_note"),
		schemaField{Name: "items", Type: "array", Items: &schemaItems{Type: "object", Fields: gpuItemFields}},
	)
	schemaCommands[len(schemaCommands)-1].Errors = baseErrors
}

type gpuOutput struct {
	Source   string    `json:"source"`
	Workload string    `json:"workload"`
	Sort     string    `json:"sort"`
	Count    int       `json:"count"`
	SpecNote string    `json:"spec_note"`
	Items    []gpuItem `json:"items"`
}

type gpuItem struct {
	ID                 string  `json:"id"`
	Name               string  `json:"name"`
	Manufacturer       string  `json:"manufacturer"`
	Arch               string  `json:"arch"`
	Cloud              string  `json:"cloud"`
	Availability       string  `json:"availability"`
	VRAMGB             int     `json:"vram_gb"`
	Count              int     `json:"count"`
	PricePerHour       float64 `json:"price_per_hour"`
	TotalPricePerHour  float64 `json:"total_price_per_hour"`
	VRAMPerDollar      float64 `json:"vram_per_dollar"`
	FP16TFLOPS         float64 `json:"fp16_tflops"`
	TFLOPSPerDollar    float64 `json:"tflops_per_dollar"`
	FP32TFLOPS         float64 `json:"fp32_tflops"`
	FP32PerDollar      float64 `json:"fp32_per_dollar"`
	MemBandwidthGBs    float64 `json:"mem_bandwidth_gbs"`
	BandwidthPerDollar float64 `json:"bandwidth_per_dollar"`
	BlenderScore       float64 `json:"blender_score"`
	BlenderPerDollar   float64 `json:"blender_per_dollar"`
	ValueScore         float64 `json:"value_score"`
	SpecKnown          bool    `json:"spec_known"`
	MaxCount           int     `json:"max_count"`
}

func (a *App) gpus(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("gpus", flag.ContinueOnError)
	cloud := fs.String("cloud", "all", "")
	count := fs.Int("count", 1, "")
	minVRAM := fs.Int("min-vram", 0, "")
	maxPrice := fs.Float64("max-price", 0, "")
	available := fs.Bool("available", false, "")
	workload := fs.String("workload", "tflops", "")
	sortKey := fs.String("sort", "value", "")
	limit := fs.Int("limit", 0, "")

	help, err := a.parseNoArgs(fs, args, "gpus takes no arguments")
	if err != nil || help {
		return err
	}

	cloudVal := strings.ToLower(strings.TrimSpace(*cloud))
	if !slices.Contains(gpuClouds, cloudVal) {
		return usageErrf("unknown --cloud tier%s (use %s)", didYouMean(cloudVal, gpuClouds), orList(gpuClouds))
	}
	if *count < 1 || *count > 8 {
		return usageErrf("--count expects an integer from 1 to 8")
	}
	if *minVRAM < 0 {
		return usageErrf("--min-vram expects a nonnegative integer")
	}
	if *maxPrice < 0 || math.IsNaN(*maxPrice) || math.IsInf(*maxPrice, 0) || math.Signbit(*maxPrice) {
		return usageErrf("--max-price expects a finite nonnegative number")
	}
	workloadVal := strings.ToLower(strings.TrimSpace(*workload))
	if !slices.Contains(gpuWorkloads, workloadVal) {
		return usageErrf("unknown --workload mode%s (use %s)", didYouMean(workloadVal, gpuWorkloads), orList(gpuWorkloads))
	}
	sortVal := strings.ToLower(strings.TrimSpace(*sortKey))
	if !slices.Contains(gpuSorts, sortVal) {
		return usageErrf("unknown --sort key%s (use %s)", didYouMean(sortVal, gpuSorts), orList(gpuSorts))
	}
	if *limit < 0 {
		return usageErrf("--limit expects a nonnegative integer")
	}

	catalogCloud := cloudVal
	if catalogCloud == "all" {
		catalogCloud = ""
	}
	catalog, source, err := fetchRunPodGPUs(ctx, backend.GPUCatalogOptions{
		Count: *count,
		Cloud: catalogCloud,
	})
	if err != nil {
		return err
	}

	ranked := backend.RankGPUs(catalog, backend.RankOptions{
		Cloud:         cloudVal,
		Count:         *count,
		MinVRAM:       *minVRAM,
		MaxPrice:      *maxPrice,
		AvailableOnly: *available,
		Workload:      workloadVal,
		Sort:          sortVal,
		Limit:         *limit,
	})

	items := make([]gpuItem, 0, len(ranked))
	for _, r := range ranked {
		maxCount := r.MaxSecureCount
		if r.Cloud == "community" {
			maxCount = r.MaxCommunityCount
		}
		items = append(items, gpuItem{
			ID:                 r.ID,
			Name:               cmp.Or(r.DisplayName, r.ID),
			Manufacturer:       r.Manufacturer,
			Arch:               r.Arch,
			Cloud:              r.Cloud,
			Availability:       r.Availability,
			VRAMGB:             r.VRAMGB,
			Count:              r.Count,
			PricePerHour:       r.PricePerHour,
			TotalPricePerHour:  roundDecimals(r.TotalPricePerHour, 4),
			VRAMPerDollar:      roundDecimals(r.VRAMPerDollar, 2),
			FP16TFLOPS:         r.FP16TFLOPS,
			TFLOPSPerDollar:    roundDecimals(r.TFLOPSPerDollar, 2),
			FP32TFLOPS:         r.FP32TFLOPS,
			FP32PerDollar:      roundDecimals(r.FP32PerDollar, 2),
			MemBandwidthGBs:    r.MemBandwidthGBs,
			BandwidthPerDollar: roundDecimals(r.BandwidthPerDollar, 2),
			BlenderScore:       r.BlenderScore,
			BlenderPerDollar:   roundDecimals(r.BlenderPerDollar, 1),
			ValueScore:         r.ValueScore,
			SpecKnown:          r.SpecKnown,
			MaxCount:           maxCount,
		})
	}

	if a.json {
		return a.emit(gpuOutput{
			Source:   source,
			Workload: workloadVal,
			Sort:     sortVal,
			Count:    *count,
			SpecNote: gpuSpecNote,
			Items:    items,
		})
	}

	if len(items) == 0 {
		a.note("no matching GPUs")
		return nil
	}

	tw := tabwriter.NewWriter(a.Out, 0, 0, 2, ' ', 0)
	if _, err := fmt.Fprintln(tw, "GPU\tCLOUD\tAVAIL\tVRAM\t$/HR\tTFLOPS\tTFLOPS/$\tBLND/$\tGB/S/$\tSCORE"); err != nil {
		return err
	}
	for _, item := range items {
		avail := cmp.Or(textbound.SingleLine(item.Availability), "-")
		vram := fmt.Sprintf("%dGB", item.VRAMGB)
		if item.Count > 1 {
			vram = fmt.Sprintf("%dx%dGB", item.Count, item.VRAMGB)
		}
		tflopsRaw := "-"
		tflops := "-"
		blnd := "-"
		bw := "-"
		if item.SpecKnown {
			if item.FP16TFLOPS > 0 {
				tflopsRaw = fmt.Sprintf("%.0f", item.FP16TFLOPS)
				tflops = fmt.Sprintf("%.1f", item.TFLOPSPerDollar)
			}
			if item.BlenderPerDollar > 0 {
				blnd = fmt.Sprintf("%.0f", item.BlenderPerDollar)
			}
			if item.BandwidthPerDollar > 0 {
				bw = fmt.Sprintf("%.0f", item.BandwidthPerDollar)
			}
		}
		if _, err := fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t$%.2f\t%s\t%s\t%s\t%s\t%.1f\n",
			textbound.SingleLine(item.Name),
			textbound.SingleLine(item.Cloud),
			avail,
			vram,
			item.TotalPricePerHour,
			tflopsRaw,
			tflops,
			blnd,
			bw,
			item.ValueScore,
		); err != nil {
			return err
		}
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	_, err = fmt.Fprintf(a.Out, "\nSource: %s | Workload: %s | Sort: %s\n", textbound.SingleLine(source), workloadVal, sortVal)
	return err
}

func roundDecimals(v float64, places int) float64 {
	scale := math.Pow10(places)
	return math.Round(v*scale) / scale
}

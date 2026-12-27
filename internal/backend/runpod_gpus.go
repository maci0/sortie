package backend

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/maci0/sortie/internal/httpguard"
	"github.com/maci0/sortie/internal/textbound"
)

// Package-level endpoints; overridden only in tests.
var (
	runpodAPIBase    = "https://api.runpod.io"
	runpodGraphQLURL = "https://api.runpod.io/graphql"
)

const (
	maxRunPodRespBytes = 8 << 20
	runpodHTTPTimeout  = 30 * time.Second
)

// RunPodGPU is a normalized GPU entry from RunPod's REST v2 catalog or public GraphQL API.
type RunPodGPU struct {
	ID                 string   `json:"id"`
	DisplayName        string   `json:"display_name"`
	Manufacturer       string   `json:"manufacturer,omitempty"`
	VRAMGB             int      `json:"vram_gb"`
	SecureAvailable    bool     `json:"secure_available"`
	CommunityAvailable bool     `json:"community_available"`
	SecurePrice        float64  `json:"secure_price,omitempty"`
	CommunityPrice     float64  `json:"community_price,omitempty"`
	MaxSecureCount     int      `json:"max_secure_count,omitempty"`
	MaxCommunityCount  int      `json:"max_community_count,omitempty"`
	Availability       string   `json:"availability,omitempty"`
	MinVCPU            int      `json:"min_vcpu,omitempty"`
	MinRAMGB           int      `json:"min_ram_gb,omitempty"`
	DataCenters        []string `json:"data_centers,omitempty"`
	CUDAVersions       []string `json:"cuda_versions,omitempty"`
}

// GPUCatalogOptions filters a RunPod GPU catalog request.
type GPUCatalogOptions struct {
	Count         int
	Cloud         string // "", "secure", "community"
	MinCUDA       string
	MinVCPUPerGPU int
	MinRAMPerGPU  int
}

// RankOptions filters, scores, and sorts RunPod GPUs.
type RankOptions struct {
	Cloud         string  // "all" (default), "secure", "community"
	Count         int     // default 1
	MinVRAM       int     // minimum per-GPU VRAM in GB
	MaxPrice      float64 // maximum hourly cost (USD) for Count GPUs
	AvailableOnly bool
	Workload      string // "tflops" (default), "blender", "fp32", "llm", "training", "balanced", "vram"
	Sort          string // "value" (default), "price", "vram", "vram-per-dollar", "tflops-per-dollar", "fp32-per-dollar", "bw-per-dollar", "blender-per-dollar"
	Limit         int
}

// RankedGPU pairs a catalog GPU with computed value metrics for a chosen cloud tier and count.
type RankedGPU struct {
	RunPodGPU
	Cloud              string  `json:"cloud"`
	Count              int     `json:"count"`
	PricePerHour       float64 `json:"price_per_hour"`
	TotalPricePerHour  float64 `json:"total_price_per_hour"`
	VRAMPerDollar      float64 `json:"vram_per_dollar"`
	FP16TFLOPS         float64 `json:"fp16_tflops,omitempty"`
	TFLOPSPerDollar    float64 `json:"tflops_per_dollar,omitempty"`
	FP32TFLOPS         float64 `json:"fp32_tflops,omitempty"`
	FP32PerDollar      float64 `json:"fp32_per_dollar,omitempty"`
	MemBandwidthGBs    float64 `json:"mem_bandwidth_gbs,omitempty"`
	BandwidthPerDollar float64 `json:"bandwidth_per_dollar,omitempty"`
	BlenderScore       float64 `json:"blender_score,omitempty"`
	BlenderPerDollar   float64 `json:"blender_per_dollar,omitempty"`
	Arch               string  `json:"arch,omitempty"`
	SpecKnown          bool    `json:"spec_known"`
	ValueScore         float64 `json:"value_score"`
}

func newRunPodHTTPClient() *http.Client {
	return &http.Client{
		Timeout:       runpodHTTPTimeout,
		CheckRedirect: httpguard.SameHost("RunPod API", nil),
	}
}

// FetchRunPodGPUs fetches the RunPod GPU catalog. When RUNPOD_API_KEY is set,
// it uses REST v2 (/v2/catalog/gpus) and returns source "runpod-v2"; otherwise
// it queries the public GraphQL endpoint and returns source "runpod-graphql".
func FetchRunPodGPUs(ctx context.Context, opts GPUCatalogOptions) ([]RunPodGPU, string, error) {
	count := opts.Count
	if count <= 0 {
		count = 1
	}
	opts.Count = count
	if key := runpodAPIKey(); key != "" {
		gpus, err := fetchRunPodGPUsV2(ctx, key, opts)
		if err != nil {
			return nil, "", err
		}
		return gpus, "runpod-v2", nil
	}
	gpus, err := fetchRunPodGPUsGraphQL(ctx, opts)
	if err != nil {
		return nil, "", err
	}
	return gpus, "runpod-graphql", nil
}

type v2CatalogGPU struct {
	ID                     string          `json:"id"`
	Name                   string          `json:"name"`
	DisplayName            string          `json:"displayName"`
	Manufacturer           string          `json:"manufacturer"`
	Memory                 int             `json:"memory"`
	MemoryInGb             int             `json:"memoryInGb"`
	Secure                 *bool           `json:"secure"`
	Community              *bool           `json:"community"`
	SecureCloud            *bool           `json:"secureCloud"`
	CommunityCloud         *bool           `json:"communityCloud"`
	SecurePrice            float64         `json:"securePrice"`
	CommunityPrice         float64         `json:"communityPrice"`
	SecurePricePerGpuHr    float64         `json:"securePricePerGpuHr"`
	CommunityPricePerGpuHr float64         `json:"communityPricePerGpuHr"`
	Price                  *v2CatalogPrice `json:"price"`
	Pricing                *v2CatalogPrice `json:"pricing"`
	MaxCount               *v2CatalogCount `json:"maxCount"`
	MaxSecureCount         int             `json:"maxSecureCount"`
	MaxCommunityCount      int             `json:"maxCommunityCount"`
	Availability           string          `json:"availability"`
	StockStatus            string          `json:"stockStatus"`
	MinVCPU                int             `json:"minVcpu"`
	MinVCPUCount           int             `json:"minVcpuCount"`
	MinRAMGB               int             `json:"minRam"`
	MinMemory              int             `json:"minMemory"`
	DataCenters            json.RawMessage `json:"dataCenters"`
	CUDAVersions           json.RawMessage `json:"cudaVersions"`
}

type v2CatalogPrice struct {
	Secure    float64 `json:"secure"`
	Community float64 `json:"community"`
}

type v2CatalogCount struct {
	Secure    int `json:"secure"`
	Community int `json:"community"`
}

func fetchRunPodGPUsV2(ctx context.Context, apiKey string, opts GPUCatalogOptions) ([]RunPodGPU, error) {
	q := url.Values{}
	q.Set("include", "AVAILABILITY")
	q.Set("product", "POD")
	q.Set("count", strconv.Itoa(opts.Count))
	switch strings.ToLower(strings.TrimSpace(opts.Cloud)) {
	case "secure":
		q.Set("cloud", "SECURE")
	case "community":
		q.Set("cloud", "COMMUNITY")
	}
	if cuda := strings.TrimSpace(opts.MinCUDA); cuda != "" {
		q.Set("minCudaVersion", cuda)
	}
	if opts.MinVCPUPerGPU > 0 {
		q.Set("minVcpuCountPerGpu", strconv.Itoa(opts.MinVCPUPerGPU))
	}
	if opts.MinRAMPerGPU > 0 {
		q.Set("minRamPerGpu", strconv.Itoa(opts.MinRAMPerGPU))
	}

	endpoint := strings.TrimRight(runpodAPIBase, "/") + "/v2/catalog/gpus?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("runpod catalog request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Accept", "application/json")

	resp, err := newRunPodHTTPClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("runpod catalog: %w", redactRunPodErr(err, apiKey))
	}
	defer resp.Body.Close()

	body, err := readRunPodBody(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("runpod catalog read: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("runpod catalog HTTP %d: %s", resp.StatusCode, runpodHTTPErrDetail(body, apiKey))
	}

	raw, err := decodeV2CatalogList(body)
	if err != nil {
		return nil, fmt.Errorf("runpod catalog decode: %w", err)
	}

	out := make([]RunPodGPU, 0, len(raw))
	for _, item := range raw {
		if item.ID == "" {
			continue
		}
		secPrice := item.SecurePricePerGpuHr
		if secPrice == 0 {
			secPrice = item.SecurePrice
		}
		commPrice := item.CommunityPricePerGpuHr
		if commPrice == 0 {
			commPrice = item.CommunityPrice
		}
		if item.Price != nil {
			if item.Price.Secure > 0 {
				secPrice = item.Price.Secure
			}
			if item.Price.Community > 0 {
				commPrice = item.Price.Community
			}
		}
		if item.Pricing != nil {
			if item.Pricing.Secure > 0 {
				secPrice = item.Pricing.Secure
			}
			if item.Pricing.Community > 0 {
				commPrice = item.Pricing.Community
			}
		}

		secAvail := firstBoolPtr(item.Secure, item.SecureCloud, secPrice > 0)
		commAvail := firstBoolPtr(item.Community, item.CommunityCloud, commPrice > 0)

		maxSec, maxComm := item.MaxSecureCount, item.MaxCommunityCount
		if item.MaxCount != nil {
			if item.MaxCount.Secure > 0 {
				maxSec = item.MaxCount.Secure
			}
			if item.MaxCount.Community > 0 {
				maxComm = item.MaxCount.Community
			}
		}

		vram := item.Memory
		if vram == 0 {
			vram = item.MemoryInGb
		}
		minRAM := item.MinRAMGB
		if minRAM == 0 {
			minRAM = item.MinMemory
		}

		dcs := parseDataCenters(item.DataCenters)
		cudas := parseCUDAVersions(item.CUDAVersions)
		avail := normalizeAvailability(cmp.Or(item.Availability, item.StockStatus))
		mfr := item.Manufacturer
		if mfr == "" {
			mfr = inferManufacturer(item.ID)
		}
		out = append(out, RunPodGPU{
			ID:                 item.ID,
			DisplayName:        cmp.Or(item.DisplayName, item.Name, item.ID),
			Manufacturer:       mfr,
			VRAMGB:             vram,
			SecureAvailable:    secAvail,
			CommunityAvailable: commAvail,
			SecurePrice:        secPrice,
			CommunityPrice:     commPrice,
			MaxSecureCount:     maxSec,
			MaxCommunityCount:  maxComm,
			Availability:       avail,
			MinVCPU:            cmp.Or(item.MinVCPUCount, item.MinVCPU),
			MinRAMGB:           minRAM,
			DataCenters:        dcs,
			CUDAVersions:       cudas,
		})
	}
	return out, nil
}

func decodeV2CatalogList(body []byte) ([]v2CatalogGPU, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return nil, nil
	}
	if trimmed[0] == '[' {
		var list []v2CatalogGPU
		if err := json.Unmarshal(trimmed, &list); err != nil {
			return nil, err
		}
		return list, nil
	}
	var env struct {
		GPUs []v2CatalogGPU `json:"gpus"`
		Data []v2CatalogGPU `json:"data"`
	}
	if err := json.Unmarshal(trimmed, &env); err != nil {
		return nil, err
	}
	if env.GPUs != nil {
		return env.GPUs, nil
	}
	return env.Data, nil
}

func firstBoolPtr(a, b *bool, fallback bool) bool {
	if a != nil {
		return *a
	}
	if b != nil {
		return *b
	}
	return fallback
}

func parseDataCenters(raw json.RawMessage) []string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	var strs []string
	if err := json.Unmarshal(trimmed, &strs); err == nil {
		return strs
	}
	var objs []struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(trimmed, &objs); err == nil {
		out := make([]string, 0, len(objs))
		for _, o := range objs {
			if o.ID != "" {
				out = append(out, o.ID)
			}
		}
		return out
	}
	return nil
}

func parseCUDAVersions(raw json.RawMessage) []string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	var strs []string
	if err := json.Unmarshal(trimmed, &strs); err == nil {
		return strs
	}
	var objs []struct {
		Version   string `json:"version"`
		Available *bool  `json:"available"`
	}
	if err := json.Unmarshal(trimmed, &objs); err == nil {
		out := make([]string, 0, len(objs))
		for _, o := range objs {
			if o.Version != "" && (o.Available == nil || *o.Available) {
				out = append(out, o.Version)
			}
		}
		return out
	}
	return nil
}

func fetchRunPodGPUsGraphQL(ctx context.Context, opts GPUCatalogOptions) ([]RunPodGPU, error) {
	query := fmt.Sprintf(
		`{ gpuTypes { id displayName memoryInGb securePrice communityPrice secureCloud communityCloud lowestPrice(input: {gpuCount: %d}) { uninterruptablePrice stockStatus } } }`,
		opts.Count,
	)
	payload, err := json.Marshal(map[string]string{"query": query})
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, runpodGraphQLURL, bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("runpod graphql request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := newRunPodHTTPClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("runpod graphql: %w", err)
	}
	defer resp.Body.Close()

	body, err := readRunPodBody(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("runpod graphql read: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("runpod graphql HTTP %d: %s", resp.StatusCode, runpodHTTPErrDetail(body, ""))
	}

	var gqlResp struct {
		Data struct {
			GPUTypes []struct {
				ID             string  `json:"id"`
				DisplayName    string  `json:"displayName"`
				MemoryInGb     int     `json:"memoryInGb"`
				SecurePrice    float64 `json:"securePrice"`
				CommunityPrice float64 `json:"communityPrice"`
				SecureCloud    bool    `json:"secureCloud"`
				CommunityCloud bool    `json:"communityCloud"`
				LowestPrice    *struct {
					UninterruptablePrice float64 `json:"uninterruptablePrice"`
					StockStatus          string  `json:"stockStatus"`
				} `json:"lowestPrice"`
			} `json:"gpuTypes"`
		} `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(body, &gqlResp); err != nil {
		return nil, fmt.Errorf("runpod graphql decode: %w", err)
	}
	if len(gqlResp.Errors) > 0 && len(gqlResp.Data.GPUTypes) == 0 {
		return nil, fmt.Errorf("runpod graphql: %s", textbound.SingleLine(gqlResp.Errors[0].Message))
	}

	out := make([]RunPodGPU, 0, len(gqlResp.Data.GPUTypes))
	for _, g := range gqlResp.Data.GPUTypes {
		if g.ID == "" {
			continue
		}
		avail := ""
		if g.LowestPrice != nil {
			avail = normalizeAvailability(g.LowestPrice.StockStatus)
		}
		out = append(out, RunPodGPU{
			ID:                 g.ID,
			DisplayName:        cmp.Or(g.DisplayName, g.ID),
			Manufacturer:       inferManufacturer(g.ID),
			VRAMGB:             g.MemoryInGb,
			SecureAvailable:    g.SecureCloud,
			CommunityAvailable: g.CommunityCloud,
			SecurePrice:        g.SecurePrice,
			CommunityPrice:     g.CommunityPrice,
			Availability:       avail,
		})
	}
	return out, nil
}

func normalizeAvailability(s string) string {
	switch strings.ToUpper(strings.TrimSpace(s)) {
	case "HIGH":
		return "HIGH"
	case "MEDIUM":
		return "MEDIUM"
	case "LOW":
		return "LOW"
	case "NONE":
		return "NONE"
	default:
		return ""
	}
}

func inferManufacturer(id string) string {
	up := strings.ToUpper(id)
	if strings.Contains(up, "AMD") || strings.Contains(up, "MI300") || strings.Contains(up, "MI350") || strings.Contains(up, "INSTINCT") {
		return "AMD"
	}
	if strings.Contains(up, "NVIDIA") || strings.Contains(up, "RTX") || strings.Contains(up, "A100") ||
		strings.Contains(up, "H100") || strings.Contains(up, "H200") || strings.Contains(up, "B200") ||
		strings.Contains(up, "B300") || strings.Contains(up, "L40") || strings.Contains(up, "L4") ||
		strings.Contains(up, "A40") || strings.Contains(up, "A30") {
		return "NVIDIA"
	}
	return ""
}

func readRunPodBody(r io.Reader) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, maxRunPodRespBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxRunPodRespBytes {
		return nil, fmt.Errorf("response exceeded %d bytes", maxRunPodRespBytes)
	}
	return b, nil
}

func workloadWeights(workload string) (wVRAM, wBW, wFP16, wFP32, wBlender float64) {
	switch strings.ToLower(strings.TrimSpace(workload)) {
	case "blender":
		return 0, 0, 0, 0, 1.0
	case "fp32":
		return 0, 0, 0, 1.0, 0
	case "llm":
		return 0.35, 0.50, 0.15, 0, 0
	case "training":
		return 0, 0.15, 0.85, 0, 0
	case "balanced":
		return 0.20, 0.30, 0.50, 0, 0
	case "vram":
		return 1.0, 0, 0, 0, 0
	default: // "tflops"
		return 0, 0, 1.0, 0, 0
	}
}

func selectTierForGPU(g RunPodGPU, cloud string, count int, availOnly bool) (chosenCloud string, price float64, ok bool) {
	tierOK := func(offered bool, tierPrice float64, maxCount int) bool {
		if !offered || tierPrice <= 0 {
			return false
		}
		if maxCount > 0 && maxCount < count {
			return false
		}
		if availOnly {
			level := strings.ToUpper(strings.TrimSpace(g.Availability))
			if level == "" || level == "NONE" {
				return false
			}
		}
		return true
	}

	switch cloud {
	case "secure":
		if tierOK(g.SecureAvailable, g.SecurePrice, g.MaxSecureCount) {
			return "secure", g.SecurePrice, true
		}
		return "", 0, false
	case "community":
		if tierOK(g.CommunityAvailable, g.CommunityPrice, g.MaxCommunityCount) {
			return "community", g.CommunityPrice, true
		}
		return "", 0, false
	default: // "all"
		secOK := tierOK(g.SecureAvailable, g.SecurePrice, g.MaxSecureCount)
		commOK := tierOK(g.CommunityAvailable, g.CommunityPrice, g.MaxCommunityCount)
		switch {
		case secOK && commOK:
			if g.CommunityPrice < g.SecurePrice {
				return "community", g.CommunityPrice, true
			}
			return "secure", g.SecurePrice, true
		case secOK:
			return "secure", g.SecurePrice, true
		case commOK:
			return "community", g.CommunityPrice, true
		default:
			return "", 0, false
		}
	}
}

// RankGPUs filters, computes bang-for-the-buck value metrics, and sorts catalog GPUs.
func RankGPUs(catalog []RunPodGPU, opts RankOptions) []RankedGPU {
	count := opts.Count
	if count <= 0 {
		count = 1
	}
	cloud := strings.ToLower(strings.TrimSpace(opts.Cloud))
	if cloud == "" {
		cloud = "all"
	}

	candidates := make([]RankedGPU, 0, len(catalog))
	var maxVRAMPerDollar, maxBWPerDollar, maxTFLOPSPerDollar, maxFP32PerDollar, maxBlenderPerDollar float64

	for _, g := range catalog {
		tierCloud, price, ok := selectTierForGPU(g, cloud, count, opts.AvailableOnly)
		if !ok {
			continue
		}
		spec, known := LookupGPUSpec(g.ID)
		if !known && g.DisplayName != "" {
			spec, known = LookupGPUSpec(g.DisplayName)
		}
		vram := g.VRAMGB
		if vram <= 0 && known {
			vram = spec.VRAMGB
		}
		if opts.MinVRAM > 0 && vram < opts.MinVRAM {
			continue
		}
		totalPrice := price * float64(count)
		if opts.MaxPrice > 0 && totalPrice > opts.MaxPrice {
			continue
		}

		vramPerDollar := float64(vram) / price
		var tflopsPerDollar, fp32PerDollar, bwPerDollar, blenderPerDollar float64
		if known {
			tflopsPerDollar = spec.FP16TFLOPS / price
			fp32PerDollar = spec.FP32TFLOPS / price
			bwPerDollar = spec.MemBandwidthGBs / price
			blenderPerDollar = spec.BlenderScore / price
		}
		if vramPerDollar > maxVRAMPerDollar {
			maxVRAMPerDollar = vramPerDollar
		}
		if bwPerDollar > maxBWPerDollar {
			maxBWPerDollar = bwPerDollar
		}
		if tflopsPerDollar > maxTFLOPSPerDollar {
			maxTFLOPSPerDollar = tflopsPerDollar
		}
		if fp32PerDollar > maxFP32PerDollar {
			maxFP32PerDollar = fp32PerDollar
		}
		if blenderPerDollar > maxBlenderPerDollar {
			maxBlenderPerDollar = blenderPerDollar
		}

		gCopy := g
		gCopy.VRAMGB = vram
		r := RankedGPU{
			RunPodGPU:          gCopy,
			Cloud:              tierCloud,
			Count:              count,
			PricePerHour:       price,
			TotalPricePerHour:  totalPrice,
			VRAMPerDollar:      vramPerDollar,
			FP16TFLOPS:         spec.FP16TFLOPS,
			TFLOPSPerDollar:    tflopsPerDollar,
			FP32TFLOPS:         spec.FP32TFLOPS,
			FP32PerDollar:      fp32PerDollar,
			MemBandwidthGBs:    spec.MemBandwidthGBs,
			BandwidthPerDollar: bwPerDollar,
			BlenderScore:       spec.BlenderScore,
			BlenderPerDollar:   blenderPerDollar,
			Arch:               spec.Arch,
			SpecKnown:          known,
		}
		candidates = append(candidates, r)
	}

	wVRAM, wBW, wFP16, wFP32, wBlender := workloadWeights(opts.Workload)
	for i := range candidates {
		c := &candidates[i]
		normVRAM := safeRatio(c.VRAMPerDollar, maxVRAMPerDollar)
		var score float64
		if c.SpecKnown {
			normBW := safeRatio(c.BandwidthPerDollar, maxBWPerDollar)
			normFP16 := safeRatio(c.TFLOPSPerDollar, maxTFLOPSPerDollar)
			normFP32 := safeRatio(c.FP32PerDollar, maxFP32PerDollar)
			normBlender := safeRatio(c.BlenderPerDollar, maxBlenderPerDollar)
			score = 100 * (wVRAM*normVRAM + wBW*normBW + wFP16*normFP16 + wFP32*normFP32 + wBlender*normBlender)
		} else if wVRAM > 0 {
			score = 100 * normVRAM
		}
		c.ValueScore = math.Round(score*100) / 100
	}

	sortKey := strings.ToLower(strings.TrimSpace(opts.Sort))
	slices.SortFunc(candidates, func(a, b RankedGPU) int {
		var c int
		switch sortKey {
		case "price":
			c = cmp.Compare(a.TotalPricePerHour, b.TotalPricePerHour)
		case "vram":
			c = cmp.Compare(b.VRAMGB, a.VRAMGB)
		case "vram-per-dollar":
			c = cmp.Compare(b.VRAMPerDollar, a.VRAMPerDollar)
		case "tflops-per-dollar":
			c = cmp.Compare(b.TFLOPSPerDollar, a.TFLOPSPerDollar)
		case "fp32-per-dollar":
			c = cmp.Compare(b.FP32PerDollar, a.FP32PerDollar)
		case "bw-per-dollar":
			c = cmp.Compare(b.BandwidthPerDollar, a.BandwidthPerDollar)
		case "blender-per-dollar":
			c = cmp.Compare(b.BlenderPerDollar, a.BlenderPerDollar)
		default: // "value"
			c = cmp.Compare(b.ValueScore, a.ValueScore)
		}
		if c != 0 {
			return c
		}
		if c = cmp.Compare(a.TotalPricePerHour, b.TotalPricePerHour); c != 0 {
			return c
		}
		if c = cmp.Compare(b.ValueScore, a.ValueScore); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})

	if opts.Limit > 0 && len(candidates) > opts.Limit {
		candidates = candidates[:opts.Limit]
	}
	return candidates
}

func safeRatio(v, maxV float64) float64 {
	if maxV <= 0 || v <= 0 {
		return 0
	}
	return v / maxV
}

// MatchRunPodGPU resolves a GPU selector ("auto", "best-value", "cheapest", "best-vram",
// exact ID/display name, or unambiguous normalized alias/substring) against catalog.
func MatchRunPodGPU(catalog []RunPodGPU, spec string, opts RankOptions) (RankedGPU, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		spec = "auto"
	}
	low := strings.ToLower(spec)

	rankOpts := opts
	rankOpts.Limit = 0
	switch low {
	case "auto":
		if rankOpts.Sort == "" {
			rankOpts.Sort = "value"
		}
		ranked := RankGPUs(catalog, rankOpts)
		if len(ranked) == 0 {
			return RankedGPU{}, errors.New("no matching available RunPod GPUs found")
		}
		return ranked[0], nil
	case "best-value":
		rankOpts.Sort = "value"
		ranked := RankGPUs(catalog, rankOpts)
		if len(ranked) == 0 {
			return RankedGPU{}, errors.New("no matching available RunPod GPUs found")
		}
		return ranked[0], nil
	case "cheapest":
		rankOpts.Sort = "price"
		ranked := RankGPUs(catalog, rankOpts)
		if len(ranked) == 0 {
			return RankedGPU{}, errors.New("no matching available RunPod GPUs found")
		}
		return ranked[0], nil
	case "best-vram":
		rankOpts.Sort = "vram-per-dollar"
		ranked := RankGPUs(catalog, rankOpts)
		if len(ranked) == 0 {
			return RankedGPU{}, errors.New("no matching available RunPod GPUs found")
		}
		return ranked[0], nil
	}

	ranked := RankGPUs(catalog, rankOpts)
	if matched, err := matchGPUCandidates(ranked, spec); err == nil || len(matched) > 1 {
		if err != nil {
			return RankedGPU{}, err
		}
		return matched[0], nil
	}

	// If filters/availability hid an otherwise valid GPU name, say so clearly.
	unfilteredOpts := rankOpts
	unfilteredOpts.AvailableOnly = false
	unfilteredOpts.MinVRAM = 0
	unfilteredOpts.MaxPrice = 0
	if _, err := matchGPUCandidates(RankGPUs(catalog, unfilteredOpts), spec); err == nil {
		return RankedGPU{}, fmt.Errorf("RunPod GPU %q is not available under the current cloud/price/VRAM constraints", textbound.SingleLine(spec))
	}
	return RankedGPU{}, fmt.Errorf("unknown RunPod GPU %q", textbound.SingleLine(spec))
}

func matchGPUCandidates(candidates []RankedGPU, spec string) ([]RankedGPU, error) {
	// Pass 1: exact case-insensitive ID or DisplayName.
	var matches []RankedGPU
	for _, c := range candidates {
		if strings.EqualFold(c.ID, spec) || strings.EqualFold(c.DisplayName, spec) {
			matches = append(matches, c)
		}
	}
	if len(matches) == 1 {
		return matches, nil
	}
	if len(matches) > 1 {
		return matches, ambiguousGPUError(spec, matches)
	}

	normSpec := normalizeGPUKey(spec)
	strippedSpec := stripVendorPrefix(normSpec)
	if normSpec == "" {
		return nil, fmt.Errorf("unknown RunPod GPU %q", textbound.SingleLine(spec))
	}

	// Pass 2: exact normalized match (with or without vendor prefix).
	for _, c := range candidates {
		normID := normalizeGPUKey(c.ID)
		normDisp := normalizeGPUKey(c.DisplayName)
		if normID == normSpec || normDisp == normSpec ||
			stripVendorPrefix(normID) == strippedSpec || stripVendorPrefix(normDisp) == strippedSpec {
			matches = append(matches, c)
		}
	}
	if len(matches) == 1 {
		return matches, nil
	}
	if len(matches) > 1 {
		return matches, ambiguousGPUError(spec, matches)
	}

	// Pass 3: normalized substring match.
	for _, c := range candidates {
		normID := normalizeGPUKey(c.ID)
		normDisp := normalizeGPUKey(c.DisplayName)
		if strings.Contains(normID, normSpec) || strings.Contains(normDisp, normSpec) {
			matches = append(matches, c)
		}
	}
	if len(matches) == 1 {
		return matches, nil
	}
	if len(matches) > 1 {
		return matches, ambiguousGPUError(spec, matches)
	}

	// Pass 4: all whitespace-delimited tokens appear in normalized ID or DisplayName.
	tokens := normalizeGPUTokens(spec)
	if len(tokens) > 1 {
		for _, c := range candidates {
			normID := normalizeGPUKey(c.ID)
			normDisp := normalizeGPUKey(c.DisplayName)
			if allTokensIn(normID, tokens) || allTokensIn(normDisp, tokens) {
				matches = append(matches, c)
			}
		}
		if len(matches) == 1 {
			return matches, nil
		}
		if len(matches) > 1 {
			return matches, ambiguousGPUError(spec, matches)
		}
	}

	return nil, fmt.Errorf("unknown RunPod GPU %q", textbound.SingleLine(spec))
}

func allTokensIn(haystack string, tokens []string) bool {
	for _, tok := range tokens {
		if !strings.Contains(haystack, tok) {
			return false
		}
	}
	return true
}

func ambiguousGPUError(spec string, matches []RankedGPU) error {
	ids := make([]string, len(matches))
	for i, m := range matches {
		ids[i] = m.ID
	}
	return fmt.Errorf("ambiguous RunPod GPU %q matches: %s", textbound.SingleLine(spec), strings.Join(ids, ", "))
}

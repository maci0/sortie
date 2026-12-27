package backend

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLookupGPUSpec(t *testing.T) {
	t.Parallel()
	cases := []struct {
		query    string
		wantArch string
		wantVRAM int
	}{
		{"NVIDIA GeForce RTX 3090", "Ampere", 24},
		{"NVIDIA GeForce RTX 4090", "Ada Lovelace", 24},
		{"NVIDIA GeForce RTX 5090", "Blackwell", 32},
		{"NVIDIA RTX A4000", "Ampere", 16},
		{"NVIDIA RTX A4500", "Ampere", 20},
		{"NVIDIA RTX A5000", "Ampere", 24},
		{"NVIDIA RTX A6000", "Ampere", 48},
		{"NVIDIA RTX 2000 Ada Generation", "Ada Lovelace", 16},
		{"NVIDIA RTX 4000 Ada Generation", "Ada Lovelace", 20},
		{"NVIDIA RTX 4000 SFF Ada Generation", "Ada Lovelace", 20},
		{"NVIDIA RTX 5000 Ada Generation", "Ada Lovelace", 32},
		{"NVIDIA RTX 6000 Ada Generation", "Ada Lovelace", 48},
		{"NVIDIA RTX PRO 4500 Blackwell", "Blackwell", 32},
		{"NVIDIA RTX PRO 6000 Blackwell Workstation Edition", "Blackwell", 96},
		{"NVIDIA RTX PRO 6000 Blackwell Max-Q Workstation Edition", "Blackwell", 96},
		{"NVIDIA RTX PRO 6000 Blackwell Server Edition", "Blackwell", 96},
		{"NVIDIA L4", "Ada Lovelace", 24},
		{"NVIDIA L40", "Ada Lovelace", 48},
		{"NVIDIA L40S", "Ada Lovelace", 48},
		{"NVIDIA A40", "Ampere", 48},
		{"NVIDIA A30", "Ampere", 24},
		{"NVIDIA A100 40GB PCIe", "Ampere", 40},
		{"NVIDIA A100 80GB PCIe", "Ampere", 80},
		{"NVIDIA A100-SXM4-80GB", "Ampere", 80},
		{"NVIDIA H100 PCIe", "Hopper", 80},
		{"NVIDIA H100 80GB HBM3", "Hopper", 80},
		{"NVIDIA H100 NVL", "Hopper", 94},
		{"NVIDIA H200", "Hopper", 141},
		{"NVIDIA H200 NVL", "Hopper", 141},
		{"NVIDIA B200", "Blackwell", 180},
		{"NVIDIA B300", "Blackwell Ultra", 288},
		{"AMD Instinct MI300X OAM", "CDNA 3", 192},
		{"AMD Instinct MI350X", "CDNA 4", 288},
		{"rtx 4090", "Ada Lovelace", 24},
	}
	for _, tc := range cases {
		spec, ok := LookupGPUSpec(tc.query)
		if !ok {
			t.Errorf("LookupGPUSpec(%q) not found", tc.query)
			continue
		}
		if spec.Arch != tc.wantArch || spec.VRAMGB != tc.wantVRAM || spec.FP16TFLOPS <= 0 || spec.MemBandwidthGBs <= 0 {
			t.Errorf("LookupGPUSpec(%q) = %+v, want arch=%q vram=%d with positive TFLOPS/BW", tc.query, spec, tc.wantArch, tc.wantVRAM)
		}
	}
	if spec, ok := LookupGPUSpec("NVIDIA Imaginary X999"); ok || spec != (GPUSpec{}) {
		t.Errorf("LookupGPUSpec(unknown) = %+v, %v; want zero, false", spec, ok)
	}
	if _, ok := LookupGPUSpec(""); ok {
		t.Error("LookupGPUSpec empty returned ok")
	}
}

func TestFetchRunPodGPUsV2(t *testing.T) {
	var gotAuth, gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/catalog/gpus" {
			http.NotFound(w, r)
			return
		}
		gotAuth = r.Header.Get("Authorization")
		gotQuery = r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"gpus": [
				{
					"id": "NVIDIA GeForce RTX 4090",
					"name": "RTX 4090",
					"manufacturer": "NVIDIA",
					"memory": 24,
					"secure": true,
					"community": true,
					"price": {"secure": 0.44, "community": 0.34},
					"maxCount": {"secure": 8, "community": 4},
					"availability": "high",
					"minVcpu": 6,
					"minRam": 24,
					"dataCenters": [{"id": "US-KS-2"}, {"id": "EU-RO-1"}],
					"cudaVersions": ["12.4", "12.8"]
				}
			]
		}`))
	}))
	defer srv.Close()

	oldBase := runpodAPIBase
	runpodAPIBase = srv.URL
	t.Cleanup(func() { runpodAPIBase = oldBase })
	t.Setenv("RUNPOD_API_KEY", "  rp_secret_123 \n")

	gpus, source, err := FetchRunPodGPUs(t.Context(), GPUCatalogOptions{
		Count:   2,
		Cloud:   "secure",
		MinCUDA: "12.4",
	})
	if err != nil {
		t.Fatalf("FetchRunPodGPUs: %v", err)
	}
	if source != "runpod-v2" {
		t.Errorf("source = %q, want runpod-v2", source)
	}
	if gotAuth != "Bearer rp_secret_123" {
		t.Errorf("Authorization = %q, want Bearer rp_secret_123", gotAuth)
	}
	for _, want := range []string{"include=AVAILABILITY", "product=POD", "count=2", "cloud=SECURE", "minCudaVersion=12.4"} {
		if !strings.Contains(gotQuery, want) {
			t.Errorf("query %q missing %q", gotQuery, want)
		}
	}
	if len(gpus) != 1 {
		t.Fatalf("len(gpus) = %d, want 1", len(gpus))
	}
	g := gpus[0]
	if g.ID != "NVIDIA GeForce RTX 4090" || g.DisplayName != "RTX 4090" || g.VRAMGB != 24 ||
		g.SecurePrice != 0.44 || g.CommunityPrice != 0.34 || !g.SecureAvailable || !g.CommunityAvailable ||
		g.MaxSecureCount != 8 || g.MaxCommunityCount != 4 || g.Availability != "HIGH" ||
		g.MinVCPU != 6 || g.MinRAMGB != 24 || len(g.DataCenters) != 2 || len(g.CUDAVersions) != 2 {
		t.Errorf("unexpected parsed GPU: %+v", g)
	}
}

func TestFetchRunPodGPUsGraphQL(t *testing.T) {
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		var req struct {
			Query string `json:"query"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode graphql body: %v", err)
		}
		gotQuery = req.Query
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"data": {
				"gpuTypes": [
					{
						"id": "NVIDIA A40",
						"displayName": "A40",
						"memoryInGb": 48,
						"securePrice": 0.40,
						"communityPrice": 0.35,
						"secureCloud": true,
						"communityCloud": true,
						"lowestPrice": {"uninterruptablePrice": 0.35, "stockStatus": "Medium"}
					},
					{
						"id": "AMD Instinct MI300X OAM",
						"displayName": "MI300X",
						"memoryInGb": 192,
						"securePrice": 2.49,
						"communityPrice": 0,
						"secureCloud": true,
						"communityCloud": false,
						"lowestPrice": {"uninterruptablePrice": 2.49, "stockStatus": "None"}
					}
				]
			}
		}`))
	}))
	defer srv.Close()

	oldGQL := runpodGraphQLURL
	runpodGraphQLURL = srv.URL
	t.Cleanup(func() { runpodGraphQLURL = oldGQL })
	t.Setenv("RUNPOD_API_KEY", "")

	gpus, source, err := FetchRunPodGPUs(t.Context(), GPUCatalogOptions{Count: 4})
	if err != nil {
		t.Fatalf("FetchRunPodGPUs GraphQL: %v", err)
	}
	if source != "runpod-graphql" {
		t.Errorf("source = %q, want runpod-graphql", source)
	}
	if !strings.Contains(gotQuery, "gpuCount: 4") {
		t.Errorf("GraphQL query %q missing gpuCount: 4", gotQuery)
	}
	if len(gpus) != 2 {
		t.Fatalf("len(gpus) = %d, want 2", len(gpus))
	}
	if gpus[0].Availability != "MEDIUM" || gpus[0].Manufacturer != "NVIDIA" {
		t.Errorf("gpu[0] = %+v", gpus[0])
	}
	if gpus[1].Availability != "NONE" || gpus[1].Manufacturer != "AMD" {
		t.Errorf("gpu[1] = %+v", gpus[1])
	}
}

func TestFetchRunPodGPUsBlocksCrossHostRedirect(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://evil.example/leak", http.StatusFound)
	}))
	defer srv.Close()

	oldBase := runpodAPIBase
	runpodAPIBase = srv.URL
	t.Cleanup(func() { runpodAPIBase = oldBase })
	t.Setenv("RUNPOD_API_KEY", "rp_key_do_not_leak")

	_, _, err := FetchRunPodGPUs(t.Context(), GPUCatalogOptions{})
	if err == nil || !strings.Contains(err.Error(), "different host") {
		t.Fatalf("err = %v, want cross-host redirect refusal", err)
	}
	if strings.Contains(err.Error(), "rp_key_do_not_leak") {
		t.Errorf("error leaked API key: %v", err)
	}
}

func sampleRunPodCatalog() []RunPodGPU {
	return []RunPodGPU{
		{
			ID:                 "NVIDIA GeForce RTX 4090",
			DisplayName:        "RTX 4090",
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
			ID:                 "NVIDIA A40",
			DisplayName:        "A40",
			VRAMGB:             48,
			SecureAvailable:    true,
			CommunityAvailable: false,
			SecurePrice:        0.40,
			CommunityPrice:     0,
			MaxSecureCount:     8,
			Availability:       "HIGH",
		},
		{
			ID:                 "NVIDIA A100-SXM4-80GB",
			DisplayName:        "A100 SXM",
			VRAMGB:             80,
			SecureAvailable:    true,
			CommunityAvailable: true,
			SecurePrice:        1.89,
			CommunityPrice:     1.49,
			MaxSecureCount:     8,
			MaxCommunityCount:  2,
			Availability:       "MEDIUM",
		},
		{
			ID:              "NVIDIA H100 PCIe",
			DisplayName:     "H100 PCIe",
			VRAMGB:          80,
			SecureAvailable: true,
			SecurePrice:     2.39,
			MaxSecureCount:  8,
			Availability:    "HIGH",
		},
		{
			ID:              "NVIDIA H100 80GB HBM3",
			DisplayName:     "H100 SXM",
			VRAMGB:          80,
			SecureAvailable: true,
			SecurePrice:     2.99,
			MaxSecureCount:  8,
			Availability:    "LOW",
		},
		{
			ID:              "NVIDIA B200",
			DisplayName:     "B200",
			VRAMGB:          180,
			SecureAvailable: true,
			SecurePrice:     5.99,
			MaxSecureCount:  8,
			Availability:    "NONE",
		},
		{
			ID:              "Custom Unknown Accelerator 64GB",
			DisplayName:     "Custom 64GB",
			VRAMGB:          64,
			SecureAvailable: true,
			SecurePrice:     0.50,
			MaxSecureCount:  4,
			Availability:    "HIGH",
		},
		{
			ID:              "Zero Price GPU",
			DisplayName:     "Freebie",
			VRAMGB:          16,
			SecureAvailable: true,
			SecurePrice:     0,
			Availability:    "HIGH",
		},
	}
}

func TestRankGPUsIgnoresUnofferedPlaceholderPrices(t *testing.T) {
	t.Parallel()
	cat := []RunPodGPU{
		{
			ID:                 "AMD Instinct MI300X OAM",
			DisplayName:        "MI300X",
			VRAMGB:             192,
			SecureAvailable:    true,
			CommunityAvailable: false,
			SecurePrice:        2.39,
			CommunityPrice:     0.50, // placeholder price on unoffered community tier
			Availability:       "",
		},
		{
			ID:                 "NVIDIA GeForce RTX 4090",
			DisplayName:        "RTX 4090",
			VRAMGB:             24,
			SecureAvailable:    true,
			CommunityAvailable: true,
			SecurePrice:        0.59,
			CommunityPrice:     0.34,
			Availability:       "HIGH",
		},
	}

	ranked := RankGPUs(cat, RankOptions{Cloud: "all"})
	if len(ranked) != 2 {
		t.Fatalf("len(ranked) = %d, want 2", len(ranked))
	}
	for _, r := range ranked {
		if r.ID == "AMD Instinct MI300X OAM" && (r.Cloud != "secure" || r.PricePerHour != 2.39) {
			t.Errorf("MI300X picked (%s, $%.2f), want (secure, $2.39)", r.Cloud, r.PricePerHour)
		}
	}
	// AvailableOnly skips empty availability (null stockStatus).
	avail := RankGPUs(cat, RankOptions{Cloud: "all", AvailableOnly: true})
	if len(avail) != 1 || avail[0].ID != "NVIDIA GeForce RTX 4090" {
		t.Fatalf("avail = %+v, want only RTX 4090", avail)
	}
}

func TestRankGPUsMetricsAndFilters(t *testing.T) {
	t.Parallel()
	cat := sampleRunPodCatalog()

	// AvailableOnly skips B200 (NONE) and Zero Price GPU (price <= 0).
	ranked := RankGPUs(cat, RankOptions{AvailableOnly: true})
	if len(ranked) != 6 {
		t.Fatalf("len(ranked) = %d, want 6", len(ranked))
	}
	// Check cloud="all" picked community for RTX 4090 ($0.34 < $0.59).
	var found4090, foundUnknown *RankedGPU
	for i := range ranked {
		switch ranked[i].ID {
		case "NVIDIA GeForce RTX 4090":
			found4090 = &ranked[i]
		case "Custom Unknown Accelerator 64GB":
			foundUnknown = &ranked[i]
		}
	}
	if found4090 == nil {
		t.Fatal("RTX 4090 missing from ranked")
	}
	if found4090.Cloud != "community" || found4090.PricePerHour != 0.34 || !found4090.SpecKnown {
		t.Errorf("RTX 4090 = %+v", found4090)
	}
	if math.Abs(found4090.VRAMPerDollar-(24.0/0.34)) > 1e-6 {
		t.Errorf("RTX 4090 VRAMPerDollar = %v", found4090.VRAMPerDollar)
	}
	// Default workload ("tflops") ranks known GPUs by FP16 TFLOPS/$ (RTX 4090 #1)
	// and scores unknown GPUs 0 on TFLOPS/$, while "balanced" falls back to VRAM/$.
	if ranked[0].ID != "NVIDIA GeForce RTX 4090" || ranked[0].ValueScore != 100 {
		t.Errorf("default tflops top = %s (score %.2f), want RTX 4090 (100)", ranked[0].ID, ranked[0].ValueScore)
	}
	if foundUnknown == nil {
		t.Fatal("Custom Unknown GPU missing from ranked")
	}
	if foundUnknown.SpecKnown || foundUnknown.TFLOPSPerDollar != 0 || foundUnknown.BandwidthPerDollar != 0 || foundUnknown.ValueScore != 0 {
		t.Errorf("unknown GPU under tflops should be zero: %+v", foundUnknown)
	}
	balanced := RankGPUs(cat, RankOptions{AvailableOnly: true, Workload: "balanced"})
	for _, r := range balanced {
		if r.ID == "Custom Unknown Accelerator 64GB" && (r.VRAMPerDollar != 128 || r.ValueScore <= 0) {
			t.Errorf("unknown GPU under balanced should score cleanly on VRAM/$: %+v", r)
		}
	}

	// Workload: "blender" ranks by Blender OpenData Cycles median score / $.
	byBlender := RankGPUs(cat, RankOptions{AvailableOnly: true, Workload: "blender"})
	if byBlender[0].ID != "NVIDIA GeForce RTX 4090" || byBlender[0].BlenderPerDollar < 30000 {
		t.Errorf("blender workload top = %s (%.1f pts/$), want RTX 4090 (>30000)", byBlender[0].ID, byBlender[0].BlenderPerDollar)
	}

	// Workload: "vram" should put A40 or Custom 64GB (128 GB/$) ahead of RTX 4090 (70.6 GB/$).
	byVRAMWorkload := RankGPUs(cat, RankOptions{AvailableOnly: true, Workload: "vram"})
	if byVRAMWorkload[0].ID != "Custom Unknown Accelerator 64GB" {
		t.Errorf("vram workload top = %s, want Custom Unknown Accelerator 64GB", byVRAMWorkload[0].ID)
	}

	// Workload: "training" weights TFLOPS/$ (0.60), so RTX 4090 (~971 TFLOPS/$) beats A40 (~374 TFLOPS/$).
	byTraining := RankGPUs(cat[:5], RankOptions{AvailableOnly: true, Workload: "training"})
	if byTraining[0].ID != "NVIDIA GeForce RTX 4090" {
		t.Errorf("training workload top = %s, want RTX 4090", byTraining[0].ID)
	}

	// Sort modes & Count & MaxPrice & MinVRAM & Limit.
	byPrice := RankGPUs(cat, RankOptions{AvailableOnly: true, Sort: "price", Limit: 2})
	if len(byPrice) != 2 || byPrice[0].ID != "NVIDIA GeForce RTX 4090" || byPrice[1].ID != "NVIDIA A40" {
		t.Errorf("byPrice = %+v", byPrice)
	}
	multi := RankGPUs(cat, RankOptions{
		Cloud:         "secure",
		Count:         4,
		MinVRAM:       48,
		MaxPrice:      8.0,
		AvailableOnly: true,
		Sort:          "vram",
	})
	// Eligible on secure with count=4, vram>=48, total<=8.0: A40 ($1.60), Custom 64GB ($2.00), A100-SXM4 ($7.56).
	if len(multi) != 3 {
		t.Fatalf("multi len = %d, want 3: %+v", len(multi), multi)
	}
	if multi[0].ID != "NVIDIA A100-SXM4-80GB" || multi[0].TotalPricePerHour != 1.89*4 {
		t.Errorf("multi[0] = %+v", multi[0])
	}
	// Community with count=4 excludes A100-SXM4 because MaxCommunityCount is 2.
	commMulti := RankGPUs(cat, RankOptions{Cloud: "community", Count: 4, AvailableOnly: true})
	if len(commMulti) != 1 || commMulti[0].ID != "NVIDIA GeForce RTX 4090" {
		t.Errorf("commMulti = %+v", commMulti)
	}
}

func TestMatchRunPodGPU(t *testing.T) {
	t.Parallel()
	cat := sampleRunPodCatalog()
	avail := RankOptions{AvailableOnly: true}

	if g, err := MatchRunPodGPU(cat, "cheapest", avail); err != nil || g.ID != "NVIDIA GeForce RTX 4090" {
		t.Errorf("cheapest = %+v, %v", g, err)
	}
	if g, err := MatchRunPodGPU(cat, "best-vram", avail); err != nil || g.ID != "Custom Unknown Accelerator 64GB" {
		t.Errorf("best-vram = %+v, %v", g, err)
	}
	if g, err := MatchRunPodGPU(cat, "auto", avail); err != nil || g.ID == "" {
		t.Errorf("auto = %+v, %v", g, err)
	}
	if g, err := MatchRunPodGPU(cat, "best-value", avail); err != nil || g.ID == "" {
		t.Errorf("best-value = %+v, %v", g, err)
	}
	for _, query := range []string{"NVIDIA GeForce RTX 4090", "RTX 4090", "rtx4090", "4090"} {
		g, err := MatchRunPodGPU(cat, query, avail)
		if err != nil || g.ID != "NVIDIA GeForce RTX 4090" {
			t.Errorf("MatchRunPodGPU(%q) = %q, %v", query, g.ID, err)
		}
	}
	if g, err := MatchRunPodGPU(cat, "A100 SXM", avail); err != nil || g.ID != "NVIDIA A100-SXM4-80GB" {
		t.Errorf("MatchRunPodGPU(A100 SXM) = %q, %v", g.ID, err)
	}
	// Ambiguous match must list matching IDs.
	if _, err := MatchRunPodGPU(cat, "H100", avail); err == nil ||
		!strings.Contains(err.Error(), "ambiguous") ||
		!strings.Contains(err.Error(), "NVIDIA H100 PCIe") ||
		!strings.Contains(err.Error(), "NVIDIA H100 80GB HBM3") {
		t.Errorf("MatchRunPodGPU(H100) err = %v, want ambiguous listing both H100 IDs", err)
	}
	// Unavailable GPU explains availability constraint.
	if _, err := MatchRunPodGPU(cat, "B200", avail); err == nil || !strings.Contains(err.Error(), "not available") {
		t.Errorf("MatchRunPodGPU(B200) err = %v, want not available", err)
	}
	// Unknown GPU.
	if _, err := MatchRunPodGPU(cat, "RTX 9999", avail); err == nil || !strings.Contains(err.Error(), "unknown") {
		t.Errorf("MatchRunPodGPU(RTX 9999) err = %v, want unknown", err)
	}
}

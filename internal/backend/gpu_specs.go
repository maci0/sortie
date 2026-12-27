package backend

import (
	"strings"
	"unicode"
)

// GPUSpec holds manufacturer compute/memory specs and Blender OpenData Cycles
// median scores (opendata.blender.org) for one GPU model. FP16TFLOPS is dense
// (non-sparse) FP16/BF16 Tensor throughput; FP32TFLOPS is FP32 vector throughput.
type GPUSpec struct {
	Name            string
	Arch            string
	VRAMGB          int
	FP16TFLOPS      float64
	FP32TFLOPS      float64
	MemBandwidthGBs float64
	BlenderScore    float64
}

type gpuSpecEntry struct {
	spec    GPUSpec
	aliases []string
}

var gpuSpecEntries = []gpuSpecEntry{
	// NVIDIA Ampere
	{
		spec:    GPUSpec{Name: "RTX 3090", Arch: "Ampere", VRAMGB: 24, FP16TFLOPS: 142.0, FP32TFLOPS: 35.6, MemBandwidthGBs: 936, BlenderScore: 5786},
		aliases: []string{"NVIDIA GeForce RTX 3090", "GeForce RTX 3090", "RTX 3090"},
	},
	{
		spec:    GPUSpec{Name: "RTX 3090 Ti", Arch: "Ampere", VRAMGB: 24, FP16TFLOPS: 160.0, FP32TFLOPS: 40.0, MemBandwidthGBs: 1008, BlenderScore: 6045},
		aliases: []string{"NVIDIA GeForce RTX 3090 Ti", "GeForce RTX 3090 Ti", "RTX 3090 Ti"},
	},
	{
		spec:    GPUSpec{Name: "RTX A4000", Arch: "Ampere", VRAMGB: 16, FP16TFLOPS: 76.7, FP32TFLOPS: 19.2, MemBandwidthGBs: 448, BlenderScore: 3117},
		aliases: []string{"NVIDIA RTX A4000", "RTX A4000"},
	},
	{
		spec:    GPUSpec{Name: "RTX A4500", Arch: "Ampere", VRAMGB: 20, FP16TFLOPS: 94.6, FP32TFLOPS: 23.7, MemBandwidthGBs: 640, BlenderScore: 3995},
		aliases: []string{"NVIDIA RTX A4500", "RTX A4500"},
	},
	{
		spec:    GPUSpec{Name: "RTX A5000", Arch: "Ampere", VRAMGB: 24, FP16TFLOPS: 111.1, FP32TFLOPS: 27.8, MemBandwidthGBs: 768, BlenderScore: 4625},
		aliases: []string{"NVIDIA RTX A5000", "RTX A5000"},
	},
	{
		spec:    GPUSpec{Name: "RTX A6000", Arch: "Ampere", VRAMGB: 48, FP16TFLOPS: 154.8, FP32TFLOPS: 38.7, MemBandwidthGBs: 768, BlenderScore: 5284},
		aliases: []string{"NVIDIA RTX A6000", "RTX A6000"},
	},
	{
		spec:    GPUSpec{Name: "A30", Arch: "Ampere", VRAMGB: 24, FP16TFLOPS: 165.0, FP32TFLOPS: 10.3, MemBandwidthGBs: 933, BlenderScore: 2134},
		aliases: []string{"NVIDIA A30", "A30", "A30 PCIe", "NVIDIA A30 PCIe"},
	},
	{
		spec:    GPUSpec{Name: "A40", Arch: "Ampere", VRAMGB: 48, FP16TFLOPS: 149.7, FP32TFLOPS: 37.4, MemBandwidthGBs: 696, BlenderScore: 4096},
		aliases: []string{"NVIDIA A40", "A40"},
	},
	{
		spec:    GPUSpec{Name: "A100 40GB", Arch: "Ampere", VRAMGB: 40, FP16TFLOPS: 312.0, FP32TFLOPS: 19.5, MemBandwidthGBs: 1555, BlenderScore: 3793},
		aliases: []string{"NVIDIA A100 40GB", "NVIDIA A100 40GB PCIe", "NVIDIA A100-PCIE-40GB", "NVIDIA A100-SXM4-40GB", "A100 40GB", "A100 PCIe 40GB", "A100-PCIE-40GB", "A100 SXM 40GB"},
	},
	{
		spec:    GPUSpec{Name: "A100 80GB PCIe", Arch: "Ampere", VRAMGB: 80, FP16TFLOPS: 312.0, FP32TFLOPS: 19.5, MemBandwidthGBs: 1935, BlenderScore: 3842},
		aliases: []string{"NVIDIA A100 80GB PCIe", "NVIDIA A100-PCIE-80GB", "A100 80GB PCIe", "A100 PCIe", "A100 PCIe 80GB", "A100-PCIE-80GB"},
	},
	{
		spec:    GPUSpec{Name: "A100-SXM4-80GB", Arch: "Ampere", VRAMGB: 80, FP16TFLOPS: 312.0, FP32TFLOPS: 19.5, MemBandwidthGBs: 2039, BlenderScore: 3707},
		aliases: []string{"NVIDIA A100-SXM4-80GB", "NVIDIA A100 SXM4 80GB", "NVIDIA A100 SXM", "A100-SXM4-80GB", "A100 SXM4 80GB", "A100 SXM", "A100 SXM 80GB"},
	},

	// NVIDIA Ada Lovelace
	{
		spec:    GPUSpec{Name: "RTX 4090", Arch: "Ada Lovelace", VRAMGB: 24, FP16TFLOPS: 330.3, FP32TFLOPS: 82.6, MemBandwidthGBs: 1008, BlenderScore: 11692},
		aliases: []string{"NVIDIA GeForce RTX 4090", "GeForce RTX 4090", "RTX 4090"},
	},
	{
		spec:    GPUSpec{Name: "RTX 2000 Ada", Arch: "Ada Lovelace", VRAMGB: 16, FP16TFLOPS: 48.0, FP32TFLOPS: 12.0, MemBandwidthGBs: 224, BlenderScore: 2637},
		aliases: []string{"NVIDIA RTX 2000 Ada Generation", "NVIDIA RTX 2000 Ada", "RTX 2000 Ada Generation", "RTX 2000 Ada"},
	},
	{
		spec:    GPUSpec{Name: "RTX 4000 Ada", Arch: "Ada Lovelace", VRAMGB: 20, FP16TFLOPS: 106.9, FP32TFLOPS: 26.7, MemBandwidthGBs: 360, BlenderScore: 4448},
		aliases: []string{"NVIDIA RTX 4000 Ada Generation", "NVIDIA RTX 4000 Ada", "RTX 4000 Ada Generation", "RTX 4000 Ada"},
	},
	{
		spec:    GPUSpec{Name: "RTX 4000 SFF Ada", Arch: "Ada Lovelace", VRAMGB: 20, FP16TFLOPS: 76.7, FP32TFLOPS: 19.2, MemBandwidthGBs: 280, BlenderScore: 3450},
		aliases: []string{"NVIDIA RTX 4000 SFF Ada Generation", "NVIDIA RTX 4000 SFF Ada", "RTX 4000 SFF Ada Generation", "RTX 4000 SFF Ada"},
	},
	{
		spec:    GPUSpec{Name: "RTX 5000 Ada", Arch: "Ada Lovelace", VRAMGB: 32, FP16TFLOPS: 261.1, FP32TFLOPS: 65.3, MemBandwidthGBs: 576, BlenderScore: 7677},
		aliases: []string{"NVIDIA RTX 5000 Ada Generation", "NVIDIA RTX 5000 Ada", "RTX 5000 Ada Generation", "RTX 5000 Ada"},
	},
	{
		spec:    GPUSpec{Name: "RTX 6000 Ada", Arch: "Ada Lovelace", VRAMGB: 48, FP16TFLOPS: 364.2, FP32TFLOPS: 91.1, MemBandwidthGBs: 960, BlenderScore: 11072},
		aliases: []string{"NVIDIA RTX 6000 Ada Generation", "NVIDIA RTX 6000 Ada", "RTX 6000 Ada Generation", "RTX 6000 Ada"},
	},
	{
		spec:    GPUSpec{Name: "L4", Arch: "Ada Lovelace", VRAMGB: 24, FP16TFLOPS: 121.0, FP32TFLOPS: 30.3, MemBandwidthGBs: 300, BlenderScore: 3599},
		aliases: []string{"NVIDIA L4", "L4"},
	},
	{
		spec:    GPUSpec{Name: "L40", Arch: "Ada Lovelace", VRAMGB: 48, FP16TFLOPS: 181.05, FP32TFLOPS: 90.5, MemBandwidthGBs: 864, BlenderScore: 9486},
		aliases: []string{"NVIDIA L40", "L40"},
	},
	{
		spec:    GPUSpec{Name: "L40S", Arch: "Ada Lovelace", VRAMGB: 48, FP16TFLOPS: 366.05, FP32TFLOPS: 91.6, MemBandwidthGBs: 864, BlenderScore: 9231},
		aliases: []string{"NVIDIA L40S", "L40S"},
	},

	// NVIDIA Hopper
	{
		spec:    GPUSpec{Name: "H100 PCIe", Arch: "Hopper", VRAMGB: 80, FP16TFLOPS: 756.5, FP32TFLOPS: 51.2, MemBandwidthGBs: 2000, BlenderScore: 4845},
		aliases: []string{"NVIDIA H100 PCIe", "NVIDIA H100 80GB PCIe", "H100 PCIe", "H100 80GB PCIe"},
	},
	{
		spec:    GPUSpec{Name: "H100 SXM", Arch: "Hopper", VRAMGB: 80, FP16TFLOPS: 989.5, FP32TFLOPS: 66.9, MemBandwidthGBs: 3350, BlenderScore: 6258},
		aliases: []string{"NVIDIA H100 80GB HBM3", "NVIDIA H100 SXM", "NVIDIA H100 SXM5", "H100 SXM", "H100 SXM5", "H100 80GB HBM3"},
	},
	{
		spec:    GPUSpec{Name: "H100 NVL", Arch: "Hopper", VRAMGB: 94, FP16TFLOPS: 835.5, FP32TFLOPS: 60.0, MemBandwidthGBs: 3900, BlenderScore: 5636},
		aliases: []string{"NVIDIA H100 NVL", "H100 NVL"},
	},
	{
		spec:    GPUSpec{Name: "H200 SXM", Arch: "Hopper", VRAMGB: 141, FP16TFLOPS: 989.5, FP32TFLOPS: 66.9, MemBandwidthGBs: 4800, BlenderScore: 6174},
		aliases: []string{"NVIDIA H200", "NVIDIA H200 SXM", "NVIDIA H200 141GB HBM3e", "H200", "H200 SXM"},
	},
	{
		spec:    GPUSpec{Name: "H200 NVL", Arch: "Hopper", VRAMGB: 141, FP16TFLOPS: 835.5, FP32TFLOPS: 60.0, MemBandwidthGBs: 4800, BlenderScore: 5695},
		aliases: []string{"NVIDIA H200 NVL", "H200 NVL"},
	},

	// NVIDIA Blackwell
	{
		spec:    GPUSpec{Name: "RTX 5090", Arch: "Blackwell", VRAMGB: 32, FP16TFLOPS: 419.2, FP32TFLOPS: 104.8, MemBandwidthGBs: 1792, BlenderScore: 15108},
		aliases: []string{"NVIDIA GeForce RTX 5090", "GeForce RTX 5090", "RTX 5090"},
	},
	{
		spec:    GPUSpec{Name: "RTX PRO 4500", Arch: "Blackwell", VRAMGB: 32, FP16TFLOPS: 202.1, FP32TFLOPS: 50.5, MemBandwidthGBs: 896, BlenderScore: 8688},
		aliases: []string{"NVIDIA RTX PRO 4500", "NVIDIA RTX PRO 4500 Blackwell", "NVIDIA RTX PRO 4500 Blackwell Workstation Edition", "RTX PRO 4500", "RTX PRO 4500 Blackwell"},
	},
	{
		spec: GPUSpec{Name: "RTX PRO 6000 Workstation", Arch: "Blackwell", VRAMGB: 96, FP16TFLOPS: 503.8, FP32TFLOPS: 125.9, MemBandwidthGBs: 1792, BlenderScore: 16791},
		aliases: []string{
			"NVIDIA RTX PRO 6000", "NVIDIA RTX PRO 6000 Blackwell", "NVIDIA RTX PRO 6000 Blackwell Workstation Edition",
			"RTX PRO 6000", "RTX PRO 6000 Blackwell", "RTX PRO 6000 Workstation", "RTX PRO 6000 WK",
		},
	},
	{
		spec: GPUSpec{Name: "RTX PRO 6000 Max-Q", Arch: "Blackwell", VRAMGB: 96, FP16TFLOPS: 400.0, FP32TFLOPS: 100.0, MemBandwidthGBs: 1792, BlenderScore: 15121},
		aliases: []string{
			"NVIDIA RTX PRO 6000 Blackwell Max-Q Workstation Edition", "NVIDIA RTX PRO 6000 Max-Q",
			"RTX PRO 6000 Max-Q", "RTX PRO 6000 Blackwell Max-Q", "RTX PRO 6000 MaxQ",
		},
	},
	{
		spec: GPUSpec{Name: "RTX PRO 6000 Server", Arch: "Blackwell", VRAMGB: 96, FP16TFLOPS: 503.8, FP32TFLOPS: 125.9, MemBandwidthGBs: 1597, BlenderScore: 15640},
		aliases: []string{
			"NVIDIA RTX PRO 6000 Blackwell Server Edition", "NVIDIA RTX PRO 6000 Server Edition", "NVIDIA RTX PRO 6000 Server",
			"RTX PRO 6000 Server", "RTX PRO 6000 Blackwell Server", "RTX PRO 6000 SE",
		},
	},
	{
		spec:    GPUSpec{Name: "B200", Arch: "Blackwell", VRAMGB: 180, FP16TFLOPS: 2250.0, FP32TFLOPS: 75.0, MemBandwidthGBs: 8000, BlenderScore: 8312},
		aliases: []string{"NVIDIA B200", "NVIDIA B200 SXM", "B200", "B200 SXM"},
	},
	{
		spec:    GPUSpec{Name: "B300", Arch: "Blackwell Ultra", VRAMGB: 288, FP16TFLOPS: 2250.0, FP32TFLOPS: 75.0, MemBandwidthGBs: 8000, BlenderScore: 6342},
		aliases: []string{"NVIDIA B300", "NVIDIA B300 SXM", "NVIDIA B300 SXM6 AC", "B300", "B300 SXM"},
	},

	// AMD CDNA
	{
		spec:    GPUSpec{Name: "MI300X", Arch: "CDNA 3", VRAMGB: 192, FP16TFLOPS: 1307.4, FP32TFLOPS: 163.4, MemBandwidthGBs: 5300},
		aliases: []string{"AMD Instinct MI300X OAM", "AMD Instinct MI300X", "AMD MI300X", "Instinct MI300X", "MI300X"},
	},
	{
		spec:    GPUSpec{Name: "MI350X", Arch: "CDNA 4", VRAMGB: 288, FP16TFLOPS: 2309.6, FP32TFLOPS: 288.7, MemBandwidthGBs: 8000},
		aliases: []string{"AMD Instinct MI350 OAM", "AMD Instinct MI350X OAM", "AMD Instinct MI350X", "AMD MI350X", "Instinct MI350X", "MI350X"},
	},
}

var gpuSpecIndex = func() map[string]GPUSpec {
	idx := make(map[string]GPUSpec, len(gpuSpecEntries)*4)
	for _, entry := range gpuSpecEntries {
		idx[normalizeGPUKey(entry.spec.Name)] = entry.spec
		for _, alias := range entry.aliases {
			idx[normalizeGPUKey(alias)] = entry.spec
		}
	}
	return idx
}()

// normalizeGPUKey lowercases s and keeps only ASCII letters and digits.
func normalizeGPUKey(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// stripVendorPrefix removes common GPU manufacturer/brand prefixes from a
// normalized GPU key so shorthand inputs like "rtx4090" match "NVIDIA GeForce RTX 4090".
func stripVendorPrefix(norm string) string {
	for _, prefix := range []string{"nvidiageforce", "nvidia", "geforce", "amdinstinct", "amd", "instinct", "tesla"} {
		if rest, ok := strings.CutPrefix(norm, prefix); ok && rest != "" {
			return rest
		}
	}
	return norm
}

// normalizeGPUTokens splits s into lowercase alphanumeric tokens.
func normalizeGPUTokens(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
}

// LookupGPUSpec returns reference specifications for a RunPod GPU ID or display name.
// Unknown models return (GPUSpec{}, false).
func LookupGPUSpec(idOrName string) (GPUSpec, bool) {
	key := normalizeGPUKey(idOrName)
	if key == "" {
		return GPUSpec{}, false
	}
	if spec, ok := gpuSpecIndex[key]; ok {
		return spec, true
	}
	if stripped := stripVendorPrefix(key); stripped != key {
		if spec, ok := gpuSpecIndex[stripped]; ok {
			return spec, true
		}
	}
	return GPUSpec{}, false
}

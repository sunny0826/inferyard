//go:build ui_debug && !release

package pages

import "encoding/json"

type previewHW struct {
	Platform          string            `json:"platform"`
	OSVersion         string            `json:"os_version"`
	CPUModel          string            `json:"cpu_model"`
	LogicalCPUs       int               `json:"logical_cpus"`
	Architecture      string            `json:"architecture"`
	AppleSilicon      bool              `json:"apple_silicon,omitempty"`
	XcodeCLTInstalled bool              `json:"xcode_clt_installed,omitempty"`
	CPUFeatures       map[string]bool   `json:"cpu_features,omitempty"`
	MemoryTotalBytes  int64             `json:"memory_total_bytes"`
	MemoryAvailBytes  int64             `json:"memory_available_bytes"`
	DiskFreeBytes     int64             `json:"disk_free_bytes"`
	ACOnline          bool              `json:"ac_online"`
	GPU               previewGPUWrap    `json:"gpu"`
	Missing           map[string]string `json:"missing,omitempty"`
}

type previewGPUWrap struct {
	Status  string       `json:"status"`
	Devices []previewGPU `json:"devices"`
}

type previewGPU struct {
	Name             string            `json:"name"`
	Vendor           string            `json:"vendor"`
	ArchFamily       string            `json:"arch_family,omitempty"`
	DriverVersion    string            `json:"driver_version,omitempty"`
	Cores            int               `json:"cores,omitempty"`
	MetalSupported   bool              `json:"metal_supported,omitempty"`
	MemoryTotalBytes int64             `json:"memory_total_bytes,omitempty"`
	Missing          map[string]string `json:"missing,omitempty"`
}

type previewBenchStat struct {
	Suite         string  `json:"suite"`
	Passed        int     `json:"passed"`
	Total         int     `json:"total"`
	PassRate      float64 `json:"pass_rate"`
	SpeedTPS      float64 `json:"speed_tps"`
	SpeedMetric   string  `json:"speed_metric"`
	PeakMemBytes  int64   `json:"peak_mem_bytes,omitempty"`
	HardwareLabel string  `json:"hardware_label,omitempty"`
}

type previewStarterOpt struct {
	Engine        string            `json:"engine"`
	Backend       string            `json:"backend"`
	ModelID       string            `json:"model_id"`
	ModelTitle    string            `json:"model_title"`
	Family        string            `json:"family"`
	Size          *string           `json:"size"`
	EngineCore    *string           `json:"engine_core"`
	ModelFormat   string            `json:"model_format"`
	FitLevel      string            `json:"fit_level"`
	Context       int               `json:"recommended_context"`
	DownloadBytes int64             `json:"estimated_download_bytes"`
	RAMBytes      int64             `json:"estimated_ram_bytes"`
	Benchmark     *previewBenchStat `json:"benchmark,omitempty"`
	Tier          string            `json:"tier,omitempty"`
}

type previewStarterRec struct {
	Definition string `json:"definition"`
	Status     string `json:"status"`
	previewStarterOpt
	DiskFreeBytes    int64               `json:"disk_free_bytes"`
	Reason           string              `json:"reason"`
	GPU              map[string]any      `json:"gpu,omitempty"`
	Notes            []string            `json:"notes"`
	Alternatives     []previewStarterOpt `json:"alternatives"`
	PolystrataModels []previewStarterOpt `json:"polystrata_models,omitempty"`
}

func previewOpt(eng, backend, id, title, fam, format, fit, tier string, ctx int, dl, ram int64, bench *previewBenchStat) previewStarterOpt {
	return previewStarterOpt{Engine: eng, Backend: backend, ModelID: id, ModelTitle: title, Family: fam, ModelFormat: format, FitLevel: fit, Context: ctx, DownloadBytes: dl, RAMBytes: ram, Benchmark: bench, Tier: tier}
}

func previewPolyOpt(backend, id, title, fam, size, engineCore, format, fit, tier string, ctx int, dl, ram int64) previewStarterOpt {
	return previewStarterOpt{Engine: "polystrata", Backend: backend, ModelID: id, ModelTitle: title, Family: fam, Size: &size, EngineCore: &engineCore, ModelFormat: format, FitLevel: fit, Context: ctx, DownloadBytes: dl, RAMBytes: ram, Tier: tier}
}

func previewMarshalSnapshot(hw previewHW, rec previewStarterRec) json.RawMessage {
	rec.Definition, rec.Status = "starter-recommendation.v1", "recommended"
	if rec.Notes == nil {
		rec.Notes = []string{}
	}
	raw, err := json.Marshal(struct {
		Hardware previewHW         `json:"hardware"`
		Starter  previewStarterRec `json:"starter_recommendation"`
	}{hw, rec})
	if err != nil {
		panic(err)
	}
	return raw
}

var (
	previewSnapshotMac48 = previewMarshalSnapshot(
		previewHW{
			Platform: "Darwin", OSVersion: "15.4", CPUModel: "Apple M4 Pro", LogicalCPUs: 14, Architecture: "arm64",
			AppleSilicon: true, XcodeCLTInstalled: true, CPUFeatures: map[string]bool{"avx2": false, "avx512f": false},
			MemoryTotalBytes: 51539607552, MemoryAvailBytes: 36721975296, DiskFreeBytes: 171798691840, ACOnline: true,
			GPU:     previewGPUWrap{"observed", []previewGPU{{Name: "Apple M4 Pro", Vendor: "apple", ArchFamily: "Apple Silicon", Cores: 20, MetalSupported: true, Missing: map[string]string{"memory_total_bytes": "shared_host_memory", "memory_free_bytes": "not_measured"}}}},
			Missing: map[string]string{"temperature": "unsupported"},
		},
		previewStarterRec{
			previewStarterOpt: previewOpt("mlx-lm", "metal", "model-qwen3.8-27b-mlx-4bit", "Qwen3.8-27B-4bit (MLX)", "mlx-lm", "directory", "fits", "best", 8192, 16074310928, 25769803776,
				&previewBenchStat{"zh-core", 80, 120, 0.6667, 14.11, "output_tps", 15543943168, "Apple M5 Pro 64GB"}),
			DiskFreeBytes: 171798691840, Reason: "benchmark_hardware_fit",
			GPU: map[string]any{"vendor": "apple", "name": "Apple M4 Pro", "vram_bytes": nil, "unified_memory_bytes": int64(51539607552)},
			Alternatives: []previewStarterOpt{
				previewOpt("mlx-lm", "metal", "model-qwen3.6-35b-a3b-mlx-4bit", "Qwen3.6-35B-A3B-4bit (MLX)", "mlx-lm", "directory", "fits", "balanced", 8192, 20429169263, 30064771072, &previewBenchStat{Suite: "zh-core", Passed: 81, Total: 120, PassRate: 0.675, SpeedTPS: 72.13, SpeedMetric: "output_tps"}),
				previewOpt("vllm", "metal", "model-gpt-oss-20b-mxfp4-q8", "GPT-OSS-20B-MXFP4-Q8", "vllm", "directory", "fits", "balanced", 8192, 12104215835, 25769803776, &previewBenchStat{Suite: "zh-core", Passed: 80, Total: 120, PassRate: 0.6667, SpeedTPS: 77.10, SpeedMetric: "output_tps"}),
				previewOpt("mlx-lm", "metal", "model-qwen3.5-9b-mlx-4bit", "Qwen3.5-9B-MLX-4bit", "mlx-lm", "directory", "fits", "lightweight", 8192, 5977074591, 8589934592, &previewBenchStat{Suite: "zh-core", Passed: 70, Total: 120, PassRate: 0.5833, SpeedTPS: 44.40, SpeedMetric: "output_tps"}),
			},
			PolystrataModels: []previewStarterOpt{
				previewPolyOpt("metal", "polystrata-qwen38-coder-iq1-m", "Qwen3.8-Flash-Next Coder (IQ1_M)", "coder", "IQ1_M", "strata", "strata_pack", "tight", "best", 32768, 58400000000, 37000000000),
				previewPolyOpt("metal", "polystrata-qwen36-ud-q4-k-m", "Qwen3.6-35B-A3B (UD-Q4_K_M)", "qwen36", "UD-Q4_K_M", "strata-poly", "gguf", "fits", "balanced", 32768, 22663387424, 28700000000),
				previewPolyOpt("metal", "polystrata-lfm25-ud-q3-k-xl", "LFM2.5-24B-A2B (UD-Q3_K_XL)", "lfm25", "UD-Q3_K_XL", "strata-poly", "gguf", "fits", "lightweight", 32768, 10947100928, 17000000000),
			},
		},
	)
	previewSnapshotWin4090 = previewMarshalSnapshot(
		previewHW{
			Platform: "Windows", OSVersion: "11", CPUModel: "AMD Ryzen 9 7950X", LogicalCPUs: 32, Architecture: "amd64",
			CPUFeatures: map[string]bool{"avx2": true, "avx512f": true}, MemoryTotalBytes: 68719476736, MemoryAvailBytes: 41875931136, DiskFreeBytes: 442918502400, ACOnline: true,
			GPU: previewGPUWrap{"observed", []previewGPU{{Name: "NVIDIA GeForce RTX 4090", Vendor: "nvidia", ArchFamily: "Ada Lovelace", DriverVersion: "572.16", MemoryTotalBytes: 25769803776}}},
		},
		previewStarterRec{
			previewStarterOpt: previewPolyOpt("cuda", "polystrata-qwen38-coder-iq1-m", "Qwen3.8-Flash-Next Coder (IQ1_M)", "coder", "IQ1_M", "strata", "strata_pack", "fits", "best", 131072, 58400000000, 34359738368),
			DiskFreeBytes:     442918502400, Reason: "polystrata_hardware_fit",
			Alternatives: []previewStarterOpt{
				previewPolyOpt("cuda", "polystrata-qwen36-ud-q4-k-m", "Qwen3.6-35B-A3B (UD-Q4_K_M)", "qwen36", "UD-Q4_K_M", "strata-poly", "gguf", "fits", "balanced", 131072, 22663387424, 20401094656),
				previewOpt("llama-cpp", "cuda", "model-qwen3-14b-q4km", "Qwen3-14B-Q4_K_M (GGUF)", "qwen3", "gguf", "fits", "fallback", 32768, 9019431321, 11274289152, nil),
			},
		},
	)
	previewSnapshotLinuxH100 = previewMarshalSnapshot(
		previewHW{
			Platform: "Linux", OSVersion: "Ubuntu 24.04", CPUModel: "AMD EPYC 9354 32-Core Processor", LogicalCPUs: 64, Architecture: "amd64",
			CPUFeatures: map[string]bool{"avx2": true, "avx512f": true}, MemoryTotalBytes: 549755813888, MemoryAvailBytes: 498216206336, DiskFreeBytes: 1979120929996, ACOnline: true,
			GPU: previewGPUWrap{"observed", []previewGPU{
				{Name: "NVIDIA H100 PCIe", Vendor: "nvidia", ArchFamily: "Hopper", DriverVersion: "565.57.01", MemoryTotalBytes: 85899345920},
				{Name: "NVIDIA H100 PCIe", Vendor: "nvidia", ArchFamily: "Hopper", DriverVersion: "565.57.01", MemoryTotalBytes: 85899345920},
			}},
		},
		previewStarterRec{
			previewStarterOpt: previewPolyOpt("cuda", "polystrata-qwen38-iq3-s", "Qwen3.8-Flash-Next (IQ3_S)", "qwen", "IQ3_S", "strata", "strata_pack", "fits", "best", 131072, 83600000000, 66571993088),
			DiskFreeBytes:     1979120929996, Reason: "polystrata_hardware_fit",
			Alternatives: []previewStarterOpt{
				previewOpt("vllm", "cuda", "vllm-deepseek-r1-70b-fp8", "DeepSeek-R1-Distill-70B (FP8)", "deepseek", "safetensors", "fits", "balanced", 65536, 73551314944, 90194313216, nil),
			},
		},
	)
	previewSnapshotLinuxROCm = previewMarshalSnapshot(
		previewHW{
			Platform: "Linux", OSVersion: "Ubuntu 24.04", CPUModel: "AMD Ryzen 7 7800X3D", LogicalCPUs: 16, Architecture: "amd64",
			CPUFeatures: map[string]bool{"avx2": true, "avx512f": true}, MemoryTotalBytes: 68719476736, MemoryAvailBytes: 52613349376, DiskFreeBytes: 312459264000, ACOnline: true,
			GPU: previewGPUWrap{"observed", []previewGPU{{Name: "AMD Radeon RX 7900 XTX", Vendor: "amd", ArchFamily: "RDNA 3", DriverVersion: "ROCm 6.3", MemoryTotalBytes: 25769803776}}},
		},
		previewStarterRec{
			previewStarterOpt: previewPolyOpt("rocm", "polystrata-qwen36-ud-q4-k-m", "Qwen3.6-35B-A3B (UD-Q4_K_M)", "qwen36", "UD-Q4_K_M", "strata-poly", "gguf", "fits", "best", 131072, 22663387424, 20401094656),
			DiskFreeBytes:     312459264000, Reason: "polystrata_hardware_fit",
			Alternatives: []previewStarterOpt{
				previewOpt("llama-cpp", "rocm", "model-qwen3-14b-q4km", "Qwen3-14B-Q4_K_M (GGUF)", "qwen3", "gguf", "fits", "fallback", 32768, 9019431321, 11274289152, nil),
			},
		},
	)
)

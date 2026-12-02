package pages

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
)

func TestStarterDirectEngineURLSelectsNInferGPUVariant(t *testing.T) {
	vram := int64(8589934592)
	cases := []struct {
		computeCap string
		gpuName    string
		wantSubstr string
	}{
		{"7.5", "NVIDIA GeForce RTX 2060", "nvidia-20-unified"},
		{"8.6", "NVIDIA GeForce RTX 3080", "nvidia-30-unified"},
		{"8.9", "NVIDIA GeForce RTX 4060", "nvidia-40-unified"},
		{"12.0", "NVIDIA GeForce RTX 5090", "nvidia-50-unified"},
	}
	opt := starterOption{Engine: "ninfer", Backend: "cuda", ModelID: "model-qwen3.5-4b-ninfer", ModelFormat: "ninfer"}
	for _, tc := range cases {
		rec := core.StarterRecommendation{
			Status: "recommended",
			GPU: &core.StarterRecommendationGPU{
				Vendor:     "nvidia",
				Name:       tc.gpuName,
				VRAMBytes:  &vram,
				ComputeCap: tc.computeCap,
			},
		}
		got := starterDirectEngineURL(rec, "windows/amd64", opt)
		if !strings.Contains(got, tc.wantSubstr) {
			t.Fatalf("computeCap=%s gpu=%q got URL %q, want substring %q", tc.computeCap, tc.gpuName, got, tc.wantSubstr)
		}
	}
}

func TestStarterPanelRendersBenchmarksAndRecommendedArgs(t *testing.T) {
	s := readyState("library")
	s.libraryTab = libraryTabRecommended
	s.registry = core.Registry{}
	s.downloads = nil
	st := s.ensureDownloadsUI()
	st.hostPlatform = "windows/amd64"
	s.device.Snapshot = json.RawMessage(`{
		"hardware": {
			"platform": "Windows",
			"architecture": "x64",
			"memory_total_bytes": 17179869184,
			"disk_free_bytes": 107374182400
		},
		"starter_recommendation": {
			"definition": "starter-recommendation.v1",
			"status": "recommended",
			"engine": "llama-cpp",
			"backend": "cuda",
			"model_id": "model-qwen3-8b-q4km",
			"model_title": "Qwen3-8B-Q4_K_M (GGUF)",
			"model_format": "gguf",
			"fit_level": "fits",
			"tier": "best",
			"recommended_context": 16384,
			"estimated_download_bytes": 5027783488,
			"estimated_ram_bytes": 10737418240,
			"recommended_args": ["-fa", "on", "-ctk", "q8_0", "-ctv", "q8_0", "--no-mmap"],
			"benchmark": {
				"suite": "zh-core",
				"passed": 98,
				"total": 120,
				"pass_rate": 0.817,
				"speed_tps": 48.44,
				"speed_metric": "decode_tps"
			},
			"reason": "benchmark_hardware_fit",
			"gpu": {
				"vendor": "nvidia",
				"name": "NVIDIA GeForce RTX 4060",
				"vram_bytes": 8585740288,
				"compute_capability": "8.9"
			},
			"alternatives": [
				{
					"engine": "ninfer",
					"backend": "cuda",
					"model_id": "model-qwen3.5-4b-ninfer",
					"model_title": "Qwen3.5-4B-MTP (NInfer)",
					"model_format": "ninfer",
					"fit_level": "fits",
					"tier": "lightweight",
					"recommended_context": 8192,
					"estimated_download_bytes": 3641012992,
					"estimated_ram_bytes": 8589934592,
					"benchmark": {
						"suite": "zh-core",
						"passed": 94,
						"total": 120,
						"pass_rate": 0.783,
						"speed_tps": 131.6,
						"speed_metric": "decode_tps"
					}
				}
			]
		}
	}`)

	tt := ui.NewTester(func(c *ui.Context) {
		s.downloadsStarterCardInContext(c, "library")
	}, 960, 800)
	tt.Frame()

	for _, want := range []string{"98/120 (81.7%)", "48.4 tok/s", "94/120 (78.3%)", "131.6 tok/s", "-fa on -ctk q8_0 -ctv q8_0 --no-mmap"} {
		if !tt.HasText(want) {
			t.Fatalf("expected starter recommendation panel to render %q", want)
		}
	}

	opts := starterOptions(s.starterRecommendation())
	node := core.NodeSnapshot{
		Record: core.NodeRecord{NodeID: "node-win", DisplayName: "WinNode"},
		Online: true,
	}
	remoteTT := ui.NewTester(func(c *ui.Context) {
		s.renderRemoteRecommendedTab(c, node, inferyard.AssetScan{}, opts)
	}, 960, 800)
	remoteTT.Frame()
	if !remoteTT.HasText("-fa on -ctk q8_0 -ctv q8_0 --no-mmap") {
		t.Fatal("expected remote node recommended tab to render recommended_args")
	}
}

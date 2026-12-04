package pages

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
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

func TestStarterOptionRowInstalledStatusPreservesUniformHeightAndBounds(t *testing.T) {
	opts := []starterOption{
		{
			Engine:                 "llama-cpp",
			Backend:                "cuda",
			ModelID:                "model-qwen3-8b-q4km",
			ModelTitle:             "Qwen3-8B-Q4_K_M (GGUF)",
			ModelFormat:            "gguf",
			FitLevel:               "fits",
			Tier:                   "best",
			RecommendedContext:     8192,
			EstimatedDownloadBytes: 5027783488,
			EstimatedRAMBytes:      10737418240,
			Benchmark:              &core.StarterBenchmark{Passed: 98, Total: 120, PassRate: 0.817, SpeedTPS: 48.3, SpeedMetric: "decode_tps"},
		},
		{
			Engine:                 "llama-cpp",
			Backend:                "cuda",
			ModelID:                "model-qwen3.5-9b-ud-q4kxl",
			ModelTitle:             "Qwen3.5-9B-UD-Q4_K_XL (GGUF)",
			ModelFormat:            "gguf",
			FitLevel:               "tight",
			Tier:                   "balanced",
			RecommendedContext:     8192,
			EstimatedDownloadBytes: 5970000000,
			EstimatedRAMBytes:      12884901888,
			Benchmark:              &core.StarterBenchmark{Passed: 97, Total: 120, PassRate: 0.808, SpeedTPS: 40.8, SpeedMetric: "decode_tps"},
		},
		{
			Engine:                 "ninfer",
			Backend:                "cuda",
			ModelID:                "model-qwen3.5-4b-ninfer",
			ModelTitle:             "Qwen3.5-4B-MTP (NInfer)",
			ModelFormat:            "ninfer",
			FitLevel:               "fits",
			Tier:                   "lightweight",
			RecommendedContext:     8192,
			EstimatedDownloadBytes: 3641012992,
			EstimatedRAMBytes:      8589934592,
		},
	}

	for _, tc := range []struct {
		locale string
		width  int
	}{
		{"zh-Hans", 1080},
		{"zh-Hans", 1120},
		{"en", 1120},
		{"en", 1050},
	} {
		restore := l10n.SetTestLocale(tc.locale)
		s := readyState("library")
		hasScore, hasSpeed, speedKey := starterAnyBenchmark(opts)
		tt := ui.NewTester(func(c *ui.Context) {
			// Emulate content pane width inside the main window (window width minus 205px sidebar and 48px horizontal padding).
			ui.Column(c).Width(float32(tc.width - 253)).Gap(10).Children(func() {
				for i, opt := range opts {
					installed := i < 2
					s.starterOptionRow(c, "starter-opt-"+opt.ModelID, opt, i == 0, installed, true, hasScore, hasSpeed, speedKey, nil)
				}
			})
		}, tc.width, 760)
		tt.SetLocale(tc.locale)
		tt.Frame()
		tt.Frame()

		var baseH float32
		for i, opt := range opts {
			rowAcc, ok := tt.Access(l10n.TRf("downloads.starter.select_option_label", "id", opt.ModelID))
			if !ok {
				restore()
				t.Fatalf("locale=%s width=%d: missing starter option row %s", tc.locale, tc.width, opt.ModelID)
			}
			if i == 0 {
				baseH = rowAcc.Bounds.H
			} else if !almostEq(rowAcc.Bounds.H, baseH, 1.0) {
				restore()
				t.Fatalf("locale=%s width=%d: row %s height=%.1f differs from first row height=%.1f (installed/fit badge distorted card height)",
					tc.locale, tc.width, opt.ModelID, rowAcc.Bounds.H, baseH)
			}
		}

		// When side-by-side metrics are shown, installed/fit labels must never overlap the right-hand benchmark score column.
		if !starterRowCompactWidthForTest(tc.width) {
			scoreRect, ok := tt.Find("97/120 (80.8%)")
			if !ok {
				restore()
				t.Fatalf("locale=%s width=%d: missing score text", tc.locale, tc.width)
			}
			fitLabel := deviceLabel("tight")
			if fitAcc, ok := tt.Access(fitLabel); ok {
				if fitAcc.Bounds.X+fitAcc.Bounds.W > scoreRect.X {
					restore()
					t.Fatalf("locale=%s width=%d: fit status %+v overlaps score column %+v", tc.locale, tc.width, fitAcc.Bounds, scoreRect)
				}
			}
			installedLabel := l10n.TR("downloads.badge.installed")
			if !tt.HasText(installedLabel) {
				restore()
				t.Fatalf("locale=%s width=%d: missing installed label %q", tc.locale, tc.width, installedLabel)
			}
		}
		restore()
	}
}

func starterRowCompactWidthForTest(windowWidth int) bool {
	return windowWidth < 1050 || float32(windowWidth)-379-441 < 250
}

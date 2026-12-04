//go:build ui_debug && !release

package pages

import (
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func previewServiceParamsDrawerScene(s *viewState) {
	s.selected = "services"
	llamaEng := "llama.cpp · PrismML Metal"
	mlxEng := "mlx-lm · 0.32.2"
	vllmEng := "vLLM · 0.8.5"
	polyEng := "PolyStrata · v0.2.20"

	s.registry.Engines = []core.EngineAsset{
		{Name: llamaEng, Family: "llama-cpp", Distribution: "PrismML", Source: l10n.TR("preview.source.engine_dir"), Path: "/preview/engines/llama-server", Deletable: true},
		{Name: mlxEng, Family: "mlx-lm", Kind: "local_installation", Source: l10n.TR("preview.source.local_manifest"), Path: "/preview/mlx-lm.json"},
		{Name: vllmEng, Family: "vllm", Kind: "local_installation", Source: l10n.TR("preview.source.local_manifest"), Path: "/preview/vllm.json"},
		{Name: polyEng, Family: "polystrata", Kind: "local_installation", Source: l10n.TR("preview.source.local_manifest"), Path: "/preview/polystrata.json"},
	}
	s.checks = core.EngineCheckOverview{
		Supported: true,
		Engines: map[string]core.EngineEligibility{
			llamaEng: {State: core.EngineCheckEligible, Family: "llama-cpp", Version: "prism-b12232"},
			mlxEng:   {State: core.EngineCheckEligible, Family: "mlx-lm", Version: "0.32.2"},
			vllmEng:  {State: core.EngineCheckEligible, Family: "vllm", Version: "0.8.5"},
			polyEng:  {State: core.EngineCheckEligible, Family: "polystrata", Version: "v0.2.20"},
		},
	}
	s.registry.Models = []core.ModelAsset{
		{
			Name: "Qwen3-14B-Q4_K_M.gguf", Format: "gguf", Available: true, Architecture: "gemma3_unsupported_poly",
			SizeBytes: previewValue(int64(9126805504)), ContextLength: previewValue(int64(131072)),
			Path: "/preview/models/Qwen3-14B-Q4_K_M.gguf", Deletable: true,
		},
		{
			Name: "DeepSeek-R1-Distill-32B-Q4_K_M.gguf", Format: "gguf", Available: true, Architecture: "gemma3_unsupported_poly",
			SizeBytes: previewValue(int64(20615843020)), ContextLength: previewValue(int64(131072)),
			Path: "/preview/models/DeepSeek-R1-Distill-32B-Q4_K_M.gguf", Deletable: true,
		},
		{
			Name: "Qwen3-14B-MLX-4bit", Format: "directory", Available: true, Architecture: "qwen3",
			SizeBytes: previewValue(int64(8375186227)), ContextLength: previewValue(int64(131072)),
			Path: "/preview/models/Qwen3-14B-MLX-4bit", Deletable: true,
		},
	}
	gpuAll := -1
	s.recentServices = []core.ServicePreset{
		{
			Model:         "Qwen3-14B-Q4_K_M.gguf",
			Engine:        llamaEng,
			ContextSize:   16384,
			GPULayers:     &gpuAll,
			ExtraArgs:     []string{"-fa", "on"},
			LastStartedAt: "2026-11-28T10:00:00Z",
		},
		{
			PresetName:    l10n.TR("preview.preset.long_ctx_q8"),
			Model:         "Qwen3-14B-Q4_K_M.gguf",
			Engine:        llamaEng,
			ContextSize:   65536,
			GPULayers:     &gpuAll,
			ExtraArgs:     []string{"-fa", "on", "-ctk", "q8_0", "-ctv", "q8_0"},
			LastStartedAt: "2026-11-28T09:30:00Z",
		},
		{
			PresetName:    l10n.TR("preview.preset.parallel_4x"),
			Model:         "Qwen3-14B-Q4_K_M.gguf",
			Engine:        llamaEng,
			ContextSize:   32768,
			GPULayers:     &gpuAll,
			ExtraArgs:     []string{"-fa", "on", "-ctk", "q8_0", "-ctv", "q8_0", "-np", "4"},
			LastStartedAt: "2026-11-28T09:00:00Z",
		},
	}
	s.engine = llamaEng
	s.model = "Qwen3-14B-Q4_K_M.gguf"
	s.openServiceParamsDrawerForNew()
}

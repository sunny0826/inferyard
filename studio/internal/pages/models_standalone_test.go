package pages

import (
	"testing"

	"inferyard/studio/internal/core"
)

func TestStandaloneEngineFilteringAndDefaults(t *testing.T) {
	s := &viewState{
		engine: "llama-eligible",
		registry: core.Registry{
			Engines: []core.EngineAsset{
				{Name: "llama-eligible", Family: "llama-cpp"},
				{Name: "llama-ineligible", Family: "llama-cpp"},
				{Name: "lms", Family: "lmstudio"},
				{Name: "mlx", Family: "mlx-lm"},
				{Name: "vllm-ok", Family: "vllm"},
				{Name: "ps-ok", Family: "polystrata"},
			},
		},
		checks: core.EngineCheckOverview{
			Supported: true,
			Engines: map[string]core.EngineEligibility{
				"llama-eligible":   {State: core.EngineCheckEligible},
				"llama-ineligible": {State: core.EngineCheckIneligible},
				"lms":              {State: core.EngineCheckEligible},
				"mlx":              {State: core.EngineCheckEligible},
				"vllm-ok":          {State: core.EngineCheckEligible},
				"ps-ok":            {State: core.EngineCheckEligible},
			},
		},
	}

	gguf := core.ModelAsset{Name: "qwen.gguf", Format: "gguf", Architecture: "qwen35moe", Available: true}
	opts := s.standaloneEngineOptions(gguf)
	if len(opts) != 2 || opts[0].Value != "llama-eligible" || opts[1].Value != "ps-ok" {
		t.Fatalf("unexpected GGUF engine options: %+v", opts)
	}
	if def := s.defaultStandaloneEngine(gguf, opts); def != "llama-eligible" {
		t.Fatalf("default engine=%q want llama-eligible", def)
	}

	dirModel := core.ModelAsset{Name: "hf-dir", Format: "directory", Available: true}
	dirOpts := s.standaloneEngineOptions(dirModel)
	if len(dirOpts) != 2 || dirOpts[0].Value != "mlx" || dirOpts[1].Value != "vllm-ok" {
		t.Fatalf("expected [mlx, vllm-ok] for directory model, got %+v", dirOpts)
	}
}

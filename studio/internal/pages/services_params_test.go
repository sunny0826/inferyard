package pages

import (
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func TestServiceParamsEngineFirstCascadeTiersConflictsAndBenchmarkHandoff(t *testing.T) {
	maxCtx := int64(131072)
	size9G := int64(9 << 30)
	s := &viewState{
		selected:       "services",
		serveSupported: true,
		loaded:         true,
		registry: core.Registry{
			Engines: []core.EngineAsset{
				{Name: "llama.cpp · Metal", Family: "llama-cpp", Distribution: "PrismML", Path: "/engines/llama-server"},
				{Name: "MLX-LM · 0.32", Family: "mlx-lm", Kind: "local_installation", Path: "/engines/mlx.json"},
				{Name: "vLLM · 0.8", Family: "vllm", Kind: "local_installation", Path: "/engines/vllm.json"},
				{Name: "PolyStrata · 0.2", Family: "polystrata", Kind: "local_installation", Path: "/engines/poly.json"},
			},
			Models: []core.ModelAsset{
				{Name: "Qwen3-14B.gguf", Format: "gguf", Available: true, Architecture: "unsupported_poly", SizeBytes: &size9G, ContextLength: &maxCtx, Path: "/models/Qwen3-14B.gguf"},
				{Name: "Qwen3-14B-MLX", Format: "directory", Available: true, Architecture: "qwen3", SizeBytes: &size9G, ContextLength: &maxCtx, Path: "/models/Qwen3-14B-MLX"},
			},
		},
		checks: core.EngineCheckOverview{
			Supported: true,
			Engines: map[string]core.EngineEligibility{
				"llama.cpp · Metal": {State: core.EngineCheckEligible, Family: "llama-cpp"},
				"MLX-LM · 0.32":     {State: core.EngineCheckEligible, Family: "mlx-lm"},
				"vLLM · 0.8":        {State: core.EngineCheckEligible, Family: "vllm"},
				"PolyStrata · 0.2":  {State: core.EngineCheckEligible, Family: "polystrata"},
			},
		},
	}

	// 1. All 4 usable standalone engines remain selectable even when a GGUF model was active.
	s.model = "Qwen3-14B.gguf"
	s.openServiceParamsDrawerForNew()
	engOpts := s.availableStandaloneEngineOptions()
	if len(engOpts) != 4 {
		t.Fatalf("expected all 4 eligible standalone engines visible, got %+v", engOpts)
	}
	if s.serviceParams.engine != "llama.cpp · Metal" || s.serviceParams.model != "Qwen3-14B.gguf" {
		t.Fatalf("unexpected initial selection: %+v", s.serviceParams)
	}

	tt := ui.NewTester(s.view, 1280, 1400)
	tt.Frame()

	// 2. Switching engine to MLX-LM automatically filters compatible models to directory format.
	s.serviceParams.engine = "MLX-LM · 0.32"
	tt.Frame()
	if s.serviceParams.model != "Qwen3-14B-MLX" {
		t.Fatalf("expected model to auto-switch to compatible directory model, got %q", s.serviceParams.model)
	}

	// 3. Switching engine to PolyStrata with 0 compatible models clears model and offers actionable Library navigation.
	s.serviceParams.engine = "PolyStrata · 0.2"
	tt.Frame()
	if s.serviceParams.model != "" || !tt.HasText(l10n.TR("services.empty.go_library")) {
		t.Fatalf("expected empty compatible model guidance with Library CTA, model=%q texts=%v", s.serviceParams.model, tt.Texts())
	}

	// 4. Switch back to llama.cpp, apply Low-Memory tier, verify KV flags + lower KV memory estimate + conflict detection.
	s.serviceParams.engine = "llama.cpp · Metal"
	tt.Frame()
	_, _, kvFP16 := s.estimateLocalMemoryBudgetWithFactor(s.serviceParams.model, s.serviceParams.engine, 65536, nil, s.serviceParamsKVFactor())
	s.applyServiceParamsTier(serviceParamsTierMemory)
	_, _, kvQ8 := s.estimateLocalMemoryBudgetWithFactor(s.serviceParams.model, s.serviceParams.engine, 65536, nil, s.serviceParamsKVFactor())
	if !(kvQ8 < kvFP16) {
		t.Fatalf("expected Q8_0 KV factor to lower KV memory estimate: q8=%v fp16=%v", kvQ8, kvFP16)
	}

	s.serviceParams.extraArgsText = "-c 4096 --temp 0.7"
	conflicts := s.detectServiceExtraArgsConflicts(s.serviceParams.extraArgsText)
	if len(conflicts) != 1 {
		t.Fatalf("expected 1 conflict for -c override, got %v", conflicts)
	}

	modelAsset, hasModel := s.findModelAsset(s.serviceParams.model)
	req, errMsg := s.parseServiceParamsRequest(modelAsset, hasModel)
	if errMsg != "" || !slices.Contains(req.ExtraArgs, "-ctk") || !slices.Contains(req.ExtraArgs, "q8_0") {
		t.Fatalf("expected structured Q8_0 KV flags in ExtraArgs, err=%q req=%+v", errMsg, req)
	}
	cmd := s.buildServiceParamsCommandPreview(modelAsset, hasModel, req)
	if !strings.Contains(cmd, "llama-server") || !strings.Contains(cmd, "-ctk q8_0") {
		t.Fatalf("expected live command preview to include llama-server and -ctk q8_0, got %q", cmd)
	}

	// 5. Named preset saving and Benchmark handoff.
	if !s.saveServicePresetWithName(req, "64K Q8") {
		t.Fatal("expected named preset save to succeed")
	}
	if len(s.lookupServicePresets(req.Model, req.Engine)) == 0 {
		t.Fatal("expected saved named preset in lookup")
	}
	s.handoffServiceParamsToBenchmark(req)
	if s.serviceParams.open || s.selected != "benchmarks" || !s.benchFlowOpen || s.engine != req.Engine || s.model != req.Model {
		t.Fatalf("expected benchmark handoff to navigate with selected pair: page=%q open=%v engine=%q model=%q", s.selected, s.benchFlowOpen, s.engine, s.model)
	}
}

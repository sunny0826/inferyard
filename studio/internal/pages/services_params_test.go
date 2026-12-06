package pages

import (
	"slices"
	"strings"
	"testing"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func TestServiceParamsEngineFirstCascadeTiersRoundTripAndNamedPresets(t *testing.T) {
	maxCtx := int64(131072)
	size9G := int64(9 << 30)
	s := &viewState{
		selected:       "services",
		serveSupported: true,
		loaded:         true,
		registry: core.Registry{
			Engines: []core.EngineAsset{
				{Name: "llama.cpp · Metal", Family: "llama-cpp", Distribution: "PrismML", Path: "/engines/llama-server"},
				{Name: "mlx-lm · 0.32", Family: "mlx-lm", Kind: "local_installation", Path: "/engines/mlx.json"},
				{Name: "vLLM · 0.8", Family: "vllm", Kind: "local_installation", Path: "/engines/vllm.json"},
				{Name: "PolyStrata · 0.2", Family: "polystrata", Kind: "local_installation", Path: "/engines/poly.json"},
			},
			Models: []core.ModelAsset{
				{Name: "Qwen3-14B.gguf", Format: "gguf", Available: true, Architecture: "unsupported_poly", SizeBytes: &size9G, ContextLength: &maxCtx, Path: "/models/Qwen3-14B.gguf"},
				{Name: "Qwen2.5-7B-Instruct", Format: "directory", Available: true, Architecture: "qwen2", SizeBytes: &size9G, ContextLength: &maxCtx, Path: "/models/Qwen2.5-7B-Instruct"},
			},
		},
		checks: core.EngineCheckOverview{
			Supported: true,
			Engines: map[string]core.EngineEligibility{
				"llama.cpp · Metal": {State: core.EngineCheckEligible, Family: "llama-cpp"},
				"mlx-lm · 0.32":     {State: core.EngineCheckEligible, Family: "mlx-lm"},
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

	tt := testUI(s.view, 1280, 1400)
	tt.Frame()

	// 2. Switching engine to MLX-LM automatically filters compatible models to directory format.
	s.serviceParams.engine = "mlx-lm · 0.32"
	tt.Frame()
	if s.serviceParams.model != "Qwen2.5-7B-Instruct" {
		t.Fatalf("expected model to auto-switch to compatible directory model, got %q", s.serviceParams.model)
	}

	// 3. PolyStrata with 0 compatible models clears model and routes Go to Library to libraryTabModels (0).
	s.serviceParams.engine = "PolyStrata · 0.2"
	s.libraryTab = libraryTabRecommended
	tt.Frame()
	if s.serviceParams.model != "" || !tt.HasText(l10n.TR("services.empty.go_library")) {
		t.Fatalf("expected empty compatible model guidance with Library CTA, model=%q texts=%v", s.serviceParams.model, tt.Texts())
	}
	settleMotion(tt)
	click(t, tt, l10n.TR("services.empty.go_library"))
	tt.Frame()
	if s.selected != "library" || s.libraryTab != libraryTabModels {
		t.Fatalf("expected Go to Library to land on libraryTabModels (%d), got page=%q tab=%d", libraryTabModels, s.selected, s.libraryTab)
	}

	// 4. Lossless round-trip of non-dropdown extra_args (-fa auto, single -ctk q8_0, --gpu-memory-utilization 0.80).
	s.selected = "services"
	s.openServiceParamsDrawerForPreset(core.ServicePreset{
		Model:       "Qwen3-14B.gguf",
		Engine:      "llama.cpp · Metal",
		ContextSize: 16384,
		ExtraArgs:   []string{"-fa", "auto", "-ctk", "q8_0"},
	})
	if s.serviceParams.flashAttn || s.serviceParams.kvCacheType != "" || s.serviceParams.extraArgsText != "-fa auto -ctk q8_0" {
		t.Fatalf("expected non-dropdown llama flags preserved verbatim, got %+v", s.serviceParams)
	}
	s.openServiceParamsDrawerForPreset(core.ServicePreset{
		Model:       "Qwen2.5-7B-Instruct",
		Engine:      "vLLM · 0.8",
		ContextSize: 32768,
		ExtraArgs:   []string{"--gpu-memory-utilization", "0.80", "--kv-cache-dtype", "fp8", "--max-num-seqs", "256", "--enforce-eager"},
	})
	if s.serviceParams.vllmMemUtil != "" || s.serviceParams.extraArgsText != "--gpu-memory-utilization 0.80 --enforce-eager" {
		t.Fatalf("expected 0.80 preserved in extraArgsText without eating value, got %+v", s.serviceParams)
	}
	vllmModel, hasVLLMModel := s.findModelAsset("Qwen2.5-7B-Instruct")
	winVLLMModel := vllmModel
	winVLLMModel.Path = `C:\models\Qwen2.5-7B-Instruct`
	vllmReq, vllmErr := s.parseServiceParamsRequest(winVLLMModel, hasVLLMModel)
	if vllmErr != "" {
		t.Fatalf("unexpected vLLM parse error: %q", vllmErr)
	}
	vllmCmd := s.buildServiceParamsCommandPreview(winVLLMModel, hasVLLMModel, vllmReq)
	if !strings.Contains(vllmCmd, "--served-model-name Qwen2.5-7B-Instruct") || strings.Count(vllmCmd, "--gpu-memory-utilization") != 1 || !strings.Contains(vllmCmd, "--gpu-memory-utilization 0.80") {
		t.Fatalf("expected dotted Windows directory served-model-name and deduplicated --gpu-memory-utilization in preview, got %q", vllmCmd)
	}
	s.applyServiceParamsTier(serviceParamsTierBalanced)
	if s.serviceParams.extraArgsText != "--enforce-eager" {
		t.Fatalf("expected switching to Balanced to strip --gpu-memory-utilization 0.80 while keeping --enforce-eager, got %q", s.serviceParams.extraArgsText)
	}
	s.serviceParams.vllmTP = "4"
	s.resetServiceParamsToDefault()
	if s.serviceParams.vllmTP != "" || s.serviceParams.vllmMemUtil != "" || s.serviceParams.vllmMaxSeqs != "" {
		t.Fatalf("expected reset defaults to clear all vLLM overrides, got %+v", s.serviceParams)
	}
	// Default preview (no custom memory cap) must keep the vLLM Metal-safe default.
	s.serviceParams.engine = "vLLM · 0.8"
	s.serviceParams.model = "Qwen2.5-7B-Instruct"
	s.setServiceContextValue(vllmModel, hasVLLMModel, 32768)
	defReq, defErr := s.parseServiceParamsRequest(vllmModel, hasVLLMModel)
	if defErr != "" {
		t.Fatalf("unexpected default vLLM parse error: %q", defErr)
	}
	defCmd := s.buildServiceParamsCommandPreview(vllmModel, hasVLLMModel, defReq)
	if strings.Count(defCmd, "--gpu-memory-utilization") != 1 || !strings.Contains(defCmd, "--gpu-memory-utilization 0.40") {
		t.Fatalf("expected default preview to carry --gpu-memory-utilization 0.40 once, got %q", defCmd)
	}

	// 5. Switch back to llama.cpp, verify Windows path round-trip, KV memory estimate, conflict warning, and primary flag rejection.
	s.openServiceParamsDrawerForNew()
	s.serviceParams.engine = "llama.cpp · Metal"
	s.serviceParams.model = "Qwen3-14B.gguf"
	tt.Frame()
	_, _, kvFP16 := s.estimateLocalMemoryBudgetWithFactor(s.serviceParams.model, s.serviceParams.engine, 65536, nil, s.serviceParamsKVFactor())
	s.applyServiceParamsTier(serviceParamsTierMemory)
	_, _, kvQ8 := s.estimateLocalMemoryBudgetWithFactor(s.serviceParams.model, s.serviceParams.engine, 65536, nil, s.serviceParamsKVFactor())
	if !(kvQ8 < kvFP16) {
		t.Fatalf("expected Q8_0 KV factor to lower KV memory estimate: q8=%v fp16=%v", kvQ8, kvFP16)
	}

	modelAsset, hasModel := s.findModelAsset(s.serviceParams.model)
	for _, badPrimary := range []string{"--port 9000", "-c 4096", "--max-model-len 8192"} {
		s.serviceParams.extraArgsText = badPrimary
		if _, errMsg := s.parseServiceParamsRequest(modelAsset, hasModel); errMsg == "" {
			t.Fatalf("expected %q in extraArgsText to be rejected by form validation", badPrimary)
		}
	}

	s.serviceParams.extraArgsText = `--chat-template-file 'C:\models\chat.jinja' -ngl 20`
	if conflicts := s.detectServiceExtraArgsConflicts(s.serviceParams.extraArgsText); len(conflicts) != 1 {
		t.Fatalf("expected 1 conflict for -ngl override, got %v", conflicts)
	}
	req, errMsg := s.parseServiceParamsRequest(modelAsset, hasModel)
	if errMsg != "" || !slices.Contains(req.ExtraArgs, "-ctk") || !slices.Contains(req.ExtraArgs, `C:\models\chat.jinja`) {
		t.Fatalf("expected structured Q8_0 KV flags and Windows path in ExtraArgs, err=%q req=%+v", errMsg, req)
	}
	s.populateServiceParamsFromPreset(core.ServicePreset{Model: req.Model, Engine: req.Engine, ContextSize: req.ContextSize, ExtraArgs: req.ExtraArgs})
	req2, errMsg2 := s.parseServiceParamsRequest(modelAsset, hasModel)
	if errMsg2 != "" || !slices.Contains(req2.ExtraArgs, `C:\models\chat.jinja`) {
		t.Fatalf("expected Windows backslash path to survive 2nd save round-trip, err=%q extra=%v", errMsg2, req2.ExtraArgs)
	}
	cmd := s.buildServiceParamsCommandPreview(modelAsset, hasModel, req2)
	if !strings.Contains(cmd, "-ctk q8_0") || !strings.Contains(cmd, "<auto-port>") {
		t.Fatalf("expected command preview with -ctk q8_0 and <auto-port>, got %q", cmd)
	}

	// 6. Named preset editing, running-service drawer reopen, and launching preserve default preset without overwriting it.
	s.upsertRecentServiceLocal(core.ServicePreset{Model: "Qwen3-14B.gguf", Engine: "llama.cpp · Metal", ContextSize: 8192})
	if !s.saveServicePresetWithName(req2, "64K Q8") {
		t.Fatal("expected named preset save to succeed")
	}
	s.applyServiceParamsTier(serviceParamsTierThroughput)
	if s.serviceParams.presetChoice != "64K Q8" {
		t.Fatalf("expected presetChoice preserved across tier switch, got %q", s.serviceParams.presetChoice)
	}
	s.openServiceParamsDrawerForService(core.EngineState{
		ServiceID:   core.ServiceIDFor("Qwen3-14B.gguf", "llama.cpp · Metal"),
		Origin:      core.EngineOriginStandalone,
		ModelName:   "Qwen3-14B.gguf",
		EngineName:  "llama.cpp · Metal",
		PresetName:  "64K Q8",
		ContextSize: req2.ContextSize,
		ExtraArgs:   req2.ExtraArgs,
	})
	if s.serviceParams.presetChoice != "64K Q8" {
		t.Fatalf("expected running service opened from named preset to retain presetChoice '64K Q8', got %q", s.serviceParams.presetChoice)
	}
	s.openServiceParamsDrawerFromExitNotice(core.ServiceExitNotice{
		Model:       "Qwen3-14B.gguf",
		Engine:      "llama.cpp · Metal",
		ContextSize: req2.ContextSize,
		ExtraArgs:   req2.ExtraArgs,
	})
	if s.serviceParams.presetChoice != "64K Q8" {
		t.Fatalf("expected exit notice matching named preset to retain presetChoice '64K Q8', got %q", s.serviceParams.presetChoice)
	}

	// 7. Preset mode blocks incompatible engine selection.
	s.openServiceParamsDrawerForPreset(core.ServicePreset{
		PresetName:  "64K Q8",
		Model:       "Qwen3-14B.gguf",
		Engine:      "llama.cpp · Metal",
		ContextSize: 65536,
	})
	s.serviceParams.engine = "mlx-lm · 0.32"
	tt.Frame()
	if s.serviceParams.engine == "mlx-lm · 0.32" {
		t.Fatalf("expected preset mode to reject incompatible MLX-LM engine for GGUF model, got %q", s.serviceParams.engine)
	}
}

package pages

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
)

func TestMlxLMStandalonePairingAndContextReuse(t *testing.T) {
	dirModel := core.ModelAsset{Name: "Qwen3-4B-MLX", Path: "/models/Qwen3-4B-MLX", Format: "directory", Available: true}
	ggufModel := core.ModelAsset{Name: "Qwen3-4B.gguf", Path: "/models/Qwen3-4B.gguf", Format: "gguf", Available: true}
	mlxEng := core.EngineAsset{Name: "mlx-lm · 0.32.2", Family: "mlx-lm", Kind: "local_installation", Path: "/ws/engines/mlx-lm-0.32.2/installation.json"}
	llamaEng := core.EngineAsset{Name: "llama-prism", Family: "llama-cpp", Path: "/ws/engines/llama-prism/llama-server"}

	s := newRegistryState("models", []core.EngineAsset{llamaEng, mlxEng}, []core.ModelAsset{dirModel, ggufModel})
	s.engine = mlxEng.Name
	if opts := s.standaloneEngineOptions(dirModel); len(opts) != 1 || opts[0].Value != mlxEng.Name {
		t.Fatalf("expected mlx-lm standalone option for directory model, got %+v", opts)
	}
	s.openStandaloneDrawer(dirModel, false)
	if !s.standalone.drawerOpen || s.standalone.engineName != mlxEng.Name {
		t.Fatalf("expected standalone drawer to select %q, got %+v", mlxEng.Name, s.standalone)
	}

	svc := runningStandaloneSvc("", dirModel.Name, mlxEng.Name, "mlx-lm", 4096, 18080)
	svc.Model, svc.Pid = dirModel.Path, 4242
	s.managedServices = []core.EngineState{svc}
	if _, ok := s.reusableStandaloneService(dirModel.Name, mlxEng.Name); ok {
		t.Fatal("expected mlx-lm standalone service to require handoff rather than direct benchmark reuse")
	}
	if !s.standaloneRunningForBenchmarkConflict() {
		t.Fatal("expected active mlx-lm standalone service to trigger benchmark conflict handoff")
	}

	strataModel := core.ModelAsset{Name: "pack-only", Format: "strata_pack", Available: true}
	tt := testUI(func(c *ui.Context) {
		s.renderModelStandalonePrimaryAction(c, strataModel, len(s.standaloneEngineOptions(strataModel)) > 0)
	}, 800, 200)
	tt.Frame()
	if btn := requireRole(t, tt, ui.RoleButton, l10n.TR("common.start")+" · "+strataModel.Name); !btn.Disabled || btn.Description != l10n.TR("models.serve.drawer.no_engine") {
		t.Fatalf("expected incompatible model start button disabled with no_engine reason, got %+v", btn)
	}
}

func TestStandaloneEngineFilteringAndDefaults(t *testing.T) {
	engines := []core.EngineAsset{
		{Name: "llama-eligible", Family: "llama-cpp"},
		{Name: "llama-ineligible", Family: "llama-cpp"},
		{Name: "omlx", Family: "omlx"},
		{Name: "mlx", Family: "mlx-lm"},
		{Name: "vllm-ok", Family: "vllm"},
		{Name: "ps-ok", Family: "polystrata"},
	}
	s := newRegistryState("models", engines, nil)
	s.engine = "llama-eligible"
	s.checks.Engines["llama-ineligible"] = core.EngineEligibility{State: core.EngineCheckIneligible}

	gguf := core.ModelAsset{Name: "qwen.gguf", Format: "gguf", Architecture: "qwen35moe", Available: true}
	opts := s.standaloneEngineOptions(gguf)
	if len(opts) != 2 || opts[0].Value != "llama-eligible" || opts[1].Value != "ps-ok" {
		t.Fatalf("unexpected GGUF engine options: %+v", opts)
	}
	if def := firstStandaloneEngine(opts); def != "llama-eligible" {
		t.Fatalf("default engine=%q want llama-eligible", def)
	}
	dirOpts := s.standaloneEngineOptions(core.ModelAsset{Name: "hf-dir", Format: "directory", Available: true})
	if len(dirOpts) != 3 || dirOpts[0].Value != "omlx" || dirOpts[1].Value != "mlx" || dirOpts[2].Value != "vllm-ok" {
		t.Fatalf("expected [omlx, mlx, vllm-ok] for directory model, got %+v", dirOpts)
	}
	hfQuantOpts := s.standaloneEngineOptions(core.ModelAsset{Name: "hf-quant", Format: "directory", QuantFormat: "hf_quant", Available: true})
	if len(hfQuantOpts) != 1 || hfQuantOpts[0].Value != "vllm-ok" {
		t.Fatalf("expected omlx and mlx-lm to reject hf_quant directory model, got %+v", hfQuantOpts)
	}
}

func TestPrismOnlyGGUFRejectsUpstreamAndOMLXAndReconcilesToPrism(t *testing.T) {
	ptq1 := core.ModelAsset{Name: "Ternary-Bonsai-2.5-27B-PTQ1_0.gguf", Path: "/models/Ternary-Bonsai-2.5-27B-PTQ1_0.gguf", Format: "gguf", Available: true}
	pq2 := core.ModelAsset{Name: "Ternary-Bonsai-2.5-27B-PQ2_0.gguf", Path: "/models/Ternary-Bonsai-2.5-27B-PQ2_0.gguf", Format: "gguf", Architecture: "qwen35", Available: true}
	upstream := core.EngineAsset{Name: "llama-server · b11146", Family: "llama-cpp", Kind: "local_installation", Version: "b11146", Distribution: "ggml-org"}
	omlx := core.EngineAsset{Name: "oMLX · 0.8.5", Family: "omlx", Kind: "local_installation", Version: "0.8.5"}
	polystrata := core.EngineAsset{Name: "PolyStrata · v0.2.20-poly.5", Family: "polystrata", Kind: "local_installation", Version: "v0.2.20-poly.5"}
	prism := core.EngineAsset{Name: "llama-cpp-prism · llama-server", Family: "llama-cpp", Version: "prism-b12232-f702476", Distribution: "PrismML"}

	for _, m := range []core.ModelAsset{ptq1, pq2} {
		for _, rej := range []core.EngineAsset{upstream, omlx, polystrata} {
			if core.CompatibleStandaloneEngine(m, rej) || compatibleBenchmarkEngine(m, rej) {
				t.Fatalf("expected %s to reject %s", rej.Name, m.Name)
			}
		}
		if !core.CompatibleStandaloneEngine(m, prism) || !compatibleBenchmarkEngine(m, prism) {
			t.Fatalf("expected PrismML llama.cpp to accept %s", m.Name)
		}
	}

	opt := starterOption{Engine: "llama-cpp", Backend: "metal", ModelID: "model-bonsai-2.5-27b-ptq1"}
	s := newRegistryState("dashboard", []core.EngineAsset{upstream}, nil)
	if s.isStarterEngineInstalled(opt) {
		t.Fatal("upstream ggml-org engine must not satisfy PTQ1_0 starter requirement")
	}
	s.registry.Engines, s.checks = []core.EngineAsset{prism}, eligibleChecks(prism)
	if !s.isStarterEngineInstalled(opt) {
		t.Fatal("PrismML engine should satisfy PTQ1_0 starter requirement")
	}
}

func TestQwen4GGUFRequiresUpstreamB12969PlusAndRoutesStarterToB12973(t *testing.T) {
	qwen4 := core.ModelAsset{Name: "Qwen4 35B A3B", Path: "/models/qwen4-35b-a3b-q4km/Qwen4-35B-A3B-Q4_K_M.gguf", Format: "gguf", Architecture: "qwen4exp", Available: true}
	prism := core.EngineAsset{Name: "llama-cpp-prism-b12232 · llama-server", Family: "llama-cpp", Version: "prism-b12232-f702476", Distribution: "PrismML"}
	oldUpstream := core.EngineAsset{Name: "llama-cpp-upstream-1.1.0", Family: "llama-cpp", Path: "/engines/llama-cpp-upstream-1.1.0/installation.json", Distribution: "ggml-org"}
	newUpstream := core.EngineAsset{Name: "llama-cpp-upstream-b12973 · llama-server", Family: "llama-cpp", Version: "b12973", Distribution: "ggml-org"}
	polystrata := core.EngineAsset{Name: "PolyStrata · 0.2.20-poly.9", Family: "polystrata", Version: "0.2.20-poly.9"}

	if compatibleBenchmarkEngine(qwen4, prism) || compatibleBenchmarkEngine(qwen4, oldUpstream) || compatibleBenchmarkEngine(qwen4, polystrata) {
		t.Fatal("expected PrismML b12232, upstream 1.1.0, and PolyStrata rejected for Qwen4 GGUF")
	}
	if !compatibleBenchmarkEngine(qwen4, newUpstream) || !compatibleBenchmarkEngine(qwen4, core.EngineAsset{}) {
		t.Fatal("expected upstream b12973 and empty placeholder compatible with Qwen4 GGUF")
	}

	opt := starterOption{Engine: "llama-cpp", Backend: "metal", ModelID: "model-qwen4-35b-a3b-q4km", ModelTitle: "Qwen4-35B-A3B-Q4_K_M (GGUF)"}
	s := readyState("dashboard")
	s.registry.Engines = []core.EngineAsset{prism, oldUpstream}
	s.checks = core.EngineCheckOverview{
		Supported: true,
		Engines: map[string]core.EngineEligibility{
			prism.Name:       {State: core.EngineCheckEligible, Family: "llama-cpp", Release: "prism-b12232-f702476", Modes: map[string]bool{"metal": true}},
			oldUpstream.Name: {State: core.EngineCheckEligible, Family: "llama-cpp", Version: "1.1.0", Modes: map[string]bool{"metal": true}},
		},
	}
	if s.isStarterEngineInstalled(opt) {
		t.Fatal("PrismML b12232 and llama.cpp 1.1.0 must not satisfy Qwen4 starter engine check")
	}

	checkedCustom := core.EngineAsset{Name: "custom · llama-server", Family: "llama-cpp", Path: "/usr/local/bin/llama-server"}
	s.registry.Models, s.registry.Engines = []core.ModelAsset{qwen4}, []core.EngineAsset{checkedCustom}
	s.checks.Engines = map[string]core.EngineEligibility{
		checkedCustom.Name: {State: core.EngineCheckEligible, Family: "llama-cpp", Release: "b12973-59b716523", Modes: map[string]bool{"metal": true}},
	}
	if !s.isStarterEngineInstalled(opt) {
		t.Fatal("checked llama-server reporting b12973 should satisfy Qwen4 starter engine check")
	}
	if opts := s.standaloneEngineOptions(qwen4); len(opts) != 1 || opts[0].Value != checkedCustom.Name {
		t.Fatalf("standaloneEngineOptions(qwen4) = %+v, want [%q]", opts, checkedCustom.Name)
	}
	if got := s.resolveCompatibleEngineForModel(qwen4.Name); got != checkedCustom.Name {
		t.Fatalf("resolveCompatibleEngineForModel(qwen4) = %q, want %q", got, checkedCustom.Name)
	}

	for _, tc := range []struct{ platform, backend, wantSubstr string }{
		{"darwin/arm64", "metal", "llama-b12973-bin-macos-arm64.tar.gz"},
		{"linux/amd64", "cuda", "llama-b12973-bin-ubuntu-cuda-12.8-x64.tar.gz"},
		{"linux/amd64", "cpu", "llama-b12973-bin-ubuntu-x64.tar.gz"},
		{"windows/amd64", "cpu", ""},
		{"windows/amd64", "cuda", ""},
		{"darwin/amd64", "cpu", ""},
	} {
		o := starterOption{Engine: "llama-cpp", Backend: tc.backend, ModelID: "model-qwen4-35b-a3b-q4km"}
		got := starterDirectEngineURL(core.StarterRecommendation{}, tc.platform, o)
		if tc.wantSubstr == "" && got != "" {
			t.Errorf("platform=%s backend=%s got %q, want empty", tc.platform, tc.backend, got)
		} else if tc.wantSubstr != "" && !strings.Contains(got, tc.wantSubstr) {
			t.Errorf("platform=%s backend=%s got %q, want %q", tc.platform, tc.backend, got, tc.wantSubstr)
		}
	}

	reg := core.DefaultEngineCatalog()
	for _, tc := range []struct {
		platform, backend, wantBuild string
	}{
		{"darwin/arm64", "metal", "engine-upstream-b12973-macos-arm64"},
		{"windows/amd64", "cpu", "engine-upstream-b12973-win-x64"},
	} {
		o := starterOption{Engine: "llama-cpp", Backend: tc.backend, ModelID: "model-qwen4-35b-a3b-q4km", ModelTitle: "Qwen4-35B-A3B-Q4_K_M (GGUF)"}
		if famID, relID, buildID := starterDirectDrawerTarget(reg, tc.platform, o); famID != "llama-cpp" || relID != "llama-cpp-upstream-b12973" || buildID != tc.wantBuild {
			t.Fatalf("starterDirectDrawerTarget(%s) = (%q, %q, %q), want %q", tc.platform, famID, relID, buildID, tc.wantBuild)
		}
	}
}

func TestStrataWizardServiceSelectionAndBrandIcons(t *testing.T) {
	found := false
	for _, option := range localEngineFamilyOptions {
		if option.Value == "strata" {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("local engine wizard does not offer Strata")
	}

	engine := core.EngineAsset{Name: "Strata", Family: "strata", Kind: "local_installation"}
	model := core.ModelAsset{Name: "qwen4-compact", Format: "strata_pack", Available: true}
	s := newRegistryState("services", []core.EngineAsset{engine}, []core.ModelAsset{model})
	if got := s.serviceParamsEngineFamily("Strata"); got != "strata" {
		t.Fatalf("Strata service family = %q", got)
	}
	if got := serviceParamsFormatKeyForFamily("strata"); got != "services.params.format.strata" {
		t.Fatalf("Strata service format key = %q", got)
	}
	if models := s.compatibleModelsForStandaloneEngine(engine.Name); len(models) != 1 || models[0].Name != model.Name {
		t.Fatalf("Strata service selector omitted prepared config: %+v", models)
	}

	for _, tc := range []struct {
		name  string
		dark  bool
		want  *ui.SVG
		color bool
	}{
		{"strata", false, svgBrandStrataLight, true},
		{"strata", true, svgBrandStrataDark, true},
		{"Strata · v0.2.26", false, svgBrandStrataLight, true},
		{"Strata · v0.2.26", true, svgBrandStrataDark, true},
		{"polystrata", false, svgBrandPolyStrata, true},
		{"polystrata", true, svgBrandPolyStrata, true},
		{"PolyStrata · 0.1.0", false, svgBrandPolyStrata, true},
	} {
		if got, color := resolveBrandEngineIcon(tc.name, tc.dark); got != tc.want || color != tc.color {
			t.Errorf("resolveBrandEngineIcon(%q, dark=%v) = (%v, %v), want (%v, %v)", tc.name, tc.dark, got, color, tc.want, tc.color)
		}
	}
	if got := engineFamilyTitle("strata", "polystrata_server"); got != "Strata" {
		t.Fatalf("engineFamilyTitle(strata) = %q, want Strata", got)
	}
	if !hasSelectOption(localEngineFamilyOptions, "omlx") || hasSelectOption(localEngineFamilyOptions, "lmstudio") {
		t.Fatalf("unexpected localEngineFamilyOptions: %+v", localEngineFamilyOptions)
	}
	if got := s.serviceParamsEngineFamily("oMLX · 0.8.5"); got != "omlx" {
		t.Fatalf("serviceParamsEngineFamily(oMLX) = %q, want omlx", got)
	}
	if got := engineFamilyTitle("omlx", ""); got != "oMLX" {
		t.Fatalf("engineFamilyTitle(omlx) = %q, want oMLX", got)
	}
	if u, canOpen, reason := engineWebUIInfo(core.EngineState{Family: "omlx", State: "running", Endpoint: "http://127.0.0.1:8000"}); !canOpen || reason != "" || u != "http://127.0.0.1:8000/admin" {
		t.Fatalf("unexpected oMLX Web UI info: url=%q canOpen=%v reason=%q", u, canOpen, reason)
	}
}

func TestStrataAndNInferCommandPreviewDefaultsAndStarterSourceURLMatch(t *testing.T) {
	strataEng := core.EngineAsset{Name: "Strata · v0.2.26", Family: "strata", Kind: "local_installation", Path: "/ws/engines/strata-v0.2.26/installation.json"}
	polyEng := core.EngineAsset{Name: "PolyStrata · v0.2.20-poly.9", Family: "polystrata", Kind: "local_installation", Path: "/ws/engines/polystrata/installation.json"}
	llamaEng := core.EngineAsset{Name: "llama.cpp · b12977", Family: "llama-cpp", Version: "b12977", Distribution: "ggml-org", Path: "/ws/engines/llama-cpp-b12977/llama-server"}
	mlxEng := core.EngineAsset{Name: "mlx-lm · 0.32.2", Family: "mlx-lm", Kind: "local_installation", Backend: "metal", Path: "/ws/engines/mlx-lm/installation.json"}
	vllmEng := core.EngineAsset{Name: "vLLM · 0.31.0", Family: "vllm", Kind: "local_installation", Backend: "metal", Path: "/ws/engines/vllm/installation.json"}
	ninferEng := core.EngineAsset{Name: "NInfer · 0.19", Family: "ninfer", Kind: "local_installation", Path: "/ws/engines/ninfer/installation.json"}

	qwen4GGUF := core.ModelAsset{Name: "Qwen4-35B-A3B-Q4_K_M.gguf", Format: "gguf", Architecture: "qwen4exp", Path: "/models/qwen4/Qwen4-35B-A3B-Q4_K_M.gguf", Available: true}
	gemmaGGUF := core.ModelAsset{Name: "Gemma-4-26B.gguf", Format: "gguf", Architecture: "gemma4", Path: "/models/gemma4/Gemma-4-26B.gguf", Available: true}
	mlxDir := core.ModelAsset{Name: "qwen3.5-9b-mlx", Format: "directory", QuantFormat: "mlx", Path: "/models/qwen3.5-9b-mlx", SourceURL: "https://modelscope.cn/models/mlx-community/Qwen3.5-9B-MLX-4bit", Available: true}
	strataPack := core.ModelAsset{Name: "qwen4-35b-a3b-balanced", Format: "strata_pack", PackFamily: "strata", Path: "/models/Strata-data/strata-qwen4.json", Available: true}
	ninferModel := core.ModelAsset{Name: "bonsai.ninfer", Format: "ninfer", Path: "/models/bonsai.ninfer", Available: true}

	// Put Strata & PolyStrata first (simulating newest mtime); default choice must still prefer llama.cpp.
	s := newRegistryState("services", []core.EngineAsset{strataEng, polyEng, vllmEng, mlxEng, llamaEng, ninferEng}, []core.ModelAsset{qwen4GGUF, gemmaGGUF, mlxDir, strataPack, ninferModel})
	if got := s.defaultServiceEngineChoice(); got != llamaEng.Name {
		t.Fatalf("defaultServiceEngineChoice() = %q, want %q", got, llamaEng.Name)
	}
	if got := firstStandaloneEngine(s.standaloneEngineOptions(gemmaGGUF)); got != llamaEng.Name {
		t.Fatalf("firstStandaloneEngine(gemma4) = %q, want %q", got, llamaEng.Name)
	}
	if got := firstStandaloneEngine(s.standaloneEngineOptions(mlxDir)); got != mlxEng.Name {
		t.Fatalf("firstStandaloneEngine(mlxDir) = %q, want %q", got, mlxEng.Name)
	}

	s.serviceParams.engine = strataEng.Name
	if cmd := s.buildServiceParamsCommandPreview(strataPack, true, core.StandaloneStartRequest{ContextSize: 8192}); !strings.Contains(cmd, "serve/server.py --engine strata") || strings.Contains(cmd, "llama-server") {
		t.Fatalf("unexpected Strata command preview: %q", cmd)
	}
	s.serviceParams.engine = ninferEng.Name
	if cmd := s.buildServiceParamsCommandPreview(ninferModel, true, core.StandaloneStartRequest{ContextSize: 8192}); !strings.Contains(cmd, "ninfer-kvmem-server") || !strings.Contains(cmd, "--model-id bonsai ") || strings.Contains(cmd, "llama-server") {
		t.Fatalf("unexpected NInfer command preview: %q", cmd)
	}
	if got := serviceParamsFormatKeyForFamily("ninfer"); got != "services.params.format.ninfer" {
		t.Fatalf("serviceParamsFormatKeyForFamily(ninfer) = %q", got)
	}

	opt := starterOption{Engine: "mlx-lm", ModelID: "model-qwen3.5-9b-mlx-4bit", ModelFormat: "directory"}
	if !s.hasStarterModelInstalled(opt) {
		t.Fatal("expected qwen3.5-9b-mlx matched as installed via SourceURL")
	}
	ggufLookalike := core.ModelAsset{Name: "Qwen3.5-9B-MLX-4bit.gguf", Format: "gguf", Path: "/models/Qwen3.5-9B-MLX-4bit.gguf", Available: true}
	otherOrgDir := core.ModelAsset{Name: "Qwen3.5-9B-MLX-4bit", Format: "directory", Path: "/models/other-org-qwen", SourceURL: "https://huggingface.co/other-org/Qwen3.5-9B-MLX-4bit", Available: true}
	wrongOnly := newRegistryState("downloads", []core.EngineAsset{mlxEng}, []core.ModelAsset{ggufLookalike, otherOrgDir})
	if wrongOnly.hasStarterModelInstalled(opt) {
		t.Fatal("directory starter must not match GGUF file or different-org directory SourceURL")
	}
	if _, ok := wrongOnly.matchStarterInstalledModel(opt); ok {
		t.Fatal("directory starter launch match must not fall back to fuzzy title on GGUF or different-org directory")
	}
	if wrongOnly.isRemoteStarterOptionReady(inferyard.AssetScan{
		Models: []inferyard.ScannedModel{{Name: ggufLookalike.Name, Path: ggufLookalike.Path, Format: "gguf", Available: true}},
	}, opt, "Qwen3.5-9B-MLX-4bit", "") {
		t.Fatal("remote directory starter ready check must not match GGUF file")
	}

	vllmCPU := core.EngineAsset{Name: "vLLM · 0.31.0 (CPU)", Family: "vllm", Kind: "local_installation", Backend: "cpu", Path: "/ws/engines/vllm-cpu/installation.json"}
	vllmMetalOpt := starterOption{Engine: "vllm", Backend: "metal", ModelID: "model-gpt-oss-20b-mxfp4-q8", ModelFormat: "directory"}
	cpuOnlyState := newRegistryState("downloads", []core.EngineAsset{vllmCPU}, nil)
	if _, ok := cpuOnlyState.matchStarterInstalledEngine(vllmMetalOpt); ok {
		t.Fatal("vllm-metal starter must not match CPU-only vLLM")
	}
	mixedState := newRegistryState("downloads", []core.EngineAsset{vllmCPU, vllmEng}, nil)
	if got, ok := mixedState.matchStarterInstalledEngine(vllmMetalOpt); !ok || got.Name != vllmEng.Name {
		t.Fatalf("vllm-metal starter must skip CPU vLLM and pick Metal vLLM, got ok=%v eng=%+v", ok, got)
	}
}

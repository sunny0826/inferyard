package pages

import (
	"testing"

	"inferyard/studio/internal/core"
)

func TestPrismOnlyGGUFRejectsUpstreamAndLMStudioAndReconcilesToPrism(t *testing.T) {
	ptq1 := core.ModelAsset{Name: "Ternary-Bonsai-2.5-27B-PTQ1_0.gguf", Path: "/models/Ternary-Bonsai-2.5-27B-PTQ1_0.gguf", Format: "gguf", Available: true}
	pq2 := core.ModelAsset{Name: "Ternary-Bonsai-2.5-27B-PQ2_0.gguf", Path: "/models/Ternary-Bonsai-2.5-27B-PQ2_0.gguf", Format: "gguf", Architecture: "qwen35", Available: true}
	upstream := core.EngineAsset{Name: "llama-server · b11146", Family: "llama-cpp", Kind: "local_installation", Version: "b11146", Distribution: "ggml-org"}
	lmstudio := core.EngineAsset{Name: "LM Studio", Family: "lmstudio", Kind: "local_installation", Version: "0.4.0"}
	polystrata := core.EngineAsset{Name: "PolyStrata · v0.2.20-poly.5", Family: "polystrata", Kind: "local_installation", Version: "v0.2.20-poly.5"}
	prism := core.EngineAsset{Name: "llama-cpp-prism · llama-server", Family: "llama-cpp", Version: "prism-b12232-f702476", Distribution: "PrismML"}

	for _, m := range []core.ModelAsset{ptq1, pq2} {
		if core.CompatibleStandaloneEngine(m, upstream) || compatibleBenchmarkEngine(m, upstream) {
			t.Fatalf("expected upstream ggml-org llama.cpp to reject %s", m.Name)
		}
		if core.CompatibleStandaloneEngine(m, lmstudio) || compatibleBenchmarkEngine(m, lmstudio) {
			t.Fatalf("expected lmstudio to reject %s", m.Name)
		}
		if core.CompatibleStandaloneEngine(m, polystrata) || compatibleBenchmarkEngine(m, polystrata) {
			t.Fatalf("expected polystrata to reject %s even when Architecture=%q", m.Name, m.Architecture)
		}
		if !core.CompatibleStandaloneEngine(m, prism) || !compatibleBenchmarkEngine(m, prism) {
			t.Fatalf("expected PrismML llama.cpp to accept %s", m.Name)
		}
	}

	s := readyState("dashboard")
	s.registry.Engines = []core.EngineAsset{upstream}
	s.checks = core.EngineCheckOverview{
		Supported: true,
		Engines: map[string]core.EngineEligibility{
			upstream.Name: {State: core.EngineCheckEligible, Family: "llama-cpp"},
		},
	}
	if s.isStarterEngineInstalled(starterOption{Engine: "llama-cpp", Backend: "metal", ModelID: "model-bonsai-2.5-27b-ptq1"}) {
		t.Fatal("upstream ggml-org engine must not satisfy PTQ1_0 starter requirement")
	}
	s.registry.Engines = []core.EngineAsset{prism}
	s.checks.Engines = map[string]core.EngineEligibility{
		prism.Name: {State: core.EngineCheckEligible, Family: "llama-cpp"},
	}
	if !s.isStarterEngineInstalled(starterOption{Engine: "llama-cpp", Backend: "metal", ModelID: "model-bonsai-2.5-27b-ptq1"}) {
		t.Fatal("PrismML engine should satisfy PTQ1_0 starter requirement")
	}
}

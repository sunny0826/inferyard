package pages

import (
	"strings"
	"testing"

	"inferyard/studio/internal/core"
)

func TestQwen4GGUFRequiresUpstreamB12969PlusAndRoutesStarterToB12973(t *testing.T) {
	qwen4 := core.ModelAsset{
		Name:         "Qwen4 35B A3B",
		Path:         "/models/qwen4-35b-a3b-q4km/Qwen4-35B-A3B-Q4_K_M.gguf",
		Format:       "gguf",
		Architecture: "qwen4exp",
		Available:    true,
	}
	prism := core.EngineAsset{Name: "llama-cpp-prism-b12232 · llama-server", Family: "llama-cpp", Version: "prism-b12232-f702476", Distribution: "PrismML"}
	oldUpstream := core.EngineAsset{Name: "llama-cpp-upstream-1.1.0", Family: "llama-cpp", Path: "/engines/llama-cpp-upstream-1.1.0/installation.json", Distribution: "ggml-org"}
	newUpstream := core.EngineAsset{Name: "llama-cpp-upstream-b12973 · llama-server", Family: "llama-cpp", Version: "b12973", Distribution: "ggml-org"}
	polystrata := core.EngineAsset{Name: "PolyStrata · 0.2.20-poly.9", Family: "polystrata", Version: "0.2.20-poly.9"}

	if compatibleBenchmarkEngine(qwen4, prism) || compatibleBenchmarkEngine(qwen4, oldUpstream) || compatibleBenchmarkEngine(qwen4, polystrata) {
		t.Fatal("expected PrismML b12232, upstream 1.1.0, and PolyStrata to be rejected for Qwen4 GGUF")
	}
	if !compatibleBenchmarkEngine(qwen4, newUpstream) {
		t.Fatal("expected upstream llama.cpp b12973 to be compatible with Qwen4 GGUF")
	}
	if !compatibleBenchmarkEngine(qwen4, core.EngineAsset{}) {
		t.Fatal("expected empty engine placeholder to allow picking Qwen4 GGUF before engine selection")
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
	s.registry.Models = []core.ModelAsset{qwen4}
	s.registry.Engines = []core.EngineAsset{checkedCustom}
	s.checks.Engines = map[string]core.EngineEligibility{
		checkedCustom.Name: {State: core.EngineCheckEligible, Family: "llama-cpp", Release: "b12973-59b716523", Modes: map[string]bool{"metal": true}},
	}
	if !s.isStarterEngineInstalled(opt) {
		t.Fatal("checked llama-server reporting b12973 should satisfy Qwen4 starter engine check")
	}
	standaloneOpts := s.standaloneEngineOptions(qwen4)
	if len(standaloneOpts) != 1 || standaloneOpts[0].Value != checkedCustom.Name {
		t.Fatalf("standaloneEngineOptions(qwen4) = %+v, want [%q]", standaloneOpts, checkedCustom.Name)
	}
	if got := s.resolveCompatibleEngineForModel(qwen4.Name); got != checkedCustom.Name {
		t.Fatalf("resolveCompatibleEngineForModel(qwen4) = %q, want %q", got, checkedCustom.Name)
	}

	for _, tc := range []struct {
		platform   string
		backend    string
		wantSubstr string
	}{
		{"darwin/arm64", "metal", "llama-b12973-bin-macos-arm64.tar.gz"},
		{"linux/amd64", "cuda", "llama-b12973-bin-ubuntu-cuda-12.8-x64.tar.gz"},
		{"linux/amd64", "cpu", "llama-b12973-bin-ubuntu-x64.tar.gz"},
	} {
		o := starterOption{Engine: "llama-cpp", Backend: tc.backend, ModelID: "model-qwen4-35b-a3b-q4km"}
		got := starterDirectEngineURL(core.StarterRecommendation{}, tc.platform, o)
		if !strings.Contains(got, tc.wantSubstr) {
			t.Errorf("platform=%s backend=%s got URL %q, want substring %q", tc.platform, tc.backend, got, tc.wantSubstr)
		}
	}
	for _, tc := range []struct{ platform, backend string }{
		{"windows/amd64", "cpu"},
		{"windows/amd64", "cuda"},
		{"darwin/amd64", "cpu"},
	} {
		o := starterOption{Engine: "llama-cpp", Backend: tc.backend, ModelID: "model-qwen4-35b-a3b-q4km"}
		if got := starterDirectEngineURL(core.StarterRecommendation{}, tc.platform, o); got != "" {
			t.Errorf("platform=%s backend=%s got direct URL %q, want empty (manual archive)", tc.platform, tc.backend, got)
		}
	}

	reg := core.DefaultEngineCatalog()
	famID, relID, buildID := starterDirectDrawerTarget(reg, "darwin/arm64", opt)
	if famID != "llama-cpp" || relID != "llama-cpp-upstream-b12973" || buildID != "engine-upstream-b12973-macos-arm64" {
		t.Fatalf("starterDirectDrawerTarget(qwen4) = (%q, %q, %q), want upstream b12973 macos-arm64", famID, relID, buildID)
	}
	winOpt := starterOption{Engine: "llama-cpp", Backend: "cpu", ModelID: "model-qwen4-35b-a3b-q4km", ModelTitle: "Qwen4-35B-A3B-Q4_K_M (GGUF)"}
	famID, relID, buildID = starterDirectDrawerTarget(reg, "windows/amd64", winOpt)
	if famID != "llama-cpp" || relID != "llama-cpp-upstream-b12973" || buildID != "engine-upstream-b12973-win-x64" {
		t.Fatalf("starterDirectDrawerTarget(qwen4, win) = (%q, %q, %q), want upstream b12973 win-x64", famID, relID, buildID)
	}
}

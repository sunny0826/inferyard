package pages

import (
	"encoding/json"
	"testing"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
)

func TestWorkspaceSwitcherSeparatesInferenceAndBenchmarkAndRemembersPages(t *testing.T) {
	s := readyState("overview")
	tt := testUI(s.view, 1280, 900)
	tt.Frame()

	if s.activeWorkspace() != workspaceInference {
		t.Fatalf("expected default workspace inference, got %q", s.activeWorkspace())
	}
	for _, want := range []string{"nav.overview", "nav.services", "nav.models", "nav.engines"} {
		if _, ok := tt.Access(l10n.TR(want)); !ok {
			t.Fatalf("expected inference nav item %q visible in sidebar", want)
		}
	}
	if _, ok := tt.Access(l10n.TR("nav.reports")); ok {
		t.Fatal("benchmark nav item nav.reports must stay hidden in inference workspace")
	}

	click(t, tt, l10n.TR("nav.models"))
	tt.Frame()
	if s.selected != "models" || s.lastInferencePage != "models" {
		t.Fatalf("expected models selected and remembered: selected=%q lastInf=%q", s.selected, s.lastInferencePage)
	}

	click(t, tt, l10n.TR("workspace.benchmark.aria"))
	tt.Frame()
	if s.selected != "benchmarks" || s.activeWorkspace() != workspaceBenchmark {
		t.Fatalf("expected benchmark workspace selected on benchmarks: selected=%q ws=%q", s.selected, s.activeWorkspace())
	}
	for _, want := range []string{"nav.benchmarks", "nav.reports"} {
		if _, ok := tt.Access(l10n.TR(want)); !ok {
			t.Fatalf("expected benchmark nav item %q visible", want)
		}
	}
	if _, ok := tt.Access(l10n.TR("nav.overview")); ok {
		t.Fatal("inference nav item nav.overview must stay hidden in benchmark workspace")
	}

	click(t, tt, l10n.TR("nav.reports"))
	tt.Frame()
	if s.selected != "reports" || s.lastBenchmarkPage != "reports" {
		t.Fatalf("expected reports selected and remembered: selected=%q lastBench=%q", s.selected, s.lastBenchmarkPage)
	}

	click(t, tt, l10n.TR("workspace.inference.aria"))
	tt.Frame()
	if s.selected != "models" || s.activeWorkspace() != workspaceInference {
		t.Fatalf("expected returning to inference workspace to restore last page models, got %q", s.selected)
	}

	click(t, tt, l10n.TR("workspace.benchmark.aria"))
	tt.Frame()
	if s.selected != "reports" || s.activeWorkspace() != workspaceBenchmark {
		t.Fatalf("expected returning to benchmark workspace to restore last page reports, got %q", s.selected)
	}

	click(t, tt, l10n.TR("nav.settings"))
	tt.Frame()
	if s.selected != "settings" || s.activeWorkspace() != workspaceBenchmark {
		t.Fatalf("expected settings to preserve uiWorkspace benchmark: selected=%q ws=%q", s.selected, s.activeWorkspace())
	}
	click(t, tt, l10n.TR("workspace.inference.aria"))
	tt.Frame()
	if s.selected != "models" {
		t.Fatalf("expected clicking inference workspace from settings to open remembered models, got %q", s.selected)
	}

	s.selected = "benchmarks"
	tt.Frame()
	click(t, tt, l10n.TR("nav.settings"))
	tt.Frame()
	if s.selected != "settings" || s.activeWorkspace() != workspaceBenchmark {
		t.Fatalf("expected entering settings after direct page mutation to preserve benchmark workspace: selected=%q ws=%q", s.selected, s.activeWorkspace())
	}
}

func TestWorkspaceActivityIndicatorsTrackCrossWorkspaceWork(t *testing.T) {
	s := readyState("overview")
	if s.inferenceWorkspaceActive() || s.benchmarkWorkspaceActive() {
		t.Fatal("expected idle workspaces to report inactive")
	}
	s.managedServices = []core.EngineState{{ServiceID: "svc-1", State: "running"}}
	if !s.inferenceWorkspaceActive() {
		t.Fatal("expected running service to mark inference workspace active")
	}
	s.managedServices = nil
	s.downloads = []core.DownloadTask{{TaskId: "dl-1", State: "downloading"}}
	if !s.inferenceWorkspaceActive() {
		t.Fatal("expected active download to mark inference workspace active")
	}
	s.tasks = []core.RunTask{{TaskId: "run-1", State: "running"}}
	if !s.benchmarkWorkspaceActive() {
		t.Fatal("expected running benchmark task to mark benchmark workspace active")
	}
}

func TestOverviewInstalledRecommendationLaunchesConfigureAndViewService(t *testing.T) {
	s := readyState("overview")
	s.serveSupported = true
	s.registry = core.Registry{
		Engines: []core.EngineAsset{{
			Name:   "llama-cpp · Metal",
			Family: "llama-cpp",
			Path:   "/engines/llama-server",
		}},
		Models: []core.ModelAsset{{
			Name:      "Qwen3-8B-Q4_K_M.gguf",
			Path:      "/models/Qwen3-8B-Q4_K_M.gguf",
			Format:    "gguf",
			Available: true,
		}},
	}
	s.checks = core.EngineCheckOverview{
		Supported: true,
		Engines: map[string]core.EngineEligibility{
			"llama-cpp · Metal": {State: core.EngineCheckEligible, Family: "llama-cpp", Mode: "metal"},
		},
	}
	s.device.Snapshot = json.RawMessage(`{
		"hardware": {"platform": "macOS", "architecture": "arm64", "memory_total_bytes": 34359738368},
		"starter_recommendation": {
			"definition": "starter-recommendation.v1",
			"status": "recommended",
			"engine": "llama-cpp",
			"backend": "metal",
			"model_id": "model-qwen3-8b-q4km",
			"model_title": "Qwen3-8B-Q4_K_M (GGUF)",
			"model_format": "gguf",
			"fit_level": "fits",
			"tier": "best",
			"recommended_context": 16384,
			"recommended_args": ["-fa", "on", "-ctk", "q8_0"]
		}
	}`)

	tt := testUI(s.view, 1280, 1100)
	tt.Frame()
	settleMotion(tt)

	if !tt.HasText(l10n.TR("overview.rec.action.run_now")) || !tt.HasText(l10n.TR("overview.rec.action.configure_run")) {
		t.Fatalf("expected installed recommendation on overview to show Run Now + Configure CTAs: %v", tt.Texts())
	}

	click(t, tt, l10n.TR("overview.rec.action.configure_run"))
	tt.Frame()
	if s.selected != "overview" || !s.serviceParams.open {
		t.Fatalf("expected Configure CTA to open global service params drawer from overview: page=%q open=%v", s.selected, s.serviceParams.open)
	}
	if !tt.HasText(l10n.TR("services.params.action.start")) {
		t.Fatalf("expected service params drawer rendered over overview: %v", tt.Texts())
	}
	if s.serviceParams.engine != "llama-cpp · Metal" || s.serviceParams.model != "Qwen3-8B-Q4_K_M.gguf" {
		t.Fatalf("unexpected prefilled engine/model: engine=%q model=%q", s.serviceParams.engine, s.serviceParams.model)
	}
	if s.serviceParams.contextPreset != "16384" {
		t.Fatalf("expected prefilled recommended context 16384, got %q", s.serviceParams.contextPreset)
	}

	s.serviceParams.open = false
	s.selected = "overview"
	s.managedServices = []core.EngineState{{
		ServiceID:   "svc-qwen",
		State:       "running",
		Origin:      core.EngineOriginStandalone,
		Family:      "llama-cpp",
		EngineName:  "llama-cpp · Metal",
		ModelName:   "Qwen3-8B-Q4_K_M.gguf",
		Model:       "/models/Qwen3-8B-Q4_K_M.gguf",
		Port:        8080,
		ContextSize: 16384,
	}}
	tt.Frame()
	if !tt.HasText(l10n.TR("overview.rec.action.view_service")) || !tt.HasText(l10n.TR("overview.live.manage_services")) {
		t.Fatalf("expected overview with running service to render live banner and View Service CTA: %v", tt.Texts())
	}
	click(t, tt, l10n.TR("overview.rec.action.view_service"))
	tt.Frame()
	if s.selected != "services" {
		t.Fatalf("expected View Service CTA to navigate to services, got %q", s.selected)
	}
}

func TestBenchmarkToInferenceRunWithConfigBridges(t *testing.T) {
	s := readyState("benchmarks")
	s.serveSupported = true
	s.registry = core.Registry{
		Engines: []core.EngineAsset{{
			Name:   "llama-cpp · Metal",
			Family: "llama-cpp",
			Path:   "/engines/llama-server",
		}},
		Models: []core.ModelAsset{{
			Name:      "Qwen3-8B-Q4_K_M.gguf",
			Path:      "/models/Qwen3-8B-Q4_K_M.gguf",
			Format:    "gguf",
			Available: true,
		}},
	}
	s.checks = core.EngineCheckOverview{
		Supported: true,
		Engines: map[string]core.EngineEligibility{
			"llama-cpp · Metal": {State: core.EngineCheckEligible, Family: "llama-cpp", Mode: "metal"},
		},
	}

	item := core.SweepItem{
		SweepPlanItem: core.SweepPlanItem{
			Index: 0,
			Request: core.StandaloneStartRequest{
				Engine:      "llama-cpp · Metal",
				Model:       "Qwen3-8B-Q4_K_M.gguf",
				ContextSize: 32768,
				ExtraArgs:   []string{"-fa", "on"},
			},
		},
	}
	s.openServiceParamsFromSweepItem(core.SweepRecord{}, item)
	if s.selected != "services" || s.activeWorkspace() != workspaceInference || !s.serviceParams.open {
		t.Fatalf("expected sweep Run with Config to jump to inference services with params drawer open: page=%q ws=%q open=%v", s.selected, s.activeWorkspace(), s.serviceParams.open)
	}
	if s.serviceParams.engine != "llama-cpp · Metal" || s.serviceParams.model != "Qwen3-8B-Q4_K_M.gguf" || s.serviceParams.contextPreset != "32768" {
		t.Fatalf("unexpected prefilled sweep params: %+v", s.serviceParams)
	}

	s.serviceParams.open = false
	s.selected = "reports"
	ctxLen := int64(16384)
	fam := "llama-cpp"
	run := core.ReportRun{
		Model:       "Qwen3-8B-Q4_K_M.gguf",
		ContextSize: &ctxLen,
		Profile: inferyard.StudioProfile{
			Engine: inferyard.StudioEngine{
				Family: &fam,
			},
		},
	}
	if !s.canRunReportRun("local-report-1", run) {
		t.Fatal("expected report run matching installed engine & model to be runnable")
	}
	s.openServiceParamsFromReportRun("local-report-1", run)
	if s.selected != "services" || s.activeWorkspace() != workspaceInference || !s.serviceParams.open {
		t.Fatalf("expected report Run with Config to jump to inference services: page=%q ws=%q open=%v", s.selected, s.activeWorkspace(), s.serviceParams.open)
	}
	if s.serviceParams.engine != "llama-cpp · Metal" || s.serviceParams.model != "Qwen3-8B-Q4_K_M.gguf" || s.serviceParams.contextPreset != "16384" {
		t.Fatalf("unexpected prefilled report params: %+v", s.serviceParams)
	}
}

func TestEnginesPageMarksStarterRecommendedFamily(t *testing.T) {
	s := readyState("engines")
	s.device.Snapshot = json.RawMessage(`{
		"starter_recommendation": {
			"definition": "starter-recommendation.v1",
			"status": "recommended",
			"engine": "mlx-lm",
			"model_id": "model-qwen3-8b-mlx-4bit",
			"model_title": "Qwen3-8B-MLX-4bit",
			"model_format": "directory"
		}
	}`)
	if !s.isStarterRecommendedEngineFamily("mlx-lm") {
		t.Fatal("expected mlx-lm marked as recommended engine family")
	}
	if s.isStarterRecommendedEngineFamily("vllm") {
		t.Fatal("did not expect vllm marked as recommended engine family")
	}
}

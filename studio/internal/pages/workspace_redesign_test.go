package pages

import (
	"encoding/json"
	"path/filepath"
	"strings"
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
			t.Fatalf("missing inference nav item %q", want)
		}
	}
	if _, ok := tt.Access(l10n.TR("nav.reports")); ok {
		t.Fatal("nav.reports must stay hidden in inference workspace")
	}

	click(t, tt, l10n.TR("nav.models"))
	tt.Frame()
	if s.selected != "models" || s.lastInferencePage != "models" {
		t.Fatalf("selected=%q lastInf=%q", s.selected, s.lastInferencePage)
	}
	click(t, tt, l10n.TR("workspace.benchmark.aria"))
	tt.Frame()
	if s.selected != "benchmarks" || s.activeWorkspace() != workspaceBenchmark {
		t.Fatalf("selected=%q ws=%q", s.selected, s.activeWorkspace())
	}
	for _, want := range []string{"nav.benchmarks", "nav.reports"} {
		if _, ok := tt.Access(l10n.TR(want)); !ok {
			t.Fatalf("missing benchmark nav item %q", want)
		}
	}
	if _, ok := tt.Access(l10n.TR("nav.overview")); ok {
		t.Fatal("nav.overview must stay hidden in benchmark workspace")
	}

	click(t, tt, l10n.TR("nav.reports"))
	tt.Frame()
	if s.selected != "reports" || s.lastBenchmarkPage != "reports" {
		t.Fatalf("selected=%q lastBench=%q", s.selected, s.lastBenchmarkPage)
	}
	click(t, tt, l10n.TR("workspace.inference.aria"))
	tt.Frame()
	if s.selected != "models" || s.activeWorkspace() != workspaceInference {
		t.Fatalf("expected models restored, got %q", s.selected)
	}
	click(t, tt, l10n.TR("workspace.benchmark.aria"))
	tt.Frame()
	if s.selected != "reports" || s.activeWorkspace() != workspaceBenchmark {
		t.Fatalf("expected reports restored, got %q", s.selected)
	}
	click(t, tt, l10n.TR("nav.settings"))
	tt.Frame()
	if s.selected != "settings" || s.activeWorkspace() != workspaceBenchmark {
		t.Fatalf("settings did not preserve benchmark workspace: selected=%q ws=%q", s.selected, s.activeWorkspace())
	}
	click(t, tt, l10n.TR("workspace.inference.aria"))
	tt.Frame()
	if s.selected != "models" {
		t.Fatalf("expected models from settings, got %q", s.selected)
	}
	s.selected = "benchmarks"
	tt.Frame()
	click(t, tt, l10n.TR("nav.settings"))
	tt.Frame()
	if s.selected != "settings" || s.activeWorkspace() != workspaceBenchmark {
		t.Fatalf("settings after direct page mutation lost benchmark workspace: selected=%q ws=%q", s.selected, s.activeWorkspace())
	}
}

func TestWorkspaceActivityIndicatorsTrackCrossWorkspaceWork(t *testing.T) {
	s := readyState("overview")
	if s.inferenceWorkspaceActive() || s.benchmarkWorkspaceActive() {
		t.Fatal("expected idle workspaces inactive")
	}
	s.managedServices = []core.EngineState{{ServiceID: "svc-1", State: "running"}}
	if !s.inferenceWorkspaceActive() {
		t.Fatal("running service must mark inference active")
	}
	s.managedServices, s.downloads = nil, []core.DownloadTask{{TaskId: "dl-1", State: "downloading"}}
	if !s.inferenceWorkspaceActive() {
		t.Fatal("active download must mark inference active")
	}
	s.tasks = []core.RunTask{{TaskId: "run-1", State: "running"}}
	if !s.benchmarkWorkspaceActive() {
		t.Fatal("running benchmark task must mark benchmark active")
	}
}

func TestOverviewInstalledRecommendationAndBenchmarkBridges(t *testing.T) {
	engines := []core.EngineAsset{{Name: "llama-cpp · Metal", Family: "llama-cpp", Backend: "metal", Path: "/engines/llama-server"}}
	models := []core.ModelAsset{{Name: "Qwen3-8B-Q4_K_M.gguf", Path: "/models/Qwen3-8B-Q4_K_M.gguf", Format: "gguf", Available: true}}
	s := newRegistryState("overview", engines, models)
	s.device.Snapshot = json.RawMessage(`{"hardware":{"platform":"macOS","architecture":"arm64","memory_total_bytes":34359738368},"starter_recommendation":{"definition":"starter-recommendation.v1","status":"recommended","engine":"llama-cpp","backend":"metal","model_id":"model-qwen3-8b-q4km","model_title":"Qwen3-8B-Q4_K_M (GGUF)","model_format":"gguf","fit_level":"fits","tier":"best","recommended_context":16384,"recommended_args":["-fa","on","-ctk","q8_0"]}}`)

	tt := testUI(s.view, 1280, 1100)
	tt.Frame()
	settleMotion(tt)
	requireTexts(t, tt, l10n.TR("overview.rec.action.run_now"), l10n.TR("overview.rec.action.configure_run"))
	click(t, tt, l10n.TR("overview.rec.action.configure_run"))
	tt.Frame()
	if s.selected != "overview" || !s.serviceParams.open || s.serviceParams.engine != "llama-cpp · Metal" || s.serviceParams.model != "Qwen3-8B-Q4_K_M.gguf" || s.serviceParams.contextPreset != "16384" {
		t.Fatalf("unexpected overview configure drawer state: page=%q params=%+v", s.selected, s.serviceParams)
	}
	requireTexts(t, tt, l10n.TR("common.action.start_service"))

	s.serviceParams.open, s.selected = false, "overview"
	svc := runningStandaloneSvc("svc-qwen", "Qwen3-8B-Q4_K_M.gguf", "llama-cpp · Metal", "llama-cpp", 16384, 8080)
	svc.Model = "/models/Qwen3-8B-Q4_K_M.gguf"
	s.managedServices = []core.EngineState{svc}
	tt.Frame()
	requireTexts(t, tt, l10n.TR("overview.rec.action.view_service"), l10n.TR("overview.live.manage_services"))
	click(t, tt, l10n.TR("overview.rec.action.view_service"))
	tt.Frame()
	if s.selected != "services" {
		t.Fatalf("expected View Service CTA to navigate to services, got %q", s.selected)
	}

	s2 := newRegistryState("benchmarks", engines, models)
	s2.openServiceParamsFromSweepItem(core.SweepRecord{}, core.SweepItem{
		SweepPlanItem: core.SweepPlanItem{Request: core.StandaloneStartRequest{Engine: "llama-cpp · Metal", Model: "Qwen3-8B-Q4_K_M.gguf", ContextSize: 32768, ExtraArgs: []string{"-fa", "on"}}},
	})
	if s2.selected != "services" || s2.activeWorkspace() != workspaceInference || !s2.serviceParams.open || s2.serviceParams.contextPreset != "32768" {
		t.Fatalf("sweep Run with Config failed: page=%q ws=%q params=%+v", s2.selected, s2.activeWorkspace(), s2.serviceParams)
	}
	s2.serviceParams.open, s2.selected = false, "reports"
	run := core.ReportRun{Model: "Qwen3-8B-Q4_K_M.gguf", ContextSize: ptr(int64(16384)), Profile: inferyard.StudioProfile{Engine: inferyard.StudioEngine{Family: ptr("llama-cpp")}}}
	if !s2.canRunReportRun("local-report-1", run) {
		t.Fatal("expected matching report run to be runnable")
	}
	s2.openServiceParamsFromReportRun("local-report-1", run)
	if s2.selected != "services" || s2.activeWorkspace() != workspaceInference || !s2.serviceParams.open || s2.serviceParams.contextPreset != "16384" {
		t.Fatalf("report Run with Config failed: page=%q ws=%q params=%+v", s2.selected, s2.activeWorkspace(), s2.serviceParams)
	}

	s3 := readyState("engines")
	s3.device.Snapshot = json.RawMessage(`{"starter_recommendation":{"definition":"starter-recommendation.v1","status":"recommended","engine":"mlx-lm","model_id":"model-qwen3-8b-mlx-4bit","model_title":"Qwen3-8B-MLX-4bit","model_format":"directory"}}`)
	if !s3.isStarterRecommendedEngineFamily("mlx-lm") || s3.isStarterRecommendedEngineFamily("vllm") {
		t.Fatal("starter recommended engine family mismatch")
	}
}

func TestAboutCLIVersionFormattingAndSettingsDisplay(t *testing.T) {
	for _, tc := range []struct {
		name, locale string
		probe        core.InferyardProbe
		want         string
	}{
		{"ok en", "en", core.InferyardProbe{Status: "ok", Version: ptr("0.0.35")}, "v0.0.35"},
		{"ok zh", "zh-Hans", core.InferyardProbe{Status: "ok", Version: ptr("0.0.35")}, "v0.0.35"},
		{"outdated en", "en", core.InferyardProbe{Status: "outdated", Version: ptr("0.0.33")}, "v0.0.33 (outdated)"},
		{"outdated zh", "zh-Hans", core.InferyardProbe{Status: "outdated", Version: ptr("0.0.33")}, "v0.0.33（版本过旧）"},
		{"not found en", "en", core.InferyardProbe{Status: "not_found"}, l10n.T("en", "common.not_installed")},
		{"not found zh", "zh-Hans", core.InferyardProbe{Status: "not_found"}, l10n.T("zh-Hans", "common.not_installed")},
		{"not executable en", "en", core.InferyardProbe{Status: "not_executable"}, l10n.T("en", "common.unknown")},
		{"not executable zh", "zh-Hans", core.InferyardProbe{Status: "not_executable"}, l10n.T("zh-Hans", "common.unknown")},
		{"unknown en", "en", core.InferyardProbe{Status: "version_failed"}, l10n.T("en", "common.unknown")},
	} {
		if got := formatAboutCLIVersion(tc.locale, tc.probe); got != tc.want {
			t.Fatalf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}

	setTestCoreVersion(t, "0.0.35")
	s := readyState("settings")
	s.ready.CLI = core.InferyardProbe{Status: "ok", Version: ptr("0.0.36")}
	s.buildInfo = func() core.BuildInfo {
		return core.BuildInfo{Version: "0.0.35", BuildTime: "2026-12-04T02:47:55Z", GitCommit: "606074dc"}
	}
	tt := testUI(s.contentView, 1120, 800)
	tt.Frame()
	requireTexts(t, tt, "· CLI v0.0.36")
	requireNoTexts(t, tt, "· CLI v0.0.35")
	s.settingsTab = settingsTabAbout
	tt.Frame()
	requireTexts(t, tt, l10n.TR("common.cli_version_label"), "v0.0.35", "v0.0.36")
	s.ready.CLI, s.settingsTab = core.InferyardProbe{Status: "not_executable"}, settingsTabGeneral
	tt.Frame()
	requireNoTexts(t, tt, "· "+l10n.TR("update.cli_not_installed"))
}

func TestLocalNodeCLIVersionRecoveryAndRefreshGenerationGuard(t *testing.T) {
	s := readyState("services")
	s.ready.CLI = core.InferyardProbe{Status: "outdated", Version: ptr("0.0.33")}
	s.cliUpgrade = core.CLIUpgradeState{Seq: 2, State: core.CLIUpgradeUpgrading, TargetVersion: "0.0.35"}
	s.device.LastError = &core.ApiError{Code: "cli_outdated", Message: "outdated 0.0.33"}
	s.nodes.snapshots = []core.NodeSnapshot{{
		Record:         core.NodeRecord{NodeID: core.LocalNodeID, DisplayName: "Local Mac", CLIVersion: "0.0.35", Transport: core.NodeTransportLocal},
		Online:         true,
		DeviceSnapshot: core.DeviceResponse{LastError: &core.ApiError{Code: "cli_outdated", Message: "outdated 0.0.33"}},
		AssetsSnapshot: core.AssetsState{AssetsError: &core.ApiError{Code: "cli_outdated", Message: "outdated 0.0.33"}},
		CLIUpgrade:     s.cliUpgrade,
	}}
	if got := s.nodeCLIVersion(s.nodes.snapshots[0]); got != "0.0.33" {
		t.Fatalf("nodeCLIVersion(local) = %q, want 0.0.33", got)
	}
	s.applyCLIRecoverySnapshot(cliRecoverySnapshot{
		valid: true, epoch: s.settingsSequence(), cliGen: 1, serveSupported: true,
		ready:      core.Readiness{CLI: core.InferyardProbe{Status: "ok", Version: ptr("0.0.35")}, Workspace: s.ready.Workspace, Results: s.ready.Results, Models: s.ready.Models},
		cliUpgrade: core.CLIUpgradeState{Seq: 3, State: core.CLIUpgradeIdle},
	})
	local := s.nodes.snapshots[0]
	if local.DeviceSnapshot.LastError != nil || local.AssetsSnapshot.AssetsError != nil || local.Record.CLIVersion != "0.0.35" || local.CLIUpgrade.State != core.CLIUpgradeIdle || s.nodeCLIVersion(local) != "0.0.35" {
		t.Fatalf("local node did not sync on recovery: %+v", local)
	}
	s.ready.CLI = core.InferyardProbe{Status: "not_found"}
	if s.nodeCLIVersion(local) != "" || !strings.Contains(formatAboutCopyText("en", core.BuildInfo{Version: "0.0.35"}, s.ready.CLI), "CLI Version: Not installed") {
		t.Fatal("not_found CLI state mismatch")
	}

	svc, dir := newTestService(t, core.UserSettings{}, nil)
	s2 := readyState("overview")
	s2.service, s2.discovering, s2.appliedCLIGen = svc, true, svc.CLIGeneration()
	s2.cliUpgrade = core.CLIUpgradeState{Seq: 1, State: core.CLIUpgradeUpgrading, TargetVersion: "0.0.35"}
	staleGen := svc.CLIGeneration()
	rawPath, _ := json.Marshal(filepath.Join(dir, "inferyard-upgraded"))
	if _, apiErr := svc.UpdateSettings(map[string]json.RawMessage{"inferyard_path": rawPath}); apiErr != nil {
		t.Fatalf("UpdateSettings failed: %+v", apiErr)
	}
	currentGen := svc.CLIGeneration()
	if currentGen <= staleGen || s2.appliedCLIGen != staleGen {
		t.Fatalf("generation check failed: stale=%d current=%d applied=%d", staleGen, currentGen, s2.appliedCLIGen)
	}
	tornBatch := refreshBatch{
		epoch: s2.settingsSequence(), cliGen: staleGen, mask: refreshAll,
		device:     core.DeviceResponse{LastError: &core.ApiError{Code: "cli_outdated", Message: "outdated 0.0.33"}},
		cliUpgrade: core.CLIUpgradeState{Seq: 2, State: core.CLIUpgradeIdle},
		ready:      core.Readiness{CLI: core.InferyardProbe{Status: "ok", Version: ptr("0.0.35")}},
	}
	if s2.applyRefreshBatch(tornBatch) || s2.device.LastError != nil || s2.cliUpgrade.State != core.CLIUpgradeUpgrading {
		t.Fatalf("cross-generation refresh batch leaked stale state: dev=%+v upg=%+v", s2.device.LastError, s2.cliUpgrade)
	}
	freshBatch := tornBatch
	freshBatch.cliGen, freshBatch.device = currentGen, core.DeviceResponse{}
	if !s2.applyRefreshBatch(freshBatch) || s2.appliedCLIGen != currentGen || s2.device.LastError != nil || s2.cliUpgrade.State != core.CLIUpgradeIdle {
		t.Fatalf("fresh refresh batch failed: gen=%d dev=%+v upg=%+v", s2.appliedCLIGen, s2.device.LastError, s2.cliUpgrade)
	}
}

//go:build ui_debug && !release

package pages

import (
	"context"
	_ "embed"
	"os"
	"path/filepath"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
)

//go:embed testdata/studio.json
var previewReportJSON []byte

var previewScenes = []struct {
	labelKey string
	apply    func(*viewState)
}{
	{"preview.scene.task_preparation", previewPreparation},
	{"preview.scene.cli_outdated", previewCLIOutdatedScene},
	{"preview.scene.task_ready", func(s *viewState) { s.history, s.downloads, s.reports = core.RunHistoryResponse{}, nil, nil }},
	{"preview.scene.task_completed", previewCompleted},
	{"preview.scene.first_use_empty", func(s *viewState) {
		previewPreparation(s)
		s.registry, s.model, s.engine, s.checks = core.Registry{}, "", "", core.EngineCheckOverview{Supported: true}
	}},
	{"preview.scene.engines_lmstudio_bind", func(s *viewState) {
		previewLocalEngines(s)
		s.selected = "benchmarks"
		s.engine, s.model = l10n.TRf("preview.engine.local_name", "family", "lmstudio"), "local.gguf"
		s.localPID, s.localEndpoint, s.discoveryLoaded = "4001", "http://127.0.0.1:48857", true
		s.discovery = inferyard.ServiceDiscovery{Status: "complete", Services: []inferyard.DiscoveredService{
			{PID: 4001, ProcessName: "LM Studio", Endpoints: []inferyard.DiscoveredEndpoint{{URL: "http://127.0.0.1:48857", Models: []string{"local.gguf", "local-weights"}}}},
		}}
	}},
	{"preview.scene.library_model_cards", previewLibraryModelCardsScene},
	{"preview.scene.library_edge_states", previewLibraryEdgeStatesScene},
	{"preview.scene.resources_dense_missing", previewDenseResources},
	{"preview.scene.resources_cpu_sensors", previewMultiSensorResources},
	{"preview.scene.report_compare_multi", func(s *viewState) {
		s.reports = append([]core.ReportSummary{previewReportSummary("compare-report")}, s.reports...)
		s.openReport("compare-report")
	}},
	{"preview.scene.share_card", previewShareCardScene},
	{"preview.scene.report_long_missing", func(s *viewState) { s.openReport("long-report") }},
	{"preview.scene.report_svg_pelican", func(s *viewState) { s.openReport("pelican-report") }},
	{"preview.scene.service_exited", previewServiceExitedScene},
	{"preview.scene.services_multi", previewMultiServicesScene},
	{"preview.scene.service_params_drawer", previewServiceParamsDrawerScene},
	{"preview.scene.service_orphaned", previewOrphanedServiceScene},
	{"preview.scene.notifications_center", previewNotificationsScene},
	{"preview.scene.update_available", previewUpdateAvailable},
	{"preview.scene.design_system", previewDesignSystemScene},
	{"preview.scene.nodes_pairing", previewNodePairingScene},
	{"preview.scene.nodes_pairing_install", previewNodePairingInstallScene},
	{"preview.scene.nodes_pairing_confirm", previewNodePairingConfirmScene},
	{"preview.scene.nodes_remote_services", previewNodeRemoteServicesScene},
	{"preview.scene.nodes_remote_library", previewNodeRemoteLibraryScene},
	{"preview.scene.nodes_config_drawer", previewNodeConfigDrawerScene},
	{"preview.scene.nodes_report_compare", previewNodeReportsScene},
	{"preview.scene.sweep_config", previewSweepConfigScene},
	{"preview.scene.sweep_combo_config", previewSweepComboConfigScene},
	{"preview.scene.sweep_combo_recommended", previewSweepComboRecommendedScene},
	{"preview.scene.chat_workspace", previewChatWorkspaceScene},
	{"preview.scene.chat_remote", previewChatRemoteScene},
	{"preview.scene.chat_empty", previewChatEmptyScene},
}

func previewValue[T any](value T) *T { return &value }

func previewPreparation(s *viewState) {
	s.progress, s.history, s.downloads, s.reports = nil, core.RunHistoryResponse{}, nil, nil
	s.ready.CLI.Status, s.serveSupported, s.model, s.engine = "not_found", false, "", ""
	s.ready.Workspace.Initialized, s.ready.Results.Exists, s.ready.Models.Exists = false, false, false
	s.envState = core.EnvironmentState{
		Seq:           1,
		Phase:         core.EnvPhaseIdle,
		TargetVersion: previewAppVersion,
		Steps:         previewEnvSteps(core.StepPending, core.StepPending, core.StepPending, core.StepPending, emptyText(s.ready.Workspace.Path), "", "", nil, nil),
	}
}

func previewCLIOutdatedScene(s *viewState) {
	s.selected, s.benchFlowOpen, s.serveSupported = "benchmarks", true, false
	s.ready.CLI = core.InferyardProbe{Status: "outdated", Version: previewValue("0.0.12"), Source: "path"}
	s.ready.Workspace.Exists, s.ready.Workspace.Initialized = true, true
	s.ready.Results.Exists, s.ready.Models.Exists = true, true
	s.envState = core.EnvironmentState{
		Seq:           1,
		Phase:         core.EnvPhaseIdle,
		TargetVersion: previewAppVersion,
		Steps:         previewEnvSteps(core.StepDone, core.StepPending, core.StepDone, core.StepDone, emptyText(s.ready.Workspace.Path), "v0.0.12", "", nil, nil),
	}
}

func previewBase(ctx context.Context) *viewState {
	root := filepath.Join(os.TempDir(), "inferyard-ui-preview")
	model, engine := "Preview-Model-Q4.gguf", "preview-engine · llama-server"
	settings := core.UserSettings{WorkspaceRoot: previewValue(root)}
	resultsRoot := previewValue(filepath.Join(root, "results"))
	modelsRoot := previewValue(filepath.Join(root, "models"))
	reportsRoot := previewValue(filepath.Join(root, "reports"))
	s := &viewState{
		ctx: ctx,
		navigationViewState: navigationViewState{
			windowTitle: l10n.TR("app.title.preview"),
			selected:    "benchmarks",
		},
		settingsViewState: settingsViewState{
			downloadSource: core.DownloadSourceModelScope,
			buildInfo: func() core.BuildInfo {
				return core.BuildInfo{Version: previewAppVersion, BuildTime: "2026-11-26T08:00:00Z", GitCommit: "0123456789abcdef0123456789abcdef01234567"}
			},
			settingsLoaded:     true,
			keepServicesOnQuit: true,
			settings: core.SettingsResponse{Settings: settings, Effective: core.EffectiveSettings{
				WorkspaceRoot: settings.WorkspaceRoot, ResultsRoot: resultsRoot, ModelsRoot: modelsRoot, ReportsRoot: reportsRoot,
				DownloadSource: core.DownloadSourceModelScope, Theme: core.ThemeSystem, KeepServicesOnQuit: true,
			}},
		},
		refreshRuntimeState: refreshRuntimeState{
			loaded: true,
			ready: core.Readiness{
				CLI:       core.InferyardProbe{Status: "ok", Version: previewValue(previewAppVersion)},
				Workspace: core.DirectoryReadiness{Path: settings.WorkspaceRoot, Exists: true, Initialized: true},
				Results:   core.DirectoryReadiness{Path: resultsRoot, Exists: true},
				Models:    core.DirectoryReadiness{Path: modelsRoot, Exists: true},
			},
		},
		servicesViewState: servicesViewState{
			serveSupported:  true,
			discoveryLoaded: true,
			engineState:     core.EngineState{State: "stopped"},
			recentServices:  seedPreviewRecentServices(model, engine),
		},
		assetsViewState: assetsViewState{
			registry: core.Registry{
				Models: []core.ModelAsset{
					{Name: model, Format: "gguf", Available: true, Architecture: "llama", SizeBytes: previewValue(int64(4 << 30)), Path: filepath.Join(root, "models", model), Deletable: true},
					{Name: "Preview-Small.gguf", Format: "gguf", Available: true, Architecture: "qwen3", SizeBytes: previewValue(int64(2 << 30)), Path: filepath.Join(root, "models", "Preview-Small.gguf"), Deletable: true},
				},
				Engines:         []core.EngineAsset{{Name: engine, Family: "llama-cpp", Source: l10n.TR("preview.source.engine_dir"), Path: filepath.Join(root, "engines", "llama-server"), Deletable: true}},
				DefaultEngine:   engine,
				TotalModelBytes: 6 << 30,
				DiskFreeBytes:   previewValue(int64(160 << 30)),
				ModelRoots:      []string{filepath.Join(root, "models")},
			},
			checks: core.EngineCheckOverview{Supported: true, Engines: map[string]core.EngineEligibility{
				engine: {State: core.EngineCheckEligible, Family: "llama-cpp", Version: "prism-b10743-adfffbe"},
			}},
			modelEvidence: seedPreviewModelEvidence(model),
			engineUpdates: seedPreviewEngineUpdates(engine),
		},
		benchmarksViewState: benchmarksViewState{
			speed:         &speedWorkspace{context: inferyard.ContextSpeed64K},
			benchFlowOpen: true,
			denied:        map[string]bool{},
			model:         model,
			engine:        engine,
			progress: &inferyard.WorkspaceProgress{Workspace: root, NextAction: "prepare_candidate",
				DevicePreflight: inferyard.ProgressPreflight{Status: "ok", Path: previewValue(filepath.Join(root, "preflight"))},
				Bundles: []inferyard.BundleProgress{
					{Bundle: inferyard.DefaultBundleCore, Phase: "candidate_missing", NextAction: "prepare_candidate"},
					{Bundle: inferyard.DefaultBundlePelican, Phase: "candidate_missing", NextAction: "prepare_candidate"},
				}},
		},
		reportsViewState: reportsViewState{
			reports:             []core.ReportSummary{previewReportSummary("preview-report")},
			reportExclusivities: seedPreviewReportExclusivities(),
		},
	}
	s.loadSettings(s.settings)
	seeded := previewHistoryRun("preview-run", "", model, engine, inferyard.DefaultBundleCore, "complete", "complete", "", false, "2026-10-16T23:55:00Z", "2026-10-16T23:58:12Z", &core.RunScore{Passed: 7, Valid: 13, Rate: previewValue(7.0 / 13)})
	s.history = core.RunHistoryResponse{ResultsRoot: resultsRoot, ScannedAt: "2026-10-16T23:59:00Z", StandaloneRuns: []core.RunSummary{seeded}}
	s.device.Snapshot = previewSnapshotMac48
	return s
}

func previewHistoryRun(id, batchID, model, engine, bundle, status, completeness, stopReason string, resumable bool, started, finished string, score *core.RunScore) core.RunSummary {
	r := core.RunSummary{
		RunId: id, Path: "/preview/results/" + id, ModelName: previewValue(model), Engine: previewValue(engine),
		Bundle: previewValue(bundle), Status: status, Sealed: status == "complete", Completeness: previewValue(completeness),
		Resumable: resumable, StartedAt: previewValue(started), Score: score,
	}
	if batchID != "" {
		r.BatchId = previewValue(batchID)
	}
	if stopReason != "" {
		r.StopReason = previewValue(stopReason)
	}
	if finished != "" {
		r.FinishedAt = previewValue(finished)
	}
	return r
}

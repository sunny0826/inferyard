//go:build ui_debug && !release

package pages

import (
	"context"
	_ "embed"
	"os"
	"path/filepath"
	"time"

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
		windowTitle: l10n.TR("app.title.preview"),
		speed:       &speedWorkspace{context: inferyard.ContextSpeed64K},
		settingsViewState: settingsViewState{
			downloadSource: core.DownloadSourceModelScope,
			buildInfo: func() core.BuildInfo {
				return core.BuildInfo{Version: previewAppVersion, BuildTime: "2026-11-26T08:00:00Z", GitCommit: "0123456789abcdef0123456789abcdef01234567"}
			},
		},
		ctx: ctx, selected: "benchmarks", benchFlowOpen: true, loaded: true, settingsLoaded: true, serveSupported: true,
		denied: map[string]bool{}, model: model, engine: engine, discoveryLoaded: true,
		engineState: core.EngineState{State: "stopped"},
		ready: core.Readiness{
			CLI:       core.InferyardProbe{Status: "ok", Version: previewValue(previewAppVersion)},
			Workspace: core.DirectoryReadiness{Path: settings.WorkspaceRoot, Exists: true, Initialized: true},
			Results:   core.DirectoryReadiness{Path: resultsRoot, Exists: true},
			Models:    core.DirectoryReadiness{Path: modelsRoot, Exists: true},
		},
		settings: core.SettingsResponse{Settings: settings, Effective: core.EffectiveSettings{
			WorkspaceRoot: settings.WorkspaceRoot, ResultsRoot: resultsRoot, ModelsRoot: modelsRoot, ReportsRoot: reportsRoot,
			DownloadSource: core.DownloadSourceModelScope, Theme: core.ThemeSystem, KeepServicesOnQuit: true,
		}},
		keepServicesOnQuit: true,
		recentServices:     seedPreviewRecentServices(model, engine),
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
		progress: &inferyard.WorkspaceProgress{Workspace: root, NextAction: "prepare_candidate",
			DevicePreflight: inferyard.ProgressPreflight{Status: "ok", Path: previewValue(filepath.Join(root, "preflight"))},
			Bundles: []inferyard.BundleProgress{
				{Bundle: inferyard.DefaultBundleCore, Phase: "candidate_missing", NextAction: "prepare_candidate"},
				{Bundle: inferyard.DefaultBundlePelican, Phase: "candidate_missing", NextAction: "prepare_candidate"},
			}},
		reports:             []core.ReportSummary{previewReportSummary("preview-report")},
		modelEvidence:       seedPreviewModelEvidence(model),
		engineUpdates:       seedPreviewEngineUpdates(engine),
		reportExclusivities: seedPreviewReportExclusivities(),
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

func previewCompleted(s *viewState) {
	s.benchFlowOpen = false
	s.task.stage, s.task.report = "done", "preview-report"
	s.progress.NextAction, s.progress.DefaultScopeComplete = "done", true
	s.progress.Report = inferyard.ProgressReport{Status: "present", Path: previewValue("preview-report"), Runs: []string{"preview-run"}}
	for i := range s.progress.Bundles {
		s.progress.Bundles[i].Phase, s.progress.Bundles[i].NextAction = "run_complete", "none"
	}
	const batchID = "preview-batch-01"
	s.history.Batches = []core.BatchSummary{{
		BatchId: batchID, Path: "/preview/results/" + batchID,
		Runs: []core.RunSummary{
			previewHistoryRun("preview-batch-run", batchID, "Preview-Small.gguf", s.engine, inferyard.DefaultBundlePelican, "partial", "partial", "interrupted_checkpoint", true, "2026-10-17T00:12:00Z", "", &core.RunScore{Passed: 2, Valid: 5, Rate: previewValue(0.4)}),
			previewHistoryRun("preview-batch-failed", batchID, "Preview-Small.gguf", s.engine, inferyard.DefaultBundleCore, "failed", "incomplete", "engine_connection_lost", true, "2026-10-17T00:08:00Z", "2026-10-17T00:09:45Z", &core.RunScore{Passed: 4, Valid: 6, Failed: 2}),
		},
	}}
	s.history.StandaloneRuns = append(s.history.StandaloneRuns[:1],
		previewHistoryRun("preview-run-small", "", "Preview-Small.gguf", "mlx-lm · 0.32.2", inferyard.DefaultBundleCore, "complete", "complete", "", false, "2026-10-16T23:30:00Z", "2026-10-16T23:32:18Z", &core.RunScore{Passed: 10, Valid: 13, Rate: previewValue(10.0 / 13)}),
		previewHistoryRun("preview-failed-run", "", s.model, s.engine, inferyard.DefaultBundleCore, "failed", "incomplete", "engine_connection_lost", false, "2026-10-16T22:15:00Z", "2026-10-16T22:16:04Z", nil),
		previewHistoryRun("preview-cancelled-run", "", "Preview-Small.gguf", s.engine, inferyard.DefaultBundlePelican, "cancelled", "incomplete", "user_cancelled", false, "2026-10-16T21:40:00Z", "2026-10-16T21:40:28Z", nil),
	)
	s.reports = []core.ReportSummary{previewReportSummary("preview-report"), previewReportSummary("compare-report")}
	seedPreviewSpeedHistory(s)
}

func previewDetailFixture(id string) *core.RunTaskDetail {
	return &core.RunTaskDetail{
		Task: core.RunTask{TaskId: id, Kind: "run", State: "running", Bundle: previewValue(inferyard.DefaultBundleCore), RunId: previewValue("preview-run"), RunPath: previewValue("/preview/results/preview-run"), StartedAt: previewValue("2026-10-16T23:59:08Z")},
		Progress: &core.RunProgress{Done: 42, Total: previewValue(int64(120)), Phase: previewValue("formal"), CurrentCaseId: previewValue("preview-case-043"), Cases: []core.CaseProgress{
			{CaseId: "preview-case-001", State: "completed", Category: previewValue(l10n.TR("preview.fixture.category")), QualityState: previewValue("pass"), DurationMs: previewValue(1240.0), Prompt: previewValue("Compute 24 * 17 and output only the final integer."), Response: previewValue("408")},
			{CaseId: "preview-case-002", State: "failed", Category: previewValue(l10n.TR("preview.fixture.category")), ErrorCategory: previewValue("preview_failure"), Prompt: previewValue("Summarize the key trade-offs between KV cache quantization and attention throughput in two sentences.")},
		}},
		Resources: append(append(
			previewResourceSamples(1, "2026-10-17T00:00:00Z", 10<<30, 2<<30, 120),
			previewResourceSamples(6, "2026-10-17T00:00:01Z", 9<<30, 3<<30, 240)...),
			previewResourceSamples(11, "2026-10-17T00:00:02Z", 10<<30, 2<<30, 180)...),
	}
}

func previewResourceSamples(seq int64, utc string, available, rss int64, cpu float64) []core.ResourceSample {
	stamp, _ := time.Parse(time.RFC3339Nano, utc)
	rows := make([]core.ResourceSample, 0, 5)
	for i, item := range []struct {
		metric, name, unit string
		value              float64
	}{
		{"system_mem_available", "preview:available", "bytes", float64(available)},
		{"service_rss", "preview:rss", "bytes", float64(rss)},
		{"service_cpu_percent", "preview:cpu", "%", cpu},
		{"temperature", "AppleSMC:Tg0C", "celsius", 40 + cpu/20},
		{"temperature", "AppleSMC:Tp0C", "celsius", 50 + cpu/20},
	} {
		start := stamp.UnixNano() + int64(i)*1_000_000
		rows = append(rows, core.ResourceSample{
			Source: core.ResourceSource{Metric: item.metric, Name: item.name, Unit: item.unit, Collector: "preview", ClockID: "preview-clock"},
			Seq:    seq + int64(i), Utc: utc, ReadStartedNs: start, ReadFinishedNs: start + 100_000,
			Phase: "formal", Value: previewValue(item.value),
		})
	}
	return rows
}

func previewDenseResources(s *viewState) {
	s.detailID = "dense-resources"
	s.detail = previewDetailFixture(s.detailID)
	s.detail.Task.State, s.detail.Resources, s.downloads = "done", nil, nil
	for i := range 158 {
		utc := time.Date(2026, 10, 20, 9, 21, i, 570000000, time.UTC).Format(time.RFC3339Nano)
		s.detail.Resources = append(s.detail.Resources, previewResourceSamples(int64(i*5+1), utc, int64(3<<30)+int64(i%18)*(1<<24), 1<<28, 0)[:2]...)
	}
}

func previewMultiSensorResources(s *viewState) {
	s.detailID = "multi-sensor-resources"
	s.detail = previewDetailFixture(s.detailID)
	s.detail.Task.State, s.detail.Resources, s.downloads = "done", nil, nil
	for i := range 32 {
		utc := time.Date(2026, 10, 20, 9, 21, i, 0, time.UTC).Format(time.RFC3339Nano)
		rows := previewResourceSamples(int64(i*5+1), utc, 3<<30, 1<<28, 120+float64(i%12)*10)
		if i == 16 {
			rows[4].Value, rows[4].MissingReason = nil, previewValue("smc_source_unavailable")
		}
		s.detail.Resources = append(s.detail.Resources, rows...)
	}
}

func previewLibraryEdgeStatesScene(s *viewState) {
	s.selected, s.downloads = "models", nil
	extraRoot := "/preview/extra-models"
	s.registry.ModelRoots = append(s.registry.ModelRoots, extraRoot)
	s.settings.Settings.ExtraModelsRoots, s.settings.Effective.ExtraModelsRoots = []string{extraRoot}, []string{extraRoot}
	s.registry.Models = append(s.registry.Models, core.ModelAsset{
		Name: "DeepSeek-R1-Distill-32B-Q4_K_M.gguf", Format: "gguf", Architecture: "qwen2", Available: false,
		SizeBytes: previewValue(int64(19 << 30)), Path: "/Volumes/ExternalSSD/models/DeepSeek-R1-Distill-32B-Q4_K_M.gguf",
	})
	brokenName := l10n.TRf("preview.engine.local_name", "family", "vllm")
	s.registry.Engines = append(s.registry.Engines, core.EngineAsset{Name: brokenName, Family: "vllm", Kind: "local_installation", Source: l10n.TR("preview.source.local_manifest"), Path: "/preview/vllm.json"})
	s.settings.Settings.EngineInstallations = append(s.settings.Settings.EngineInstallations, "/preview/vllm.json")
	if s.checks.Engines == nil {
		s.checks.Engines = map[string]core.EngineEligibility{}
	}
	s.checks.Engines[brokenName] = core.EngineEligibility{State: core.EngineCheckIneligible, Family: "vllm", VerificationScope: "installation", Reason: "local_engine_python_venv_required"}
}

func previewLibraryModelCardsScene(s *viewState) {
	s.selected = "models"
	modelsRoot := emptyText(s.settings.Effective.ModelsRoot)
	if modelsRoot == "" {
		modelsRoot = "/preview/models"
	}
	qwen4bDir := modelsRoot + "/qwen3-4b-q4km"
	s.registry.Models = []core.ModelAsset{
		{Name: "Qwen3-4B-Q4_K_M.gguf", Format: "gguf", Architecture: "qwen3", ContextLength: previewValue(int64(40960)), SizeBytes: previewValue(int64(2497280256)), Available: true, Path: qwen4bDir + "/Qwen3-4B-Q4_K_M.gguf", Deletable: true},
		{Name: "Ternary-Bonsai-2.5-27B-PTQ1_0.gguf", Format: "gguf", Architecture: "bonsai", ContextLength: previewValue(int64(32768)), SizeBytes: previewValue(int64(5993834848)), Available: true, Path: modelsRoot + "/Ternary-Bonsai-2.5-27B-PTQ1_0.gguf", Deletable: true},
		{Name: "Qwen3-0.6B-4bit", Format: "directory", Architecture: "qwen3", ContextLength: previewValue(int64(40960)), SizeBytes: previewValue(int64(420000000)), Available: true, Path: modelsRoot + "/Qwen3-0.6B-4bit", Deletable: true},
		{Name: "Custom-Local-Llama-8B-Q5_K_M.gguf", Format: "gguf", Architecture: "llama", ContextLength: previewValue(int64(8192)), SizeBytes: previewValue(int64(6150000000)), Available: true, Path: modelsRoot + "/Custom-Local-Llama-8B-Q5_K_M.gguf", Deletable: true},
		{Name: "Qwen3-0.6B-Q8_0.gguf", Format: "gguf", Architecture: "qwen3", ContextLength: previewValue(int64(40960)), SizeBytes: previewValue(int64(639446688)), Available: true, Path: modelsRoot + "/Qwen3-0.6B-Q8_0.gguf", Deletable: true},
		{Name: "DeepSeek-R1-Distill-32B-Q4_K_M.gguf", Format: "gguf", Architecture: "qwen2", ContextLength: previewValue(int64(32768)), SizeBytes: previewValue(int64(19 << 30)), Available: false, Reason: "path_missing", Path: "/Volumes/ExternalSSD/models/DeepSeek-R1-Distill-32B-Q4_K_M.gguf"},
	}
	s.registry.TotalModelBytes = 2497280256 + 5993834848 + 420000000 + 6150000000 + 639446688 + (19 << 30)
	s.model = "Qwen3-4B-Q4_K_M.gguf"
	if s.modelEvidence == nil {
		s.modelEvidence = map[string]core.ModelEvidenceSummary{}
	}
	s.modelEvidence[core.NormalizeModelEvidenceKey("Qwen3-4B-Q4_K_M.gguf")] = core.ModelEvidenceSummary{
		Best:     &core.EngineSpeedRecord{Engine: "llama-cpp", TokensPerSecond: 68.4, ReportRef: "preview-report"},
		ByEngine: []core.EngineSpeedRecord{{Engine: "llama-cpp", TokensPerSecond: 68.4, ReportRef: "preview-report"}, {Engine: "lmstudio", TokensPerSecond: 61.2, ReportRef: "preview-report"}},
	}
	s.modelEvidence[core.NormalizeModelEvidenceKey("Ternary-Bonsai-2.5-27B-PTQ1_0.gguf")] = core.ModelEvidenceSummary{
		Best:     &core.EngineSpeedRecord{Engine: "llama-cpp", TokensPerSecond: 34.8, ReportRef: "preview-report"},
		ByEngine: []core.EngineSpeedRecord{{Engine: "llama-cpp", TokensPerSecond: 34.8, ReportRef: "preview-report"}},
	}
	qwenEntry, _ := core.CatalogEntryByID("model-qwen3-4b-q4km")
	smolEntry, _ := core.CatalogEntryByID("model-smollm2-135m")
	s.downloads = []core.DownloadTask{
		{TaskId: "preview-dl-qwen4b-done", Kind: "model", State: "done", SourceUrl: qwenEntry.MirrorURL, OutName: "qwen3-4b-q4km", OutDir: qwen4bDir, FileName: previewValue("Qwen3-4B-Q4_K_M.gguf"), DownloadedBytes: qwenEntry.Bytes, TotalBytes: previewValue(qwenEntry.Bytes)},
		{TaskId: "preview-dl-smollm2-active", Kind: "model", State: "downloading", SourceUrl: smolEntry.MirrorURL, OutName: "smollm2-135m", OutDir: modelsRoot + "/smollm2-135m", FileName: previewValue("SmolLM2-135M-Instruct-Q4_K_M.gguf"), DownloadedBytes: smolEntry.Bytes / 2, TotalBytes: previewValue(smolEntry.Bytes), BytesPerSecond: previewValue(float64(18 << 20))},
	}
}

func previewNotificationsScene(s *viewState) {
	previewCompleted(s)
	s.selected = "benchmarks"
	nc := s.notifications()
	nc.items, nc.nextID = nil, 0
	baseTime, hold := time.Date(2026, 10, 17, 0, 0, 0, 0, time.UTC), 10*time.Minute
	for _, n := range []studioNotification{
		{Key: "dl:preview-polystrata-blocked:failed", Title: l10n.TR("desktop.notif.download.polystrata.failed.title"), Body: l10n.TRf("notif.download.polystrata.failed.body", "label", "PolyStrata · coder · IQ1_M"), Kind: stateDanger, CreatedAt: baseTime.Add(-4 * time.Minute), AutoDismissAfter: hold, NeedsDecision: true, Primary: &notificationAction{Label: l10n.TR("notif.action.view_and_retry"), OnClick: func() { s.navigateTo("engines", "") }}},
		{Key: "engine-updates:preview", Title: l10n.TR("notif.engine_updates.available.title"), Body: l10n.TRf("notif.engine_updates.available.body", "count", 1, "engines", "llama.cpp (b11146)"), Kind: stateInfo, CreatedAt: baseTime.Add(-2 * time.Minute), AutoDismissAfter: hold, Primary: &notificationAction{Label: l10n.TR("notif.action.view_engines"), OnClick: func() { s.navigateTo("engines", "") }}},
		{Key: "report:preview-report", Title: l10n.TR("common.report_ready"), Body: l10n.TRf("notif.report_created.body_id", "id", "preview-report"), Kind: stateSuccess, CreatedAt: baseTime.Add(-30 * time.Second), AutoDismissAfter: hold, Primary: &notificationAction{Label: l10n.TR("common.action.view_report"), OnClick: func() { s.openReport("preview-report") }}},
		{Key: "run:preview-run:done", Title: l10n.TRf("desktop.notif.run.done.title", "name", l10n.TRf("desktop.notif.run.name_bundle", "bundle", inferyard.DefaultBundleCore)), Body: l10n.TR("notif.run.done.body"), Kind: stateSuccess, CreatedAt: baseTime.Add(-8 * time.Minute), Primary: &notificationAction{Label: l10n.TR("notif.action.view_details"), OnClick: func() { s.navigateTo("benchmarks", ""); s.selectTask("preview-run") }}},
	} {
		s.pushNotification(n)
	}
	if len(nc.items) > 0 {
		nc.items[0].VisibleOnScreen = false
		nc.items = append(nc.items[1:], nc.items[0])
	}
}

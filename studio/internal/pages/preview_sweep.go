//go:build ui_debug && !release

package pages

import (
	"encoding/json"
	"os"
	"strconv"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
)

func previewSweepHardware() core.SweepHardware {
	return core.SweepHardware{
		Hardware:      json.RawMessage(`{"cpu_model":"Apple M4 Pro","logical_cpus":14,"memory_total_bytes":51539607552,"apple_silicon":true}`),
		CapturedAt:    "2026-11-30T10:00:00Z",
		OS:            "darwin",
		Arch:          "arm64",
		EngineVersion: "b5123",
	}
}

func previewSweepBase(s *viewState) core.StandaloneStartRequest {
	model := s.model
	if model == "" {
		model = "Qwen3-8B-Q4_K_M.gguf"
	}
	engine := s.engine
	if engine == "" {
		engine = "llama.cpp"
	}
	gpuAll := -1
	threads := 8
	return core.StandaloneStartRequest{
		Model:       model,
		Engine:      engine,
		ContextSize: 16384,
		GPULayers:   &gpuAll,
		Threads:     &threads,
	}
}

func previewSweepCommand(req core.StandaloneStartRequest) []string {
	cmd := []string{
		"/preview/engines/llama-server",
		"-m", "/preview/models/" + req.Model,
		"-c", strconv.FormatInt(req.ContextSize, 10),
	}
	if req.GPULayers != nil {
		cmd = append(cmd, "--n-gpu-layers", strconv.Itoa(*req.GPULayers))
	}
	if req.Threads != nil {
		cmd = append(cmd, "--threads", strconv.Itoa(*req.Threads))
	}
	cmd = append(cmd, req.ExtraArgs...)
	return cmd
}

func previewSweepMetrics(passed, valid int64, complete bool, tps, peakGiB float64) *core.ReportCompareMetrics {
	p, v, c, speed := passed, valid, complete, tps
	peak := peakGiB * (1 << 30)
	m := &core.ReportCompareMetrics{
		Passed:                &p,
		Valid:                 &v,
		QualityComplete:       &c,
		OutputTokensPerSecond: &speed,
		DecodeTokensPerSecond: &speed,
		PeakMemoryBytes:       &peak,
	}
	if complete && valid > 0 {
		rate := float64(passed) / float64(valid)
		m.Rate = &rate
	}
	return m
}

func previewSweepRegisterReport(s *viewState, item core.SweepItem, model string) {
	ps, ok := s.preview.(*previewSession)
	if !ok || ps == nil || item.ReportPath == "" || item.Metrics == nil {
		return
	}
	if ps.indexes == nil {
		ps.indexes = map[string]*core.ReportIndex{}
	}
	idx, err := inferyard.ParseStudioReport(previewReportJSON)
	if err != nil || len(idx.Runs) == 0 {
		return
	}
	run := &idx.Runs[0]
	run.Source.RunID = item.RunID
	run.Source.Path = item.RunPath
	run.Model = model
	run.Profile.Title = previewValue(model)
	run.Facets.BundleLabel = core.SweepBundle
	run.Dashboard.Quality.Numerator = item.Metrics.Passed
	run.Dashboard.Quality.Denominator = item.Metrics.Valid
	if item.Metrics.QualityComplete != nil {
		run.Dashboard.Quality.Complete = *item.Metrics.QualityComplete
		if *item.Metrics.QualityComplete {
			run.Dashboard.Quality.Reason = nil
		} else {
			run.Dashboard.Quality.Reason = previewValue("quality_incomplete_or_not_applicable")
		}
	}
	if item.Metrics.OutputTokensPerSecond != nil {
		if run.Dashboard.Throughput == nil {
			run.Dashboard.Throughput = &core.ReportThroughput{}
		}
		tps := *item.Metrics.OutputTokensPerSecond
		run.Dashboard.Throughput.OutputTokensPerSecond = &tps
	}
	if item.Metrics.PeakMemoryBytes != nil {
		peak := *item.Metrics.PeakMemoryBytes
		run.Dashboard.SampledPeakRSSBytes = &peak
		run.Dashboard.SampledPeakRSSReason = nil
	}
	ps.indexes[item.ReportPath] = &idx
	modified := item.FinishedAt
	if modified == "" {
		modified = item.StartedAt
	}
	var runPaths []*string
	if item.RunPath != "" {
		rp := item.RunPath
		runPaths = []*string{&rp}
	}
	summary := core.ReportSummary{
		ReportId:     item.ReportPath,
		Path:         item.ReportPath,
		ModifiedAt:   previewValue(modified),
		RunIds:       []string{item.RunID},
		RunPaths:     runPaths,
		RunSummaries: []core.ReportListRun{core.ReportListRunFromStudioRun(*run)},
	}
	replaced := false
	for i := range s.reports {
		if s.reports[i].ReportId == summary.ReportId {
			s.reports[i] = summary
			replaced = true
			break
		}
	}
	if !replaced {
		s.reports = append([]core.ReportSummary{summary}, s.reports...)
	}
}

func previewSweepSeedHistoryRun(s *viewState, runID, runPath, status, startedAt, finishedAt string) {
	model, engine, bundle := s.model, s.engine, core.SweepBundle
	started, finished := startedAt, finishedAt
	s.history.StandaloneRuns = append([]core.RunSummary{{
		RunId:      runID,
		Path:       runPath,
		ModelName:  &model,
		Engine:     &engine,
		Bundle:     &bundle,
		Status:     status,
		Sealed:     status == "complete",
		StartedAt:  &started,
		FinishedAt: &finished,
	}}, s.history.StandaloneRuns...)
}

func previewSweepConfigScene(s *viewState) {
	s.downloads = nil
	s.selected = "benchmarks"
	s.benchFlowOpen = true
	s.benchmarksTab = benchmarksTabTasks
	s.closeSweep()
	w := s.ensureSpeedWorkspace()
	w.selected = false
	w.sweep = true
	w.typeTab = 2
	w.typeTabSeen = 2
	l := s.sweepState()
	l.mode = sweepModeParams
	l.speedFloor = "20"
	l.values[core.RunParamFlashAttn] = map[string]bool{"on": true, "off": true}
	l.values[core.RunParamKVCacheType] = map[string]bool{"f16": true, "q8_0": true}
	l.plan = nil
	l.planKey = ""
}

func previewSweepRunningScene(s *viewState) {
	s.downloads = nil
	base := previewSweepBase(s)
	req0 := base
	req0.ExtraArgs = []string{"-fa", "on", "-ctk", "f16", "-ctv", "f16"}
	req1 := base
	req1.ExtraArgs = []string{"-fa", "on", "-ctk", "q8_0", "-ctv", "q8_0"}
	req2 := base
	req2.ExtraArgs = []string{"-fa", "off", "-ctk", "f16", "-ctv", "f16"}
	req3 := base
	req3.ExtraArgs = []string{"-fa", "off", "-ctk", "q8_0", "-ctv", "q8_0"}

	now := time.Now().UTC()
	rec := core.SweepRecord{
		SchemaVersion: 1,
		ID:            "previewrun000001",
		NodeID:        core.LocalNodeID,
		State:         core.SweepStateRunning,
		CreatedAt:     now.Add(-2*time.Minute - 15*time.Second).Format(time.RFC3339),
		UpdatedAt:     now.Format(time.RFC3339),
		Family:        "llama-cpp",
		Bundle:        core.SweepBundle,
		ReasoningMode: core.ReasoningModeOff,
		SpeedFloorTPS: 20,
		Base:          base,
		Axes: []core.SweepAxis{
			{Field: core.RunParamFlashAttn, Values: []string{"on", "off"}},
			{Field: core.RunParamKVCacheType, Values: []string{"f16", "q8_0"}},
		},
		Hardware: previewSweepHardware(),
		Items: []core.SweepItem{
			{
				SweepPlanItem: core.SweepPlanItem{
					Index:   0,
					Values:  map[core.RunParamField]string{core.RunParamFlashAttn: "on", core.RunParamKVCacheType: "f16"},
					Request: req0,
					Status:  core.SweepItemDone,
				},
				RunID:      "preview-sweep-run-0",
				RunPath:    "/preview/results/preview-sweep-run-0",
				ReportPath: "preview-sweep-report-run-0",
				Command:    previewSweepCommand(req0),
				StartedAt:  "2026-11-30T10:00:10Z",
				FinishedAt: "2026-11-30T10:01:40Z",
				Metrics:    previewSweepMetrics(106, 120, true, 39.4, 7.25),
			},
			{
				SweepPlanItem: core.SweepPlanItem{
					Index:   1,
					Values:  map[core.RunParamField]string{core.RunParamFlashAttn: "on", core.RunParamKVCacheType: "q8_0"},
					Request: req1,
					Status:  core.SweepItemRunning,
				},
				Command: previewSweepCommand(req1),
			},
			{
				SweepPlanItem: core.SweepPlanItem{
					Index:   2,
					Values:  map[core.RunParamField]string{core.RunParamFlashAttn: "off", core.RunParamKVCacheType: "f16"},
					Request: req2,
					Status:  core.SweepItemPending,
				},
			},
			{
				SweepPlanItem: core.SweepPlanItem{
					Index:   3,
					Values:  map[core.RunParamField]string{core.RunParamFlashAttn: "off", core.RunParamKVCacheType: "q8_0"},
					Request: req3,
					Status:  core.SweepItemExcluded,
					Reason:  core.SweepExcludeInvalidCombo,
				},
			},
		},
	}
	previewSweepRegisterReport(s, rec.Items[0], base.Model)
	s.sweeps = []core.SweepRecord{rec}
	previewSweepSeedHistoryRun(s, rec.Items[0].RunID, rec.Items[0].RunPath, "complete", rec.Items[0].StartedAt, rec.Items[0].FinishedAt)
	s.openSweep(rec.ID)
}

func previewSweepPartialFailedScene(s *viewState) {
	s.downloads = nil
	base := previewSweepBase(s)
	est, avail := 42.6, 36.0
	req0 := base
	req0.ContextSize = 8192
	req1 := base
	req1.ContextSize = 16384
	req2 := base
	req2.ContextSize = 32768
	req3 := base
	req3.ContextSize = 65536

	rec := core.SweepRecord{
		SchemaVersion: 1,
		ID:            "previewfail00002",
		NodeID:        core.LocalNodeID,
		State:         core.SweepStateInterrupted,
		CreatedAt:     "2026-11-30T10:10:00Z",
		UpdatedAt:     "2026-11-30T10:14:20Z",
		Family:        "llama-cpp",
		Bundle:        core.SweepBundle,
		ReasoningMode: core.ReasoningModeOff,
		SpeedFloorTPS: 20,
		Base:          base,
		Axes:          []core.SweepAxis{{Field: core.SweepAxisContextSize, Values: []string{"8192", "16384", "32768", "65536"}}},
		Hardware:      previewSweepHardware(),
		Items: []core.SweepItem{
			{
				SweepPlanItem: core.SweepPlanItem{Index: 0, Values: map[core.RunParamField]string{core.SweepAxisContextSize: "8192"}, Request: req0, Status: core.SweepItemDone},
				RunID:         "preview-sweep-partial-0",
				RunPath:       "/preview/results/preview-sweep-partial-0",
				ReportPath:    "preview-sweep-report-partial-0",
				Exclusivity:   core.ExclusivityExternal,
				Command:       previewSweepCommand(req0),
				StartedAt:     "2026-11-30T10:10:15Z",
				FinishedAt:    "2026-11-30T10:12:10Z",
				Metrics:       previewSweepMetrics(104, 120, true, 41.2, 6.10),
			},
			{
				SweepPlanItem: core.SweepPlanItem{Index: 1, Values: map[core.RunParamField]string{core.SweepAxisContextSize: "16384"}, Request: req1, Status: core.SweepItemFailed},
				Error:         &core.ApiError{Code: "engine_start_failed", Message: "CUDA/Metal buffer allocation failed"},
				LogTail:       []string{"ggml_metal_buffer_init: failed to allocate 14.2 GiB", "llama_init_from_model: failed to initialize KV cache", "exit status 1"},
				StartedAt:     "2026-11-30T10:12:20Z",
				FinishedAt:    "2026-11-30T10:13:05Z",
			},
			{
				SweepPlanItem: core.SweepPlanItem{Index: 2, Values: map[core.RunParamField]string{core.SweepAxisContextSize: "32768"}, Request: req2, Status: core.SweepItemPending},
			},
			{
				SweepPlanItem: core.SweepPlanItem{
					Index: 3, Values: map[core.RunParamField]string{core.SweepAxisContextSize: "65536"}, Request: req3,
					Status: core.SweepItemExcluded, Reason: core.SweepExcludeMemoryExceeded, EstimatedGB: &est, AvailableGB: &avail,
				},
			},
		},
	}
	previewSweepRegisterReport(s, rec.Items[0], base.Model)
	s.sweeps = []core.SweepRecord{rec}
	previewSweepSeedHistoryRun(s, rec.Items[0].RunID, rec.Items[0].RunPath, "complete", rec.Items[0].StartedAt, rec.Items[0].FinishedAt)
	s.openSweep(rec.ID)
	r := s.sweepResultUI()
	r.table.selectedKey = 1
	r.expandedLog[1] = true
}

func previewSweepCompletedScene(s *viewState) {
	s.downloads = nil
	base := previewSweepBase(s)
	req0 := base
	req0.ExtraArgs = []string{"-fa", "on", "-ctk", "q8_0", "-ctv", "q8_0"}
	req1 := base
	req1.ExtraArgs = []string{"-fa", "on", "-ctk", "f16", "-ctv", "f16"}
	req2 := base
	req2.ExtraArgs = []string{"-fa", "off", "-ctk", "f16", "-ctv", "f16"}
	req3 := base
	req3.ExtraArgs = []string{"-fa", "off", "-ctk", "q8_0", "-ctv", "q8_0"}

	rec := core.SweepRecord{
		SchemaVersion: 1,
		ID:            "previewdone00003",
		NodeID:        core.LocalNodeID,
		State:         core.SweepStateCompleted,
		CreatedAt:     "2026-11-30T10:20:00Z",
		UpdatedAt:     "2026-11-30T10:28:45Z",
		Family:        "llama-cpp",
		Bundle:        core.SweepBundle,
		ReasoningMode: core.ReasoningModeOff,
		SpeedFloorTPS: 20,
		Base:          base,
		Axes: []core.SweepAxis{
			{Field: core.RunParamFlashAttn, Values: []string{"on", "off"}},
			{Field: core.RunParamKVCacheType, Values: []string{"q8_0", "f16"}},
		},
		Hardware: previewSweepHardware(),
		Items: []core.SweepItem{
			{
				SweepPlanItem: core.SweepPlanItem{Index: 0, Values: map[core.RunParamField]string{core.RunParamFlashAttn: "on", core.RunParamKVCacheType: "q8_0"}, Request: req0, Status: core.SweepItemDone},
				RunID:         "preview-sweep-done-0",
				RunPath:       "/preview/results/preview-sweep-done-0",
				ReportPath:    "preview-sweep-report-done-0",
				Command:       previewSweepCommand(req0),
				StartedAt:     "2026-11-30T10:20:10Z",
				FinishedAt:    "2026-11-30T10:22:30Z",
				Metrics:       previewSweepMetrics(112, 120, true, 46.8, 5.85),
			},
			{
				SweepPlanItem: core.SweepPlanItem{Index: 1, Values: map[core.RunParamField]string{core.RunParamFlashAttn: "on", core.RunParamKVCacheType: "f16"}, Request: req1, Status: core.SweepItemDone},
				RunID:         "preview-sweep-done-1",
				RunPath:       "/preview/results/preview-sweep-done-1",
				ReportPath:    "preview-sweep-report-done-1",
				Exclusivity:   core.ExclusivityExternal,
				Command:       previewSweepCommand(req1),
				StartedAt:     "2026-11-30T10:22:45Z",
				FinishedAt:    "2026-11-30T10:25:15Z",
				Metrics:       previewSweepMetrics(110, 120, true, 38.4, 7.10),
			},
			{
				SweepPlanItem: core.SweepPlanItem{Index: 2, Values: map[core.RunParamField]string{core.RunParamFlashAttn: "off", core.RunParamKVCacheType: "f16"}, Request: req2, Status: core.SweepItemDone},
				RunID:         "preview-sweep-done-2",
				RunPath:       "/preview/results/preview-sweep-done-2",
				ReportPath:    "preview-sweep-report-done-2",
				Command:       previewSweepCommand(req2),
				StartedAt:     "2026-11-30T10:25:30Z",
				FinishedAt:    "2026-11-30T10:28:10Z",
				Metrics:       previewSweepMetrics(102, 120, false, 31.2, 7.35),
			},
			{
				SweepPlanItem: core.SweepPlanItem{Index: 3, Values: map[core.RunParamField]string{core.RunParamFlashAttn: "off", core.RunParamKVCacheType: "q8_0"}, Request: req3, Status: core.SweepItemExcluded, Reason: core.SweepExcludeInvalidCombo},
			},
		},
	}
	reco := core.RecommendSweep(rec.Items, rec.SpeedFloorTPS)
	rec.Recommendation = &reco
	s.sweeps = []core.SweepRecord{rec}
	for i := 2; i >= 0; i-- {
		it := rec.Items[i]
		previewSweepRegisterReport(s, it, base.Model)
		status := "complete"
		if it.Metrics != nil && it.Metrics.QualityComplete != nil && !*it.Metrics.QualityComplete {
			status = "partial"
		}
		previewSweepSeedHistoryRun(s, it.RunID, it.RunPath, status, it.StartedAt, it.FinishedAt)
	}
	s.openSweep(rec.ID)
	r := s.sweepResultUI()
	r.table.selectedKey = 0
	r.expandedCmd[0] = true
}

func previewReportsBatchesScene(s *viewState) {
	previewSweepCompletedScene(s)
	compare := previewReportSummary("compare-report")
	s.reports = append(s.reports, compare)

	// Add realistic multi-node reports (including an offline CUDA sweep report without an
	// explicit engine name) so the preview exercises full table density and remote provenance.
	seedPreviewNodes(s)
	s.nodes.activeID = core.LocalNodeID
	var unified []core.UnifiedReportSummary
	for _, rep := range s.reports {
		excl := core.ExclusivityExclusive
		if rep.ReportId == "preview-sweep-report-done-1" {
			excl = core.ExclusivityExternal
		}
		unified = append(unified, core.UnifiedReportSummary{
			ReportSummary: rep,
			ReportRef:     rep.ReportId,
			NodeID:        core.LocalNodeID,
			NodeName:      core.LocalNodeID,
			Exclusivity:   excl,
			SourceOnline:  true,
		})
	}
	remoteSweepID := "previewrem00004"
	remoteSweep := s.sweeps[0]
	remoteSweep.ID = remoteSweepID
	remoteSweep.NodeID = previewWinNodeID
	remoteSweep.Items = []core.SweepItem{s.sweeps[0].Items[0]}
	remoteSweep.Items[0].RunID = "win-lfm2-run-1"
	remoteSweep.Items[0].RunPath = `D:\inferyard\results\win-lfm2-run-1`
	remoteSweep.Items[0].ReportPath = "remote://" + previewWinNodeID + "/rep-win-lfm2-1"
	s.sweeps = append(s.sweeps, remoteSweep)

	passed, valid := int64(95), int64(120)
	outTPS := 93.28
	peakBytes := 5.09 * float64(1<<30)
	ctx8k := int64(8192)
	unified = append(unified, core.UnifiedReportSummary{
		ReportSummary: core.ReportSummary{
			ReportId:   "rep-win-lfm2-1",
			Path:       "/preview/cache/remote_reports/" + previewWinNodeID + "/rep-win-lfm2-1",
			ModifiedAt: previewValue("2026-12-03T11:42:00Z"),
			RunIds:     []string{"win-lfm2-run-1"},
			RunSummaries: []core.ReportListRun{{
				RunID:        "win-lfm2-run-1",
				Model:        "Lfm2-8B-A1B",
				BundleLabel:  "zh-core-v2 · 2.0.0-draft",
				Backend:      "cuda",
				ContextSize:  &ctx8k,
				Quality:      core.ReportQuality{StudioCounts: core.ReportCounts{Numerator: &passed, Denominator: &valid}, Complete: true},
				OutputTPS:    &outTPS,
				PeakRSSBytes: &peakBytes,
			}},
		},
		ReportRef:       "remote://" + previewWinNodeID + "/rep-win-lfm2-1",
		NodeID:          previewWinNodeID,
		NodeName:        "Win-RTX4090",
		IsRemote:        true,
		RemoteReportID:  "rep-win-lfm2-1",
		VerifiedFromRaw: true,
		Exclusivity:     core.ExclusivityExclusive,
		SourceOnline:    false,
		RemoteRunPaths:  []string{`D:\inferyard\results\win-lfm2-run-1`},
	})
	s.nodes.unifiedReports = unified
	s.nodes.reportsLoaded = true
	if os.Getenv("INFERYARD_DEBUG_EXPAND_REPORTS") == "1" {
		s.expandedReportCards = map[string]bool{"unified-report-compare-report": true}
	}

	if s.sweepResult != nil {
		s.sweepResult.openedID = ""
	}
	s.closeOpenedReport()
	s.selected = "reports"
	s.reportsTab = reportsTabList
}

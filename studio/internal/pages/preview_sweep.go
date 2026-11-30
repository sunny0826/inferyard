//go:build ui_debug && !release

package pages

import (
	"encoding/json"

	"inferyard/studio/internal/core"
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

func previewSweepSeedHistoryRun(s *viewState, runID, runPath, status string) {
	model, engine, bundle := s.model, s.engine, core.SweepBundle
	started := "2026-11-30T10:01:00Z"
	finished := "2026-11-30T10:03:00Z"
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

	rec := core.SweepRecord{
		SchemaVersion: 1,
		ID:            "previewrun000001",
		NodeID:        core.LocalNodeID,
		State:         core.SweepStateRunning,
		CreatedAt:     "2026-11-30T10:00:00Z",
		UpdatedAt:     "2026-11-30T10:02:15Z",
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
				ReportPath: "compare-report",
				Command:    []string{"/preview/engines/llama-server", "-m", "/preview/models/" + base.Model, "-c", "16384", "-fa", "on", "-ctk", "f16", "-ctv", "f16"},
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
				Command: []string{"/preview/engines/llama-server", "-m", "/preview/models/" + base.Model, "-c", "16384", "-fa", "on", "-ctk", "q8_0", "-ctv", "q8_0"},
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
	s.sweeps = []core.SweepRecord{rec}
	previewSweepSeedHistoryRun(s, "preview-sweep-run-0", "/preview/results/preview-sweep-run-0", "complete")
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
				ReportPath:    "compare-report",
				Exclusivity:   core.ExclusivityExternal,
				Command:       []string{"/preview/engines/llama-server", "-m", "/preview/models/" + base.Model, "-c", "8192"},
				FinishedAt:    "2026-11-30T10:12:10Z",
				Metrics:       previewSweepMetrics(104, 120, true, 41.2, 6.10),
			},
			{
				SweepPlanItem: core.SweepPlanItem{Index: 1, Values: map[core.RunParamField]string{core.SweepAxisContextSize: "16384"}, Request: req1, Status: core.SweepItemFailed},
				Error:         &core.ApiError{Code: "engine_start_failed", Message: "CUDA/Metal buffer allocation failed"},
				LogTail:       []string{"ggml_metal_buffer_init: failed to allocate 14.2 GiB", "llama_init_from_model: failed to initialize KV cache", "exit status 1"},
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
	s.sweeps = []core.SweepRecord{rec}
	previewSweepSeedHistoryRun(s, "preview-sweep-partial-0", "/preview/results/preview-sweep-partial-0", "complete")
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
				ReportPath:    "compare-report",
				Command:       []string{"/preview/engines/llama-server", "-m", "/preview/models/" + base.Model, "-c", "16384", "-fa", "on", "-ctk", "q8_0", "-ctv", "q8_0"},
				FinishedAt:    "2026-11-30T10:22:30Z",
				Metrics:       previewSweepMetrics(112, 120, true, 46.8, 5.85),
			},
			{
				SweepPlanItem: core.SweepPlanItem{Index: 1, Values: map[core.RunParamField]string{core.RunParamFlashAttn: "on", core.RunParamKVCacheType: "f16"}, Request: req1, Status: core.SweepItemDone},
				RunID:         "preview-sweep-done-1",
				RunPath:       "/preview/results/preview-sweep-done-1",
				ReportPath:    "compare-report",
				Exclusivity:   core.ExclusivityExternal,
				Command:       []string{"/preview/engines/llama-server", "-m", "/preview/models/" + base.Model, "-c", "16384", "-fa", "on", "-ctk", "f16", "-ctv", "f16"},
				FinishedAt:    "2026-11-30T10:25:15Z",
				Metrics:       previewSweepMetrics(110, 120, true, 38.4, 7.10),
			},
			{
				SweepPlanItem: core.SweepPlanItem{Index: 2, Values: map[core.RunParamField]string{core.RunParamFlashAttn: "off", core.RunParamKVCacheType: "f16"}, Request: req2, Status: core.SweepItemDone},
				RunID:         "preview-sweep-done-2",
				RunPath:       "/preview/results/preview-sweep-done-2",
				ReportPath:    "compare-report",
				Command:       []string{"/preview/engines/llama-server", "-m", "/preview/models/" + base.Model, "-c", "16384", "-fa", "off", "-ctk", "f16", "-ctv", "f16"},
				FinishedAt:    "2026-11-30T10:28:10Z",
				Metrics:       previewSweepMetrics(102, 120, false, 31.2, 7.35),
			},
			{
				SweepPlanItem: core.SweepPlanItem{Index: 3, Values: map[core.RunParamField]string{core.RunParamFlashAttn: "off", core.RunParamKVCacheType: "q8_0"}, Request: req3, Status: core.SweepItemExcluded, Reason: core.SweepExcludeInvalidCombo},
			},
		},
	}
	s.sweeps = []core.SweepRecord{rec}
	previewSweepSeedHistoryRun(s, "preview-sweep-done-0", "/preview/results/preview-sweep-done-0", "complete")
	s.openSweep(rec.ID)
	r := s.sweepResultUI()
	r.table.selectedKey = 0
	r.expandedCmd[0] = true
}

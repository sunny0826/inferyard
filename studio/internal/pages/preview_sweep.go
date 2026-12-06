//go:build ui_debug && !release

package pages

import (
	"encoding/json"
	"fmt"
	"strconv"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
)

const (
	previewComboLlama = "preview-engine · llama-server"
	previewComboMLX   = "preview-mlx · mlx_lm.server"
	previewComboDir   = "Qwen3-4B-MLX-4bit"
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

func previewSweepCommand(req core.StandaloneStartRequest) []string {
	cmd := []string{"/preview/engines/llama-server", "-m", "/preview/models/" + req.Model, "-c", strconv.FormatInt(req.ContextSize, 10)}
	if req.GPULayers != nil {
		cmd = append(cmd, "--n-gpu-layers", strconv.Itoa(*req.GPULayers))
	}
	if req.Threads != nil {
		cmd = append(cmd, "--threads", strconv.Itoa(*req.Threads))
	}
	return append(cmd, req.ExtraArgs...)
}

func previewSweepMetrics(passed, valid int64, complete bool, tps, peakGiB float64) *core.ReportCompareMetrics {
	m := &core.ReportCompareMetrics{
		Passed: previewValue(passed), Valid: previewValue(valid), QualityComplete: previewValue(complete),
		OutputTokensPerSecond: previewValue(tps), DecodeTokensPerSecond: previewValue(tps),
		PeakMemoryBytes: previewValue(peakGiB * (1 << 30)),
	}
	if complete && valid > 0 {
		m.Rate = previewValue(float64(passed) / float64(valid))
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
	run.Source.RunID, run.Source.Path, run.Model, run.Profile.Title = item.RunID, item.RunPath, model, previewValue(model)
	run.Facets.BundleLabel = core.SweepBundle
	run.Dashboard.Quality.Numerator, run.Dashboard.Quality.Denominator = item.Metrics.Passed, item.Metrics.Valid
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
		run.Dashboard.Throughput.OutputTokensPerSecond = previewValue(*item.Metrics.OutputTokensPerSecond)
	}
	if item.Metrics.PeakMemoryBytes != nil {
		run.Dashboard.SampledPeakRSSBytes, run.Dashboard.SampledPeakRSSReason = previewValue(*item.Metrics.PeakMemoryBytes), nil
	}
	ps.indexes[item.ReportPath] = &idx
	modified := item.FinishedAt
	if modified == "" {
		modified = item.StartedAt
	}
	var runPaths []*string
	if item.RunPath != "" {
		runPaths = []*string{previewValue(item.RunPath)}
	}
	summary := core.ReportSummary{
		ReportId: item.ReportPath, Path: item.ReportPath, ModifiedAt: previewValue(modified),
		RunIds: []string{item.RunID}, RunPaths: runPaths, RunSummaries: []core.ReportListRun{core.ReportListRunFromStudioRun(*run)},
	}
	for i := range s.reports {
		if s.reports[i].ReportId == summary.ReportId {
			s.reports[i] = summary
			return
		}
	}
	s.reports = append([]core.ReportSummary{summary}, s.reports...)
}

func previewSweepConfigScene(s *viewState) {
	s.downloads, s.selected, s.benchFlowOpen, s.benchmarksTab = nil, "benchmarks", true, benchmarksTabTasks
	s.closeSweep()
	w := s.ensureSpeedWorkspace()
	w.selected, w.sweep, w.typeTab, w.typeTabSeen = false, true, 2, 2
	l := s.sweepState()
	l.mode, l.speedFloor, l.plan, l.planKey = sweepModeParams, "20", nil, ""
	l.values[core.RunParamFlashAttn] = map[string]bool{"on": true, "off": true}
	l.values[core.RunParamKVCacheType] = map[string]bool{"f16": true, "q8_0": true}
}

func previewComboAssets(s *viewState) {
	s.registry.Engines = append(s.registry.Engines, core.EngineAsset{Name: previewComboMLX, Family: "mlx-lm", Kind: "local_installation", Version: "0.26.3"})
	s.checks.Engines[previewComboMLX] = core.EngineEligibility{State: core.EngineCheckEligible, Family: "mlx-lm", VerificationScope: "installation"}
	s.registry.Models = append(s.registry.Models, core.ModelAsset{Name: previewComboDir, Format: "directory", Available: true})
}

func previewSweepComboConfigScene(s *viewState) {
	previewSweepConfigScene(s)
	previewComboAssets(s)
	l := s.sweepState()
	l.mode = sweepModeCombo
	cl := &l.combo
	cl.init()
	for _, e := range s.sweepComboEngineAssets() {
		cl.engines[e.Name] = true
	}
	for _, m := range s.sweepComboModelAssets() {
		cl.models[m.Name] = true
	}
	values, _ := cl.familyState("llama-cpp")
	values[core.RunParamFlashAttn] = map[string]bool{"on": true, "off": true}
	values[core.RunParamKVCacheType] = map[string]bool{"f16": true, "q8_0": true}
}

func previewSweepComboRecommendedScene(s *viewState) {
	previewComboAssets(s)
	small, q4, ll, mlx := "Preview-Small.gguf", "Preview-Model-Q4.gguf", previewComboLlama, previewComboMLX
	done, excl := core.SweepItemDone, core.SweepItemExcluded
	type rowSpec struct {
		engine, family, model string
		parent                *int
		fa, kv, status        string
		reason                string
		passed                int64
		tps, peak             float64
	}
	rows := []rowSpec{
		{engine: ll, family: "llama-cpp", model: q4, status: done, passed: 106, tps: 38.4, peak: 7.2},
		{engine: ll, family: "llama-cpp", model: small, status: done, passed: 98, tps: 61.2, peak: 3.1},
		{engine: ll, family: "llama-cpp", model: previewComboDir, status: excl, reason: core.SweepExcludeIncompatible},
		{engine: mlx, family: "mlx-lm", model: q4, status: excl, reason: core.SweepExcludeIncompatible},
		{engine: mlx, family: "mlx-lm", model: small, status: excl, reason: core.SweepExcludeIncompatible},
		{engine: mlx, family: "mlx-lm", model: previewComboDir, status: done, passed: 104, tps: 14.2, peak: 3.4},
		{engine: ll, family: "llama-cpp", model: q4, parent: previewValue(0), fa: "on", kv: "f16", status: done, passed: 107, tps: 41.9, peak: 6.8},
		{engine: ll, family: "llama-cpp", model: q4, parent: previewValue(0), fa: "on", kv: "q8_0", status: done, passed: 105, tps: 47.3, peak: 6.8},
		{engine: ll, family: "llama-cpp", model: q4, parent: previewValue(0), fa: "off", kv: "f16", status: done, passed: 104, tps: 33.0, peak: 6.8},
		{engine: ll, family: "llama-cpp", model: q4, parent: previewValue(0), fa: "off", kv: "q8_0", status: excl, reason: core.SweepExcludeInvalidCombo},
		{engine: ll, family: "llama-cpp", model: small, parent: previewValue(1), fa: "on", kv: "f16", status: done, passed: 99, tps: 66.8, peak: 2.7},
		{engine: ll, family: "llama-cpp", model: small, parent: previewValue(1), fa: "on", kv: "q8_0", status: done, passed: 97, tps: 72.5, peak: 2.7},
		{engine: ll, family: "llama-cpp", model: small, parent: previewValue(1), fa: "off", kv: "f16", status: done, passed: 96, tps: 55.1, peak: 2.7},
		{engine: ll, family: "llama-cpp", model: small, parent: previewValue(1), fa: "off", kv: "q8_0", status: excl, reason: core.SweepExcludeInvalidCombo},
	}
	items := make([]core.SweepItem, len(rows))
	for i, r := range rows {
		req := core.StandaloneStartRequest{Model: r.model, Engine: r.engine, ContextSize: 8192}
		var values map[core.RunParamField]string
		if r.fa != "" {
			values = map[core.RunParamField]string{core.RunParamFlashAttn: r.fa, core.RunParamKVCacheType: r.kv}
			req.ExtraArgs = []string{"-fa", r.fa, "-ctk", r.kv, "-ctv", r.kv}
		}
		round := 1
		if r.parent != nil {
			round = 2
		}
		it := core.SweepItem{SweepPlanItem: core.SweepPlanItem{Index: i, Family: r.family, Values: values, Request: req, Status: r.status, Reason: r.reason}, Round: round, Parent: r.parent}
		if r.status == done {
			it.RunID = fmt.Sprintf("preview-combo-run-%d", i)
			it.RunPath = "/preview/results/" + it.RunID
			it.ReportPath = fmt.Sprintf("preview-combo-report-%d", i)
			it.Command = previewSweepCommand(req)
			it.StartedAt, it.FinishedAt = "2026-11-30T11:00:00Z", "2026-11-30T11:01:30Z"
			it.Metrics = previewSweepMetrics(r.passed, 120, true, r.tps, r.peak)
			previewSweepRegisterReport(s, it, r.model)
		}
		items[i] = it
	}
	hw := previewSweepHardware()
	hw.EngineVersion, hw.EngineVersions = "", map[string]string{ll: "b5123", mlx: "0.26.3"}
	reco := core.RecommendSweep(items, 20)
	rec := core.SweepRecord{
		SchemaVersion: 1, ID: "previewcomboreco", NodeID: core.LocalNodeID, State: core.SweepStateCompleted,
		CreatedAt: "2026-11-30T11:00:00Z", UpdatedAt: "2026-11-30T11:24:00Z", Bundle: core.SweepBundle,
		ReasoningMode: core.ReasoningModeOff, SpeedFloorTPS: 20, Base: items[0].Request, Hardware: hw,
		Items: items, Mode: core.SweepModeCombo, Recommendation: &reco,
		Combo: &core.SweepCombo{
			Engines: []string{ll, mlx}, Models: []string{q4, small, previewComboDir}, ContextSize: 8192,
			PromoteK: 3, TieQuestions: core.SweepTieQuestions, Promoted: []int{0, 1, 5}, PromotedAt: "2026-11-30T11:10:00Z",
			Round2Axes: []core.SweepFamilyAxes{{Family: "llama-cpp", Axes: []core.SweepAxis{
				{Field: core.RunParamFlashAttn, Values: []string{"on", "off"}},
				{Field: core.RunParamKVCacheType, Values: []string{"f16", "q8_0"}},
			}}},
		},
	}
	s.downloads, s.sweeps = nil, []core.SweepRecord{rec}
	s.openSweep(rec.ID)
}

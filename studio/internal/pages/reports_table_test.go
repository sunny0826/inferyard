package pages

import (
	"context"
	"encoding/json"
	"math"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
)

func makeBatchReportRun(id, model, family string, ctx int64, passed *int64, tps *float64) core.ReportRun {
	parsed, err := inferyard.ParseStudioReport([]byte(`{"schema_version":3,"kind":"studio-report.v1","runs":[{"source":{"run_id":"base","path":"/private/fixture/base"},"model":"m","threads":null,"diagnostic":false,"facets":{"bundle_label":"zh-core-v2 · 2.0.0-draft.1"},"profile":{"title":"m","engine":{"binary_path":null,"adapter":"local_openai_v1","backend":"metal"},"machine":{"cpu":"Apple M5 Pro","logical_cpus":15,"memory_total_bytes":68719476736}},"summary":{"completion_rate":{"numerator":1,"denominator":1,"excluded":0},"stop_reason":"completed"},"dashboard":{"quality":{"numerator":1,"denominator":1,"excluded":0,"complete":true,"reason":null},"categories":[{"id":"qa","label":"知识问答","rate":{"numerator":1,"denominator":1,"excluded":0}}],"latency":{"sample_count":1,"excluded":0,"min":190,"p50":190,"p95":null,"max":190},"sampled_peak_rss_bytes":5575409664,"sampled_peak_rss_reason":null,"sampled_minimum_available_bytes":42949672960,"minimum_available_reason":null,"throughput":{"requests_per_second":3.1,"requests_per_second_reason":null,"output_tokens_per_second":29.95,"output_tokens_per_second_reason":null,"goodput_per_second":null,"goodput_per_second_reason":"thresholds_not_preregistered"}},"requests":[{"case_id":"c1","category_label":"知识问答","state":"completed","quality":"pass","latency_ms":190}]}]}`))
	if err != nil {
		panic(err)
	}
	r := parsed.Runs[0]
	r.Source.RunID, r.Model, r.Profile.Title = id, model, ptr(model)
	if family != "" {
		r.Profile.Engine.Family = ptr(family)
	}
	if ctx > 0 {
		r.ContextSize = ptr(ctx)
	}
	if passed != nil {
		r.Dashboard.Quality = core.ReportQuality{
			StudioCounts: core.ReportCounts{Numerator: passed, Denominator: ptr(int64(120)), Excluded: ptr(int64(0))}, Complete: true,
		}
		r.Dashboard.Categories = []core.ReportCategory{{ID: "qa", Label: "知识问答", Rate: r.Dashboard.Quality.StudioCounts}}
	} else {
		r.Dashboard.Quality = core.ReportQuality{
			StudioCounts: core.ReportCounts{Numerator: ptr(int64(0)), Denominator: ptr(int64(0)), Excluded: ptr(int64(0))},
			Reason:       ptr("quality_incomplete_or_not_applicable"),
		}
		r.Dashboard.Categories = nil
	}
	if tps != nil {
		r.Dashboard.Throughput.OutputTokensPerSecond, r.Dashboard.Throughput.OutputTokensPerSecondReason = tps, nil
	} else {
		r.Dashboard.Throughput.OutputTokensPerSecond, r.Dashboard.Throughput.OutputTokensPerSecondReason = nil, ptr("observation_missing")
	}
	return r
}

func TestReportsTableRemoteOfflineSweepRowDeclutteredAndAligned(t *testing.T) {
	s := sweepLauncherState()
	rec := sweepResultFixture()
	rec.ID, rec.NodeID, rec.Items = "remotesweepwin01", "node-win", rec.Items[:1]
	rec.Items[0].RunID, rec.Items[0].RunPath, rec.Items[0].ReportPath = "win-lfm2-1", `D:\inferyard\results\win-lfm2-1`, "remote://node-win/rep-win-lfm2-1"
	s.sweeps = []core.SweepRecord{rec}
	s.nodes.snapshots = twoNodeSnapshots("local", "node-win", "win-node", false)
	s.nodes.activeID, s.nodes.reportsLoaded, s.selected = core.LocalNodeID, true, "reports"

	remoteRep := core.UnifiedReportSummary{
		ReportSummary: core.ReportSummary{
			ReportId: "rep-win-lfm2-1", Path: "/cache/remote_reports/node-win/rep-win-lfm2-1",
			ModifiedAt: ptr("2026-12-03T11:42:00Z"), RunIds: []string{"win-lfm2-1"},
			RunSummaries: []core.ReportListRun{{
				RunID: "win-lfm2-1", Model: "Lfm2-8B-A1B", BundleLabel: "zh-core-v2 · 2.0.0-draft",
				Backend: "cuda", ContextSize: ptr(int64(8192)),
				Quality:      core.ReportQuality{StudioCounts: core.ReportCounts{Numerator: ptr(int64(95)), Denominator: ptr(int64(120))}, Complete: true},
				OutputTPS:    ptr(93.28),
				PeakRSSBytes: ptr(5.09 * float64(1<<30)),
			}},
		},
		ReportRef: "remote://node-win/rep-win-lfm2-1", NodeID: "node-win", NodeName: "win-node",
		IsRemote: true, RemoteReportID: "rep-win-lfm2-1", VerifiedFromRaw: true,
		Exclusivity: core.ExclusivityExclusive, RemoteRunPaths: []string{`D:\inferyard\results\win-lfm2-1`},
	}
	s.nodes.unifiedReports = []core.UnifiedReportSummary{remoteRep}

	tt := testUI(func(c *ui.Context) { s.reportsTableView(c) }, 1120, 900)
	tt.Frame()
	requireNoTexts(t, tt, l10n.TR("nodes.reports.offline"), l10n.TR("nodes.reports.verified"), "—")
	requireTexts(t, tt, "Lfm2-8B-A1B", "win-node", "zh-core-v2", "GPU · CUDA", "8K", "95 / 120", "93.28", "5.09 GiB", l10n.TR("reports.exclusivity.exclusive"))

	mainRect := requireFind(t, tt, "Lfm2-8B-A1B")
	batchRect := requireFind(t, tt, l10n.Tf(l10n.LanguageZhHans, "reports.list.open_batch_aria", "id", "rep-win-lfm2-1"))
	openRect := requireFind(t, tt, l10n.Tf(l10n.LanguageZhHans, "reports.list.open_aria", "id", "rep-win-lfm2-1"))
	if mainRect.X+mainRect.W > batchRect.X || batchRect.X+batchRect.W > openRect.X || batchRect.Y != openRect.Y {
		t.Fatalf("misaligned row/actions: main=%+v batch=%+v open=%+v", mainRect, batchRect, openRect)
	}
	requireNoRole(t, tt, ui.RoleButton, l10n.TR("nodes.reports.resume"))
	requireNoRole(t, tt, ui.RoleButton, l10n.TR("nodes.reports.rerun"))

	s.nodes.unifiedReports[0].NodeName = "Workstation-NVIDIA-RTX-4090-CUDA-Benchmark-Runner-With-Maximum-Allowed-Node-Name"
	tt.Frame()
	if m, b := requireFind(t, tt, "Lfm2-8B-A1B"), requireFind(t, tt, l10n.Tf(l10n.LanguageZhHans, "reports.list.open_batch_aria", "id", "rep-win-lfm2-1")); m.X+m.W > b.X {
		t.Fatalf("80-char node name overflowed into actions: main=%+v batch=%+v", m, b)
	}
	s.nodes.unifiedReports[0].NodeName = "win-node"

	rawIdx, _ := coreReportFromFixture(t)
	s.openedReport = &reportViewState{reference: remoteRep.ReportRef, index: &rawIdx}
	detailTester := testUI(func(c *ui.Context) { s.reportView(c) }, 1120, 2200)
	detailTester.Frame()
	wantSource := "win-node · " + l10n.TR("nodes.reports.verified") + " · " + l10n.TR("nodes.remote.offline")
	requireTexts(t, detailTester, l10n.TR("reports.detail.source.machine"), wantSource)
}

func TestReportsTableCompactModeKeepsMetricsVisible(t *testing.T) {
	setTestFontSize(t, "")
	valid := ptr(int64(120))
	ctx16k := ptr(int64(16384))
	s := testState()
	s.reports = []core.ReportSummary{{
		ReportId: "rep-multi-compact", Path: "/ws/reports/rep-multi-compact",
		ModifiedAt: ptr("2026-12-03T11:30:00Z"), RunIds: []string{"r1", "r2"}, RunPaths: []*string{nil, nil},
		RunSummaries: []core.ReportListRun{
			{
				RunID: "r1", Model: "lfm2.5-8b-a1b-q4_k_m.gguf", Engine: "llama.cpp", BundleLabel: "zh-core-v2 · 2.0.0-draft",
				Backend: "metal", ContextSize: ctx16k, OutputTPS: ptr(158.87), PeakRSSBytes: ptr(21.63 * float64(1<<30)),
				Quality: core.ReportQuality{StudioCounts: core.ReportCounts{Numerator: ptr(int64(105)), Denominator: valid}, Complete: true},
			},
			{
				RunID: "r2", Model: "Qwen3-8B-Q4_K_M.gguf", Backend: "cuda", ContextSize: ctx16k, BundleLabel: "zh-core-v2 · 2.0.0-draft",
				OutputTPS: ptr(88.5), PeakRSSBytes: ptr(5.2 * float64(1<<30)),
				Quality: core.ReportQuality{StudioCounts: core.ReportCounts{Numerator: ptr(int64(90)), Denominator: valid}, Complete: true},
			},
		},
	}}

	for _, tc := range []struct {
		name, fontSize string
		width          int
		wantCompact    bool
	}{
		{"narrow-default-font", core.FontSizeDefault, 800, true},
		{"compact-largest-font", core.FontSizeLarger, 960, true},
		{"wide-largest-font", core.FontSizeLarger, 1120, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setActiveFontSize(tc.fontSize)
			s.expandedReportCards = map[string]bool{}
			tt := testUI(func(c *ui.Context) { c.SetTheme(studioTheme(c)); s.reportsTableView(c) }, tc.width, 1400)
			tt.Frame()
			if hasHeader := tt.HasText(l10n.TR("reports.list.col.model")); tc.wantCompact == hasHeader {
				t.Fatalf("compact=%v mismatch hasHeader=%v at width=%d font=%s", tc.wantCompact, hasHeader, tc.width, tc.fontSize)
			}
			requireTexts(t, tt,
				"lfm2.5-8b-a1b-q4_k_m.gguf", l10n.TRf("common.models_count", "count", 2),
				l10n.TRf("reports.list.run_count", "count", 2), l10n.TRf("reports.list.best_inline", "value", "105 / 120"),
				"158.87", "21.63 GiB", "llama.cpp",
			)
			expandLabel := l10n.TRf("reports.list.expand_runs", "count", 2)
			expandRect := requireFind(t, tt, expandLabel)
			openRect := requireFind(t, tt, l10n.Tf(l10n.LanguageZhHans, "reports.list.open_aria", "id", "rep-multi-compact"))
			if math.Abs(float64(expandRect.W-expandRect.H)) > 0.5 || math.Abs(float64(expandRect.W-openRect.W)) > 0.5 || math.Abs(float64(expandRect.Y-openRect.Y)) > 0.5 || expandRect.X+expandRect.W > openRect.X {
				t.Fatalf("misaligned inline expand=%+v open=%+v", expandRect, openRect)
			}
			click(t, tt, expandLabel)
			tt.Frame()
			settleMotion(tt)
			requireTexts(t, tt, "Qwen3-8B-Q4_K_M.gguf", "GPU · CUDA", "16K", "90 / 120", "88.50", "5.20 GiB")
			requireNoTexts(t, tt, "GPU · CUDA · 16K")
		})
	}
}

func TestShortReportBundleLabelAndJoinNonEmptyParts(t *testing.T) {
	if got := shortReportBundleLabel("zh-core-v2 · 2.0.0-draft"); got != "zh-core-v2" {
		t.Fatalf("shortReportBundleLabel = %q, want zh-core-v2", got)
	}
	if got := shortReportBundleLabel("zh-core"); got != "zh-core" {
		t.Fatalf("shortReportBundleLabel = %q, want zh-core", got)
	}
	if got := joinNonEmptyParts("GPU · Metal", "", "  "); got != "GPU · Metal" {
		t.Fatalf("joinNonEmptyParts = %q, want GPU · Metal", got)
	}
	if got := joinNonEmptyParts("GPU · CUDA", "8K"); got != "GPU · CUDA · 8K" {
		t.Fatalf("joinNonEmptyParts = %q, want GPU · CUDA · 8K", got)
	}
}

func TestBatchReportRunLabelsOverviewAndNavigation(t *testing.T) {
	runs := []core.ReportRun{
		makeBatchReportRun("20261201T142215Z-d2376f7c979a45a08aefbf7c06f28174", "gpt-oss-20b-mxfp4-q8", "mlx-lm", 8192, ptr(int64(1)), ptr(61.49)),
		makeBatchReportRun("20261201T143040Z-1efcc426d6ed44958aa101cc76faee3e", "gpt-oss-20b-mxfp4-q8", "vllm", 8192, ptr(int64(102)), ptr(69.00)),
		makeBatchReportRun("20261201T110312Z-a84e40e29aa24d4da2b3ab571385cf2d", "qwen3.8-27b-4bit", "mlx-lm", 32768, ptr(int64(105)), nil),
	}
	facets := analyzeReportBatch(runs)
	if !facets.multiModel || !facets.multiEngine || !facets.multiContext || facets.multiBundle {
		t.Fatalf("unexpected facets: %+v", facets)
	}
	lbl0, lbl1 := reportRunLabelFor(nil, 0, runs[0], facets), reportRunLabelFor(nil, 1, runs[1], facets)
	if !strings.Contains(lbl0, "gpt-oss-20b-mxfp4-q8") || !strings.Contains(lbl0, "mlx-lm") || !strings.Contains(lbl0, "0.8%") || strings.Contains(lbl0, "d2376f7c979a45a08aefbf7c06f28174") {
		t.Fatalf("unreadable run 0 label: %q", lbl0)
	}
	if !strings.Contains(lbl1, "gpt-oss-20b-mxfp4-q8") || !strings.Contains(lbl1, "vLLM") || !strings.Contains(lbl1, "85.0%") {
		t.Fatalf("unreadable run 1 label: %q", lbl1)
	}
	if got := orderedBatchRunIndices(runs, batchOverviewSortQuality, false); got[0] != 2 || got[1] != 1 || got[2] != 0 {
		t.Fatalf("unexpected quality order: %v", got)
	}
	if got := orderedBatchRunIndices(runs, batchOverviewSortSpeed, false); got[0] != 1 || got[1] != 0 || got[2] != 2 {
		t.Fatalf("missing speed must sort last without zero-fill: %v", got)
	}

	s := testState()
	s.selected = "reports"
	s.openedReport = &reportViewState{
		reference: "grand-master-zh-core-1796134535",
		index:     &core.ReportIndex{SchemaVersion: 3, Kind: inferyard.StudioReportKind, Runs: runs},
	}
	tt := testUI(func(c *ui.Context) { ui.Column(c).Children(func() { s.reportView(c) }) }, 1120, 1800)
	requireTexts(t, tt, "批次运行总览", "qwen3.8-27b-4bit", "mlx-lm · GPU · Metal", "上下文长度")
	requireNoTexts(t, tt, "local_openai_v1")
	click(t, tt, "下一次运行")
	tt.Frame()
	if s.openedReport.run != 1 {
		t.Fatalf("next run switch failed: run=%d", s.openedReport.run)
	}
	requireTexts(t, tt, "vLLM · GPU · Metal", "85.0%")
}

func TestLegacyStudioReportBackfillsEngineFamilyAndContextFromInputs(t *testing.T) {
	noCLI := filepath.Join(t.TempDir(), "no-cli")
	svc, root := newTestService(t, core.UserSettings{InferyardPath: &noCLI}, func(context.Context, string, ...string) (inferyard.Execution, error) {
		panic("must not invoke CLI when reading report")
	})
	runDir := filepath.Join(root, "results", "run-1")
	inputsRaw, _ := json.Marshal(map[string]any{
		"documents": map[string]any{"config": map[string]any{"payload": map[string]any{
			"engine":     map[string]any{"family": "vllm", "adapter": "local_openai_v1"},
			"model":      map[string]any{"display_name": "gpt-oss-20b"},
			"conditions": map[string]any{"context_size": 16384},
		}}},
	})
	writeTestFile(t, filepath.Join(runDir, "inputs.json"), inputsRaw)

	var fixture map[string]any
	if err := json.Unmarshal(reportFixture(t), &fixture); err != nil {
		t.Fatal(err)
	}
	run0 := fixture["runs"].([]any)[0].(map[string]any)
	run0["source"] = map[string]any{"run_id": "run-1", "path": runDir}
	run0["profile"].(map[string]any)["engine"] = map[string]any{"binary_path": nil, "adapter": "local_openai_v1", "backend": "metal"}
	studioRaw, _ := json.Marshal(fixture)
	writeTestFile(t, filepath.Join(root, "reports", "batch-1", "studio.json"), studioRaw)

	idx, apiErr := svc.ReportIndex("batch-1")
	if apiErr != nil {
		t.Fatal(apiErr)
	}
	if got := core.ReportEngineDisplay(idx.Runs[0].Profile.Engine); got != "vLLM" {
		t.Fatalf("expected backfilled engine vLLM, got %q (%+v)", got, idx.Runs[0].Profile.Engine)
	}
	if idx.Runs[0].ContextSize == nil || *idx.Runs[0].ContextSize != 16384 {
		t.Fatalf("expected backfilled context_size 16384, got %v", idx.Runs[0].ContextSize)
	}
}

func TestBatchSortingStrictSpeedMetricAndIncompleteQuality(t *testing.T) {
	r0 := makeBatchReportRun("run-0", "m0", "llama-cpp", 8192, ptr(int64(90)), nil)
	r0.Dashboard.Throughput.DecodeTokensPerSecond = ptr(99.0)
	r1 := makeBatchReportRun("run-1", "m1", "mlx-lm", 8192, ptr(int64(90)), ptr(25.0))
	facets := analyzeReportBatch([]core.ReportRun{r0, r1})
	if facets.allDecodeSpeed || reportRunSpeedValue(r0, facets.allDecodeSpeed) != nil {
		t.Fatal("cross-metric decode fallback occurred")
	}
	if bySpeed := orderedBatchRunIndices([]core.ReportRun{r0, r1}, batchOverviewSortSpeed, facets.allDecodeSpeed); bySpeed[0] != 1 || bySpeed[1] != 0 {
		t.Fatalf("expected r1 before r0: %v", bySpeed)
	}

	partial := makeBatchReportRun("run-partial", "m-partial", "llama-cpp", 8192, ptr(int64(1)), ptr(30.0))
	partial.Dashboard.Quality = core.ReportQuality{
		StudioCounts: core.ReportCounts{Numerator: ptr(int64(1)), Denominator: ptr(int64(1)), Excluded: ptr(int64(0))},
		Reason:       ptr("run_cancelled"),
	}
	complete := makeBatchReportRun("run-complete", "m-complete", "llama-cpp", 8192, ptr(int64(108)), ptr(30.0))
	if _, ok := reportRunQualityRatio(partial); ok {
		t.Fatal("incomplete run must not report a sortable pass-rate ratio")
	}
	if byQuality := orderedBatchRunIndices([]core.ReportRun{partial, complete}, batchOverviewSortQuality, false); byQuality[0] != 1 || byQuality[1] != 0 {
		t.Fatalf("expected completed run before incomplete partial run: %v", byQuality)
	}
}

func TestReportCardSixRunsCollapsesAtFiveAndExpandsSixthRun(t *testing.T) {
	s := testState()
	s.selected = "reports"
	rep := core.ReportSummary{ReportId: "six-run-batch", Path: "/ws/reports/six-run-batch"}
	for i := range 6 {
		model := "model-" + string(rune('a'+i))
		rep.RunIds = append(rep.RunIds, model)
		rep.RunSummaries = append(rep.RunSummaries, core.ReportListRun{
			RunID: model, Model: model, Engine: "mlx-lm", Backend: "metal",
			Quality: core.ReportQuality{StudioCounts: core.ReportCounts{Numerator: ptr(int64(10 + i)), Denominator: ptr(int64(15))}, Complete: true},
		})
	}
	s.reports = []core.ReportSummary{rep}
	tt := testUI(func(c *ui.Context) { s.reportsTableView(c) }, 1120, 1400)
	tt.Frame()
	requireTexts(t, tt, "展开 6 次运行")
	requireNoTexts(t, tt, "model-f")
	click(t, tt, "展开 6 次运行")
	tt.Frame()
	settleMotion(tt)
	requireTexts(t, tt, "model-e", "model-f", "15 / 15")
}

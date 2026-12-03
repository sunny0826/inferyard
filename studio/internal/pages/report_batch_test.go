package pages

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
)

func makeBatchReportRun(id, model, family string, ctx int64, passed *int64, tps *float64) core.ReportRun {
	parsed, err := inferyard.ParseStudioReport([]byte(`{
		"schema_version": 3,
		"kind": "studio-report.v1",
		"runs": [{
			"source": {"run_id": "base", "path": "/private/fixture/base"},
			"model": "m",
			"threads": null,
			"diagnostic": false,
			"facets": {"bundle_label": "zh-core-v2 · 2.0.0-draft.1"},
			"profile": {
				"title": "m",
				"engine": {"binary_path": null, "adapter": "local_openai_v1", "backend": "metal"},
				"machine": {"cpu": "Apple M5 Pro", "logical_cpus": 15, "memory_total_bytes": 68719476736}
			},
			"summary": {"completion_rate": {"numerator": 1, "denominator": 1, "excluded": 0}, "stop_reason": "completed"},
			"dashboard": {
				"quality": {"numerator": 1, "denominator": 1, "excluded": 0, "complete": true, "reason": null},
				"categories": [{"id": "qa", "label": "知识问答", "rate": {"numerator": 1, "denominator": 1, "excluded": 0}}],
				"latency": {"sample_count": 1, "excluded": 0, "min": 190, "p50": 190, "p95": null, "max": 190},
				"sampled_peak_rss_bytes": 5575409664,
				"sampled_peak_rss_reason": null,
				"sampled_minimum_available_bytes": 42949672960,
				"minimum_available_reason": null,
				"throughput": {
					"requests_per_second": 3.1,
					"requests_per_second_reason": null,
					"output_tokens_per_second": 29.95,
					"output_tokens_per_second_reason": null,
					"goodput_per_second": null,
					"goodput_per_second_reason": "thresholds_not_preregistered"
				}
			},
			"requests": [{"case_id": "c1", "category_label": "知识问答", "state": "completed", "quality": "pass", "latency_ms": 190}]
		}]
	}`))
	if err != nil {
		panic(err)
	}
	r := parsed.Runs[0]
	r.Source.RunID = id
	r.Model = model
	r.Profile.Title = ptr(model)
	if family != "" {
		r.Profile.Engine.Family = ptr(family)
	}
	if ctx > 0 {
		r.ContextSize = ptr(ctx)
	}
	if passed != nil {
		r.Dashboard.Quality = core.ReportQuality{
			StudioCounts: core.ReportCounts{Numerator: passed, Denominator: ptr(int64(120)), Excluded: ptr(int64(0))},
			Complete:     true,
		}
		r.Dashboard.Categories = []core.ReportCategory{{ID: "qa", Label: "知识问答", Rate: r.Dashboard.Quality.StudioCounts}}
	} else {
		r.Dashboard.Quality = core.ReportQuality{
			StudioCounts: core.ReportCounts{Numerator: ptr(int64(0)), Denominator: ptr(int64(0)), Excluded: ptr(int64(0))},
			Complete:     false,
			Reason:       ptr("quality_incomplete_or_not_applicable"),
		}
		r.Dashboard.Categories = nil
	}
	if tps != nil {
		r.Dashboard.Throughput.OutputTokensPerSecond = tps
		r.Dashboard.Throughput.OutputTokensPerSecondReason = nil
	} else {
		r.Dashboard.Throughput.OutputTokensPerSecond = nil
		r.Dashboard.Throughput.OutputTokensPerSecondReason = ptr("observation_missing")
	}
	return r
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
	lbl0 := reportRunLabelFor(nil, 0, runs[0], facets)
	lbl1 := reportRunLabelFor(nil, 1, runs[1], facets)
	if !strings.Contains(lbl0, "gpt-oss-20b-mxfp4-q8") || !strings.Contains(lbl0, "mlx-lm") || !strings.Contains(lbl0, "0.8%") {
		t.Fatalf("unreadable run 0 label: %q", lbl0)
	}
	if !strings.Contains(lbl1, "gpt-oss-20b-mxfp4-q8") || !strings.Contains(lbl1, "vLLM") || !strings.Contains(lbl1, "85.0%") {
		t.Fatalf("unreadable run 1 label: %q", lbl1)
	}
	if strings.Contains(lbl0, "d2376f7c979a45a08aefbf7c06f28174") {
		t.Fatalf("run label leaked raw UUID: %q", lbl0)
	}

	byQuality := orderedBatchRunIndices(runs, batchOverviewSortQuality, false)
	if byQuality[0] != 2 || byQuality[1] != 1 || byQuality[2] != 0 {
		t.Fatalf("unexpected quality order: %v", byQuality)
	}
	bySpeed := orderedBatchRunIndices(runs, batchOverviewSortSpeed, false)
	if bySpeed[0] != 1 || bySpeed[1] != 0 || bySpeed[2] != 2 {
		t.Fatalf("missing speed must sort last without zero-fill: %v", bySpeed)
	}

	s := testState()
	s.selected = "reports"
	s.openedReport = &reportViewState{
		reference: "grand-master-zh-core-1796134535",
		index:     &core.ReportIndex{SchemaVersion: 3, Kind: inferyard.StudioReportKind, Runs: runs},
	}
	tt := ui.NewTester(func(c *ui.Context) { ui.Column(c).Children(func() { s.reportView(c) }) }, 1120, 1800)
	for _, want := range []string{"批次运行总览", "qwen3.8-27b-4bit", "mlx-lm · GPU · Metal", "上下文长度"} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q in batch report view: %v", want, tt.Texts())
		}
	}
	if tt.HasText("local_openai_v1") {
		t.Fatalf("raw adapter name leaked into UI: %v", tt.Texts())
	}
	click(t, tt, "下一次运行")
	tt.Frame()
	if s.openedReport.run != 1 || !tt.HasText("vLLM · GPU · Metal") || !tt.HasText("85.0%") {
		t.Fatalf("next run switch failed: run=%d texts=%v", s.openedReport.run, tt.Texts())
	}
}

func TestLegacyStudioReportBackfillsEngineFamilyAndContextFromInputs(t *testing.T) {
	root := t.TempDir()
	runDir := filepath.Join(root, "results", "run-1")
	reportDir := filepath.Join(root, "reports", "batch-1")
	if err := os.MkdirAll(runDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(reportDir, 0o700); err != nil {
		t.Fatal(err)
	}
	inputs := map[string]any{
		"documents": map[string]any{
			"config": map[string]any{
				"payload": map[string]any{
					"engine":     map[string]any{"family": "vllm", "adapter": "local_openai_v1"},
					"model":      map[string]any{"display_name": "gpt-oss-20b"},
					"conditions": map[string]any{"context_size": 16384},
				},
			},
		},
	}
	inputsRaw, _ := json.Marshal(inputs)
	if err := os.WriteFile(filepath.Join(runDir, "inputs.json"), inputsRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	var fixture map[string]any
	if err := json.Unmarshal(reportFixture(t), &fixture); err != nil {
		t.Fatal(err)
	}
	run0 := fixture["runs"].([]any)[0].(map[string]any)
	run0["source"] = map[string]any{"run_id": "run-1", "path": runDir}
	run0["profile"].(map[string]any)["engine"] = map[string]any{
		"binary_path": nil, "adapter": "local_openai_v1", "backend": "metal",
	}
	studioRaw, _ := json.Marshal(fixture)
	if err := os.WriteFile(filepath.Join(reportDir, "studio.json"), studioRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	settingsPath := filepath.Join(root, "settings.json")
	noCLI := filepath.Join(root, "no-cli")
	settingsRaw, _ := json.Marshal(core.UserSettings{WorkspaceRoot: &root, InferyardPath: &noCLI})
	if err := os.WriteFile(settingsPath, settingsRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	svc, err := core.New(context.Background(), core.Options{
		SettingsPath: settingsPath,
		Execute: func(context.Context, string, ...string) (inferyard.Execution, error) {
			panic("must not invoke CLI when reading report")
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Shutdown(context.Background())

	idx, apiErr := svc.ReportIndex("batch-1")
	if apiErr != nil {
		t.Fatal(apiErr)
	}
	gotEng := core.ReportEngineDisplay(idx.Runs[0].Profile.Engine)
	if gotEng != "vLLM" {
		t.Fatalf("expected backfilled engine vLLM, got %q (%+v)", gotEng, idx.Runs[0].Profile.Engine)
	}
	if idx.Runs[0].ContextSize == nil || *idx.Runs[0].ContextSize != 16384 {
		t.Fatalf("expected backfilled context_size 16384, got %v", idx.Runs[0].ContextSize)
	}
}

func TestBatchSortingStrictSpeedMetricAndIncompleteQuality(t *testing.T) {
	// Run 0: OutputTokensPerSecond missing (nil), DecodeTokensPerSecond present (99.0).
	// When batch uses Output Throughput (allDecodeSpeed == false), Run 0 must stay nil ("—")
	// and sort AFTER Run 1 (OutputTokensPerSecond = 25.0), never mixing decode tok/s into output tok/s.
	r0 := makeBatchReportRun("run-0", "m0", "llama-cpp", 8192, ptr(int64(90)), nil)
	r0.Dashboard.Throughput.DecodeTokensPerSecond = ptr(99.0)
	r1 := makeBatchReportRun("run-1", "m1", "mlx-lm", 8192, ptr(int64(90)), ptr(25.0))

	facets := analyzeReportBatch([]core.ReportRun{r0, r1})
	if facets.allDecodeSpeed {
		t.Fatal("allDecodeSpeed must be false when r1 lacks DecodeTokensPerSecond")
	}
	if got := reportRunSpeedValue(r0, facets.allDecodeSpeed); got != nil {
		t.Fatalf("expected nil output throughput for r0 without cross-metric decode fallback, got %v", *got)
	}
	bySpeed := orderedBatchRunIndices([]core.ReportRun{r0, r1}, batchOverviewSortSpeed, facets.allDecodeSpeed)
	if bySpeed[0] != 1 || bySpeed[1] != 0 {
		t.Fatalf("expected r1 (valid output tok/s) before r0 (missing output tok/s): %v", bySpeed)
	}

	// Incomplete partial run (1/1, Complete=false) must NOT rank as 100% ahead of completed 108/120 (90.0%).
	partial := makeBatchReportRun("run-partial", "m-partial", "llama-cpp", 8192, ptr(int64(1)), ptr(30.0))
	partial.Dashboard.Quality = core.ReportQuality{
		StudioCounts: core.ReportCounts{Numerator: ptr(int64(1)), Denominator: ptr(int64(1)), Excluded: ptr(int64(0))},
		Complete:     false,
		Reason:       ptr("run_cancelled"),
	}
	complete := makeBatchReportRun("run-complete", "m-complete", "llama-cpp", 8192, ptr(int64(108)), ptr(30.0))
	if _, ok := reportRunQualityRatio(partial); ok {
		t.Fatal("incomplete run must not report a sortable pass-rate ratio")
	}
	byQuality := orderedBatchRunIndices([]core.ReportRun{partial, complete}, batchOverviewSortQuality, false)
	if byQuality[0] != 1 || byQuality[1] != 0 {
		t.Fatalf("expected completed 108/120 run before incomplete 1/1 partial run: %v", byQuality)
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
			RunID:   model,
			Model:   model,
			Engine:  "mlx-lm",
			Backend: "metal",
			Quality: core.ReportQuality{
				StudioCounts: core.ReportCounts{Numerator: ptr(int64(10 + i)), Denominator: ptr(int64(15))},
				Complete:     true,
			},
		})
	}
	s.reports = []core.ReportSummary{rep}
	tt := ui.NewTester(func(c *ui.Context) { s.reportsTableView(c) }, 1120, 1400)
	tt.Frame()
	if !tt.HasText("展开 6 次运行") || tt.HasText("model-f") {
		t.Fatalf("expected 6-run row to start collapsed with toggle: %v", tt.Texts())
	}
	click(t, tt, "展开 6 次运行")
	tt.Frame()
	settleMotion(tt)
	if !tt.HasText("model-e") || !tt.HasText("model-f") || !tt.HasText("15 / 15") {
		t.Fatalf("expected expanding 6-run row to reveal all runs including 6th: %v", tt.Texts())
	}
}

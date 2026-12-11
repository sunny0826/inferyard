package pages

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
)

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

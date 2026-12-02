package pages

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func TestReportsPageBatchActionsFilteringAndDetailNavigation(t *testing.T) {
	s := sweepLauncherState()
	rec := sweepResultFixture()
	rec.Items[0].RunID = "run-sweep-0"
	rec.Items[0].RunPath = "/ws/results/run-sweep-0"
	rec.Items[0].ReportPath = "/ws/reports/rep-sweep-0"
	tps := 48.5
	decode := 56.2
	peak := float64(5 << 30)
	passed, valid := int64(110), int64(120)
	qComplete := true
	rec.Items[0].Metrics = &core.ReportCompareMetrics{
		Passed:                &passed,
		Valid:                 &valid,
		QualityComplete:       &qComplete,
		DecodeTokensPerSecond: &decode,
		OutputTokensPerSecond: &tps,
		PeakMemoryBytes:       &peak,
	}
	recSummary := core.RecommendSweep(rec.Items, rec.SpeedFloorTPS)
	rec.Recommendation = &recSummary

	remoteRec := rec
	remoteRec.ID = "remotesweep001"
	remoteRec.NodeID = "node-win"
	remoteRec.Items = []core.SweepItem{rec.Items[0]}
	remoteRec.Items[0].RunID = "win-run-0"
	remoteRec.Items[0].RunPath = `D:\inferyard\results\win-run-0`
	remoteRec.Items[0].ReportPath = "remote://node-win/rep-win-0"

	s.sweeps = []core.SweepRecord{rec, remoteRec}
	s.nodes.snapshots = []core.NodeSnapshot{
		{Record: core.NodeRecord{NodeID: core.LocalNodeID, DisplayName: "local"}, Online: true},
		{Record: core.NodeRecord{NodeID: "node-win", DisplayName: "Win-RTX4090"}, Online: true},
	}
	s.nodes.activeID = core.LocalNodeID

	localRunPath := rec.Items[0].RunPath
	localSweepReport := core.UnifiedReportSummary{
		ReportSummary: core.ReportSummary{
			ReportId: "rep-sweep-0",
			Path:     rec.Items[0].ReportPath,
			RunIds:   []string{"run-sweep-0"},
			RunPaths: []*string{&localRunPath},
			RunSummaries: []core.ReportListRun{{
				RunID:        "run-sweep-0",
				Model:        "Qwen3-8B-Q4_K_M.gguf",
				Engine:       "llama-server",
				BundleLabel:  core.SweepBundle,
				Backend:      "metal",
				Quality:      core.ReportQuality{StudioCounts: core.ReportCounts{Numerator: &passed, Denominator: &valid}, Complete: true},
				DecodeTPS:    &decode,
				OutputTPS:    &tps,
				PeakRSSBytes: &peak,
			}},
		},
		ReportRef: "rep-sweep-0",
		NodeID:    core.LocalNodeID,
		NodeName:  core.LocalNodeID,
	}
	remoteSweepReport := core.UnifiedReportSummary{
		ReportSummary: core.ReportSummary{
			ReportId: "rep-win-0",
			Path:     "/cache/remote_reports/node-win/rep-win-0",
			RunIds:   []string{"win-run-0"},
			RunSummaries: []core.ReportListRun{{
				RunID:       "win-run-0",
				Model:       "Qwen3-8B-Q4_K_M.gguf",
				Engine:      "llama-server",
				BundleLabel: core.SweepBundle,
				Backend:     "cuda",
				Quality:     core.ReportQuality{StudioCounts: core.ReportCounts{Numerator: &passed, Denominator: &valid}, Complete: true},
			}},
		},
		ReportRef:      "remote://node-win/rep-win-0",
		NodeID:         "node-win",
		NodeName:       "Win-RTX4090",
		IsRemote:       true,
		RemoteReportID: "rep-win-0",
		SourceOnline:   true,
		RemoteRunPaths: []string{`D:\inferyard\results\win-run-0`},
	}
	standaloneReport := core.UnifiedReportSummary{
		ReportSummary: core.ReportSummary{
			ReportId: "rep-plain-1",
			Path:     "/ws/reports/rep-plain-1",
			RunIds:   []string{"run-plain-1"},
			RunSummaries: []core.ReportListRun{{
				RunID:       "run-plain-1",
				Model:       "Plain-Model.gguf",
				BundleLabel: "zh-core",
				Backend:     "metal",
				Quality:     core.ReportQuality{StudioCounts: core.ReportCounts{Numerator: ptr(int64(8)), Denominator: ptr(int64(10))}, Complete: true},
			}},
		},
		ReportRef: "rep-plain-1",
		NodeID:    core.LocalNodeID,
		NodeName:  core.LocalNodeID,
	}

	s.nodes.reportsLoaded = true
	s.nodes.unifiedReports = []core.UnifiedReportSummary{localSweepReport, remoteSweepReport, standaloneReport}
	s.reports = []core.ReportSummary{localSweepReport.ReportSummary, standaloneReport.ReportSummary}
	s.selected = "reports"

	// Cross-node unified report lookup matches both local and remote batches even when local node is active.
	if got := s.findSweepIDForUnifiedReport(localSweepReport); got != rec.ID {
		t.Fatalf("localSweepReport matched %q, want %q", got, rec.ID)
	}
	if got := s.findSweepIDForUnifiedReport(remoteSweepReport); got != remoteRec.ID {
		t.Fatalf("remoteSweepReport matched %q, want %q", got, remoteRec.ID)
	}
	if got := s.findSweepIDForUnifiedReport(standaloneReport); got != "" {
		t.Fatalf("standaloneReport unexpectedly matched %q", got)
	}

	var backLabel string
	var backFn func()
	tt := ui.NewTester(func(c *ui.Context) {
		hdr := s.activePageHeader(c)
		if hdr.actions != nil {
			hdr.actions()
		}
		backLabel, backFn = s.activeBackAction(c)
		switch s.selected {
		case "benchmarks":
			s.benchmarksView(c)
		default:
			s.reportsView(c)
		}
	}, 1280, 1400)
	tt.Frame()

	// Report cards show engine + decode speed + memory, and batch-attributed cards expose direct batch buttons.
	if !tt.HasText("56.20 tok/s") || !tt.HasText("5.00 GiB") || !tt.HasText("llama-server") {
		t.Fatalf("missing enriched report summary metrics: %v", tt.Texts())
	}
	openBatchLabel := l10n.Tf(l10n.LanguageZhHans, "reports.list.open_batch_aria", "id", "rep-sweep-0")
	click(t, tt, openBatchLabel)
	tt.Frame()
	if s.selected != "benchmarks" || s.openedSweepID() != rec.ID {
		t.Fatalf("card batch button did not open sweep: page=%q sweep=%q", s.selected, s.openedSweepID())
	}
	if backFn == nil || backLabel != l10n.TR("reports.detail.back") {
		t.Fatalf("unexpected back action after opening batch from reports list: label=%q fn=%v", backLabel, backFn != nil)
	}
	backFn()
	tt.Frame()
	if s.selected != "reports" || s.reportsTab != reportsTabList || s.openedSweepID() != "" {
		t.Fatalf("back from batch did not restore reports list: page=%q tab=%d sweep=%q", s.selected, s.reportsTab, s.openedSweepID())
	}

	// Filtering by source ("sweep" vs "standalone") isolates batch vs standalone reports cleanly.
	s.reportsUI.sourceFilter = "sweep"
	tt.Frame()
	if tt.HasText("Plain-Model.gguf") || !tt.HasText("Win-RTX4090") {
		t.Fatalf("sweep filter did not isolate batch reports: %v", tt.Texts())
	}
	s.reportsUI.sourceFilter = "standalone"
	tt.Frame()
	if !tt.HasText("Plain-Model.gguf") || tt.HasText("Win-RTX4090") {
		t.Fatalf("standalone filter did not isolate standalone reports: %v", tt.Texts())
	}
	s.reportsUI.sourceFilter = ""

	// Header action on Reports list switches to the Best Config batches tab, where batch cards open and return cleanly.
	click(t, tt, l10n.TR("reports.action.view_batches"))
	tt.Frame()
	if s.reportsTab != reportsTabSweeps {
		t.Fatalf("view_batches header button did not switch to sweeps tab: %d", s.reportsTab)
	}
	if !tt.HasText(l10n.TR("sweep.recommend.title")) || !tt.HasText("Win-RTX4090") {
		t.Fatalf("sweeps tab missing recommendation strip or remote batch: %v", tt.Texts())
	}
	openSweepTabBtn := l10n.Tf(l10n.LanguageZhHans, "reports.sweeps.open_aria", "id", sweepShortID(remoteRec.ID))
	click(t, tt, openSweepTabBtn)
	tt.Frame()
	if s.openedSweepID() != remoteRec.ID {
		t.Fatalf("sweeps tab open button did not open remote sweep: %q", s.openedSweepID())
	}
	if backFn == nil || backLabel != l10n.TR("reports.sweeps.back") {
		t.Fatalf("unexpected back label from sweeps tab: %q", backLabel)
	}
	backFn()
	tt.Frame()
	if s.selected != "reports" || s.reportsTab != reportsTabSweeps {
		t.Fatalf("back did not return to sweeps tab: page=%q tab=%d", s.selected, s.reportsTab)
	}

	// Report Detail view: header button opens associated batch and Back returns directly to the opened report;
	// Throughput shows Decode Speed; Per-Case Results filter maps selection back to origIndex.
	var parsed core.ReportIndex
	s.reportsTab = reportsTabList
	rawIdx, err := coreReportFromFixture(t)
	if err != nil {
		t.Fatal(err)
	}
	parsed = rawIdx
	parsed.Runs[0].Source.RunID = "run-sweep-0"
	parsed.Runs[0].Source.Path = localRunPath
	parsed.Runs[0].Dashboard.Throughput.DecodeTokensPerSecond = &decode
	s.openedReport = &reportViewState{reference: "rep-sweep-0", index: &parsed}
	tt.Frame()

	if !tt.HasText(l10n.TR("reports.throughput.decode_tokens_per_sec")) || !tt.HasText("56.20") {
		t.Fatalf("report detail missing decode speed row: %v", tt.Texts())
	}
	s.openedReport.requestsFilter = "fail"
	tt.Frame()
	if !tt.HasText("failed-answer") || tt.HasText("timed-case") {
		t.Fatalf("per-case fail filter did not isolate failed case: %v", tt.Texts())
	}

	click(t, tt, l10n.TR("sweep.history.open_batch"))
	tt.Frame()
	if s.openedSweepID() != rec.ID {
		t.Fatalf("report detail header button did not open batch: %q", s.openedSweepID())
	}
	if backFn == nil || backLabel != l10n.TR("reports.detail.back_to_report") {
		t.Fatalf("unexpected back label when opened from report detail: %q", backLabel)
	}
	backFn()
	tt.Frame()
	if s.selected != "reports" || s.openedReport == nil || s.openedReport.reference != "rep-sweep-0" {
		t.Fatalf("back from sweep did not return to report detail: page=%q opened=%v", s.selected, s.openedReport)
	}
}

func coreReportFromFixture(t *testing.T) (core.ReportIndex, error) {
	t.Helper()
	svc, _ := reportFixtureService(t)
	idx, apiErr := svc.ReportIndex("summary-1")
	if apiErr != nil {
		t.Fatalf("ReportIndex failed: %v", apiErr)
	}
	return *idx, nil
}

func TestReportsCardsAndHeaderGeometryAcrossAllFontSizes(t *testing.T) {
	prevFontSize := activeFontSize()
	t.Cleanup(func() { setActiveFontSize(prevFontSize) })

	rawIdx, err := coreReportFromFixture(t)
	if err != nil {
		t.Fatal(err)
	}

	for _, spec := range studioFontSizeSpecs {
		setActiveFontSize(spec.id)
		for _, width := range []int{800, 1120} {
			s := sweepLauncherState()
			rec := sweepResultFixture()
			rec.Items[0].RunID = "run-geom-0"
			rec.Items[0].RunPath = "/ws/results/run-geom-0"
			rec.Items[0].ReportPath = "/ws/reports/rep-geom-0"
			s.sweeps = []core.SweepRecord{rec}

			runPath := rec.Items[0].RunPath
			passed, valid := int64(115), int64(120)
			longModel := "Qwen3-235B-A22B-Instruct-2507-UD-Q4_K_XL-VeryLongName.gguf"
			s.reports = []core.ReportSummary{{
				ReportId: "rep-geom-0",
				Path:     rec.Items[0].ReportPath,
				RunIds:   []string{"run-geom-0"},
				RunPaths: []*string{&runPath},
				RunSummaries: []core.ReportListRun{{
					RunID:       "run-geom-0",
					Model:       longModel,
					Title:       &longModel,
					Engine:      "llama-server",
					BundleLabel: core.SweepBundle,
					Backend:     "metal",
					Quality:     core.ReportQuality{StudioCounts: core.ReportCounts{Numerator: &passed, Denominator: &valid}, Complete: true},
				}},
			}}
			s.selected = "reports"

			var headerHeight float32
			tt := renderContentWithHeader(s, width, 900, &headerHeight)

			batchBtnLabel := l10n.Tf(l10n.LanguageZhHans, "reports.list.open_batch_aria", "id", "rep-geom-0")
			openBtnLabel := l10n.Tf(l10n.LanguageZhHans, "reports.list.open_aria", "id", "rep-geom-0")
			batchRect, ok := tt.Find(batchBtnLabel)
			if !ok {
				t.Fatalf("font=%s width=%d: card batch button not found", spec.id, width)
			}
			openRect, ok := tt.Find(openBtnLabel)
			if !ok {
				t.Fatalf("font=%s width=%d: card open button not found", spec.id, width)
			}
			if batchRect.W != batchRect.H || batchRect.W != openRect.W || batchRect.Y != openRect.Y {
				t.Fatalf("font=%s width=%d: misaligned card buttons batch=%+v open=%+v", spec.id, width, batchRect, openRect)
			}
			if batchRect.X+batchRect.W > openRect.X {
				t.Fatalf("font=%s width=%d: batch button %+v overlaps open button %+v", spec.id, width, batchRect, openRect)
			}

			// Verify Report Detail header button alignment and non-overlap against long model title.
			idxCopy := rawIdx
			idxCopy.Runs[0].Source.RunID = "run-geom-0"
			idxCopy.Runs[0].Source.Path = runPath
			idxCopy.Runs[0].Model = longModel
			idxCopy.Runs[0].Profile.Title = &longModel
			s.openedReport = &reportViewState{reference: "rep-geom-0", index: &idxCopy}
			tt.Frame()

			hdrBatchRect, ok := tt.Find(l10n.TR("sweep.history.open_batch"))
			if !ok {
				t.Fatalf("font=%s width=%d: detail header batch button not found", spec.id, width)
			}
			titleRect, ok := tt.Find(longModel)
			if !ok {
				t.Fatalf("font=%s width=%d: detail header model title not found", spec.id, width)
			}
			if hdrBatchRect.Y < 0 || hdrBatchRect.Y+hdrBatchRect.H > headerHeight || hdrBatchRect.X+hdrBatchRect.W > float32(width) {
				t.Fatalf("font=%s width=%d: detail header batch button %+v clipped outside [0..%d, 0..%.1f]", spec.id, width, hdrBatchRect, width, headerHeight)
			}
			if hdrBatchRect.X < titleRect.X+titleRect.W {
				t.Fatalf("font=%s width=%d: detail header batch button %+v overlaps title %+v", spec.id, width, hdrBatchRect, titleRect)
			}
		}
	}
}

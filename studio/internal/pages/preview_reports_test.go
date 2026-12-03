//go:build ui_debug && !release

package pages

import (
	"context"
	"strings"
	"testing"
	"time"

	"inferyard/studio/internal/l10n"
)

func TestPreviewReportMultiRunWorkflowStaysInMemory(t *testing.T) {
	home := isolatePreviewHome(t)
	p := newPreviewSession(context.Background())
	tt := previewTester(p, 1200, 2200)

	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.report_compare_multi")))
	tt.Frame()

	s := p.state
	if s.openedReport == nil || s.openedReport.index == nil || len(s.openedReport.index.Runs) != 7 {
		t.Fatalf("expected 7 runs in compare-report scene, got %+v", s.openedReport)
	}
	for _, want := range []string{
		"批次运行总览",
		"7 次运行",
		"Preview-Model-Q4.gguf",
		"Qwen3.6-35B-A3B-8bit",
		"Qwen3.8-Flash-Next-Q2_0",
		"PolyStrata · 8K",
		"vLLM · 32K",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q in compare-report scene: %v", want, tt.Texts())
		}
	}
	if tt.HasText("local_openai_v1") || tt.HasText("9bc1426d6ed44958aa101cc76faee991") {
		t.Fatalf("raw adapter or UUID leaked into compare-report view: %v", tt.Texts())
	}

	// Open the Select Run dropdown, verify search input & readable option items, filter, and handle empty match.
	click(t, tt, "53.8% · 12.25 tok/s")
	tt.Frame()
	if !tt.HasText("69.00 tok/s · 13.84 GiB") || !tt.HasText("92.3% (12/13)") {
		t.Fatalf("dropdown popup did not render readable score/speed summary: %v", tt.Texts())
	}
	s.openedReport.runQuery = "nonexistent-model-xyz"
	tt.Frame()
	if !tt.HasText(l10n.TR("reports.detail.search_runs_empty")) {
		t.Fatalf("expected empty search state in run dropdown: %v", tt.Texts())
	}
	s.openedReport.runQuery = "polystrata"
	tt.Frame()
	if !tt.HasText("Qwen3.8-Flash-Next-Q2_0") {
		t.Fatalf("expected filtered PolyStrata option in run dropdown: %v", tt.Texts())
	}
	// Pick the filtered PolyStrata run (#7, index 6) directly from the dropdown item!
	click(t, tt, "9.90 tok/s · 38.54 GiB")
	tt.Frame()
	if s.openedReport.run != 6 || !tt.HasText("PolyStrata · GPU · Metal") {
		t.Fatalf("selecting dropdown option did not switch to run 6 (PolyStrata): run=%d texts=%v", s.openedReport.run, tt.Texts())
	}

	// Step runs via Previous / Next buttons.
	click(t, tt, l10n.TR("reports.detail.prev_run"))
	tt.Frame()
	if s.openedReport.run != 5 || !tt.HasText("vLLM · GPU · Metal") || !tt.HasText("32K") {
		t.Fatalf("prev_run did not switch to run 5 (vLLM 32K): run=%d texts=%v", s.openedReport.run, tt.Texts())
	}
	click(t, tt, l10n.TR("reports.detail.next_run"))
	tt.Frame()
	if s.openedReport.run != 6 {
		t.Fatalf("next_run did not return to run 6: run=%d", s.openedReport.run)
	}

	// Collapse and re-expand Batch Overview card.
	click(t, tt, l10n.TR("reports.batch.collapse"))
	tt.Frame()
	if !s.openedReport.overviewCollapsed || tt.HasText("GPT-OSS-20B-MXFP4-Q8") {
		t.Fatalf("expected batch overview collapsed: collapsed=%v", s.openedReport.overviewCollapsed)
	}
	click(t, tt, l10n.TR("reports.batch.expand"))
	tt.Frame()
	if s.openedReport.overviewCollapsed || !tt.HasText("GPT-OSS-20B-MXFP4-Q8") {
		t.Fatalf("expected batch overview re-expanded")
	}

	// Return to Reports List -> verify multi-model row, collapsed run toggle, and direct run-row navigation.
	click(t, tt, l10n.TR("reports.detail.back"))
	tt.Frame()
	if s.openedReport != nil {
		t.Fatal("expected back button to return to reports list")
	}
	expandToggle := l10n.TRf("reports.list.expand_runs", "count", 7)
	if !tt.HasText("Preview-Model-Q4.gguf 等 7 个模型") || !tt.HasText(expandToggle) {
		t.Fatalf("expected multi-model row with collapsed run toggle: %v", tt.Texts())
	}
	if tt.HasText("Qwen3.8-Flash-Next-Q2_0") {
		t.Fatal("7th run should be hidden before expanding report row")
	}
	click(t, tt, expandToggle)
	tt.Frame()
	settleMotion(tt)
	targetRowLabel := "Qwen3.6-35B-A3B-8bit · vLLM · 32K · 答案通过 12 / 13"
	if !tt.HasText("Qwen3.6-35B-A3B-8bit") || !tt.HasText(l10n.TR("reports.list.collapse_runs")) {
		t.Fatalf("expanding report row did not reveal runs: %v", tt.Texts())
	}
	click(t, tt, targetRowLabel)
	tt.Frame()
	if s.openedReport == nil || s.openedReport.run != 5 || !tt.HasText("32K") {
		t.Fatalf("clicking specific run row did not open run index 5: %+v", s.openedReport)
	}

	// Load completed benchmark scene (2 history runs) and create a new multi-run report from Run History drawer.
	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.task_completed")))
	p.state.selectPage("reports")
	tt.Frame()
	s = p.state
	click(t, tt, l10n.TR("reports.action.create_from_history"))
	tt.Frame()
	settleMotion(tt)
	if !s.reportDialogOpen {
		t.Fatal("expected create_from_history drawer open")
	}
	runs := s.historyRuns()
	if len(runs) < 2 {
		t.Fatalf("expected at least 2 history runs in task_completed fixture, got %d", len(runs))
	}
	for _, hr := range runs[:2] {
		s.reportChoices.Add(hr.Path)
	}
	tt.Frame()
	click(t, tt, l10n.TR("reports.dialog.create"))
	p.advance(5 * time.Second)
	tt.Frame()
	found := ""
	for _, rep := range s.reports {
		if strings.HasPrefix(rep.ReportId, "preview-report-") && len(rep.RunIds) == 2 {
			found = rep.ReportId
			break
		}
	}
	if found == "" {
		t.Fatalf("expected newly created 2-run preview report in list: %+v", s.reports)
	}
	s.openReport(found)
	tt.Frame()
	if s.openedReport == nil || len(s.openedReport.index.Runs) != 2 || !tt.HasText("批次运行总览") {
		t.Fatalf("newly created multi-run report did not render batch overview: %+v", s.openedReport)
	}
	// 2-run batch must also render the sort control and support quality/speed sorting.
	if !tt.HasText(l10n.TR("reports.batch.sort_default")) {
		t.Fatalf("expected sort control on 2-run batch overview: %v", tt.Texts())
	}
	click(t, tt, l10n.TR("reports.batch.sort_default"))
	tt.Frame()
	click(t, tt, l10n.TR("reports.batch.sort_speed"))
	tt.Frame()
	if s.openedReport.overviewSort != batchOverviewSortSpeed {
		t.Fatalf("expected 2-run batch overviewSort=speed, got %d", s.openedReport.overviewSort)
	}

	// Load Reports List & Best Config Batches scene -> click offline remote report into Detail,
	// then return, filter sweep reports, and open Best Config batch via UI button.
	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.reports_batches")))
	tt.Frame()
	s = p.state
	click(t, tt, "Lfm2-8B-A1B")
	tt.Frame()
	wantRemoteSource := "Win-RTX4090 · " + l10n.TR("nodes.reports.verified") + " · " + l10n.TR("nodes.remote.offline")
	if s.openedReport == nil || s.openedReport.failure != nil || !tt.HasText(l10n.TR("reports.detail.source.machine")) || !tt.HasText(wantRemoteSource) {
		t.Fatalf("clicking offline remote preview report did not open detail with provenance: opened=%+v texts=%v", s.openedReport, tt.Texts())
	}
	click(t, tt, l10n.TR("reports.detail.back"))
	tt.Frame()
	click(t, tt, l10n.TR("sweep.history.badge"))
	tt.Frame()
	if s.reportsUI.sourceFilter != "sweep" {
		t.Fatalf("expected sourceFilter=sweep after clicking Config Batch filter, got %q", s.reportsUI.sourceFilter)
	}
	click(t, tt, l10n.TR("reports.action.view_batches"))
	tt.Frame()
	if s.reportsTab != reportsTabSweeps || !tt.HasText(l10n.TR("sweep.recommend.title")) {
		t.Fatalf("expected Best Config Batches tab with recommendation strip: tab=%d texts=%v", s.reportsTab, tt.Texts())
	}
	click(t, tt, l10n.Tf(l10n.LanguageZhHans, "reports.sweeps.open_aria", "id", sweepShortID(s.sweeps[0].ID)))
	tt.Frame()
	if s.openedSweepID() != s.sweeps[0].ID {
		t.Fatalf("expected openedSweepID=%q after clicking batch open button, got %q", s.sweeps[0].ID, s.openedSweepID())
	}

	assertPreviewHomeClean(t, home)
}

func TestPreviewReportSpecialtyScenesInteractive(t *testing.T) {
	home := isolatePreviewHome(t)
	p := newPreviewSession(context.Background())
	tt := previewTester(p, 1200, 2200)

	// 1. Read failure & retry recovery scene.
	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.report_read_failed")))
	tt.Frame()
	if p.state.openedReport == nil || p.state.openedReport.failure == nil || !tt.HasText("模拟读取失败，可重新读取。") {
		t.Fatalf("expected read failure banner in report_read_failed scene: %v", tt.Texts())
	}
	click(t, tt, l10n.TR("reports.detail.retry_read"))
	tt.Frame()
	if p.state.openedReport.failure != nil || !tt.HasText("Preview-Model-Q4.gguf") {
		t.Fatalf("retry_read did not recover broken-report in preview: failure=%+v", p.state.openedReport.failure)
	}

	// 2. Long per-case table pagination scene (> 50 cases -> 2 pages).
	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.report_long_missing")))
	tt.Frame()
	if !tt.HasText("preview-case-000") || tt.HasText("preview-case-051") {
		t.Fatalf("expected page 1 of long report requests: %v", tt.Texts())
	}
	click(t, tt, l10n.TR("reports.tables.requests.next_page"))
	tt.Frame()
	if p.state.openedReport.requestsPage != 1 || !tt.HasText("preview-case-051") {
		t.Fatalf("next_page did not advance to page 2: page=%d texts=%v", p.state.openedReport.requestsPage, tt.Texts())
	}
	click(t, tt, l10n.TR("reports.tables.requests.prev_page"))
	tt.Frame()
	if p.state.openedReport.requestsPage != 0 {
		t.Fatalf("prev_page did not return to page 1: page=%d", p.state.openedReport.requestsPage)
	}

	// 3. Pelican animated SVG showcase scene -> expand SVG source fold interactively.
	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.report_svg_pelican")))
	tt.Frame()
	for _, want := range []string{l10n.TR("reports.svg.title"), l10n.TR("reports.svg.source_fold"), "svg-pelican-01"} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q in report_svg_pelican scene: %v", want, tt.Texts())
		}
	}
	if strings.Contains(strings.Join(tt.Texts(), "\n"), "<svg") {
		t.Fatal("SVG raw source should be collapsed before clicking source_fold")
	}
	click(t, tt, l10n.TR("reports.svg.source_fold"))
	tt.Frame()
	if !strings.Contains(strings.Join(tt.Texts(), "\n"), "<svg") {
		t.Fatalf("clicking source_fold did not reveal raw <svg source: %v", tt.Texts())
	}

	assertPreviewHomeClean(t, home)
}

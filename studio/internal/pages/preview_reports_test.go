//go:build ui_debug && !release

package pages

import (
	"strings"
	"testing"
	"time"

	"inferyard/studio/internal/l10n"
)

func TestPreviewReportMultiRunWorkflowStaysInMemory(t *testing.T) {
	home, p, tt := newPreviewEnv(t, 1200, 2200)

	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.report_compare_multi")))
	tt.Frame()
	s := p.state
	if s.openedReport == nil || s.openedReport.index == nil || len(s.openedReport.index.Runs) != 7 {
		t.Fatalf("expected 7 runs in compare-report scene, got %+v", s.openedReport)
	}
	assertHasTexts(t, tt, "compare-report", l10n.TR("reports.batch.title"), l10n.TRf("reports.list.run_count", "count", 7), "Preview-Model-Q4.gguf", "Qwen3.6-35B-A3B-8bit", "Qwen3.8-Flash-Next-Q2_0", "PolyStrata · 8K", "vLLM · 32K")
	if tt.HasText("local_openai_v1") || tt.HasText("9bc1426d6ed44958aa101cc76faee991") {
		t.Fatalf("raw adapter or UUID leaked: %v", tt.Texts())
	}

	click(t, tt, "53.8% · 12.25 tok/s")
	tt.Frame()
	assertHasTexts(t, tt, "run-dropdown", "69.00 tok/s · 13.84 GiB", "92.3% (12/13)")
	s.openedReport.runQuery = "nonexistent-model-xyz"
	tt.Frame()
	assertHasTexts(t, tt, "empty-search", l10n.TR("reports.detail.search_runs_empty"))
	s.openedReport.runQuery = "polystrata"
	tt.Frame()
	click(t, tt, "9.90 tok/s · 38.54 GiB")
	tt.Frame()
	if s.openedReport.run != 6 || !tt.HasText("PolyStrata · GPU · Metal") {
		t.Fatalf("expected run 6 (PolyStrata): run=%d", s.openedReport.run)
	}
	click(t, tt, l10n.TR("reports.detail.prev_run"))
	tt.Frame()
	if s.openedReport.run != 5 || !tt.HasText("vLLM · GPU · Metal") {
		t.Fatalf("expected run 5 (vLLM): run=%d", s.openedReport.run)
	}
	click(t, tt, l10n.TR("reports.detail.next_run"))
	tt.Frame()
	if s.openedReport.run != 6 {
		t.Fatalf("expected run 6, got %d", s.openedReport.run)
	}
	click(t, tt, l10n.TR("reports.batch.collapse"))
	tt.Frame()
	if !s.openedReport.overviewCollapsed || tt.HasText("GPT-OSS-20B-MXFP4-Q8") {
		t.Fatalf("expected batch overview collapsed")
	}
	click(t, tt, l10n.TR("reports.batch.expand"))
	tt.Frame()
	if s.openedReport.overviewCollapsed || !tt.HasText("GPT-OSS-20B-MXFP4-Q8") {
		t.Fatalf("expected batch overview re-expanded")
	}
	click(t, tt, l10n.TR("reports.detail.back"))
	tt.Frame()
	expandToggle := l10n.TRf("reports.list.expand_runs", "count", 7)
	assertHasTexts(t, tt, "reports-list", l10n.TRf("reports.list.multi_model_heading", "model", "Preview-Model-Q4.gguf", "count", 7), expandToggle)
	click(t, tt, expandToggle)
	tt.Frame()
	settleMotion(tt)
	click(t, tt, "Qwen3.6-35B-A3B-8bit · vLLM · 32K · "+l10n.TRf("reports.list.pass_rate", "rate", "12 / 13"))
	tt.Frame()
	if s.openedReport == nil || s.openedReport.run != 5 {
		t.Fatalf("expected run 5 opened, got %+v", s.openedReport)
	}

	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.task_completed")))
	p.state.selectPage("reports")
	tt.Frame()
	s = p.state
	click(t, tt, l10n.TR("reports.action.create_from_history"))
	tt.Frame()
	settleMotion(tt)
	runs := s.historyRuns()
	if !s.reportDialogOpen || len(runs) < 2 {
		t.Fatalf("expected create_from_history drawer with >=2 runs: open=%v len=%d", s.reportDialogOpen, len(runs))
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
		t.Fatalf("expected newly created 2-run report: %+v", s.reports)
	}
	s.openReport(found)
	tt.Frame()
	click(t, tt, l10n.TR("reports.batch.sort_default"))
	tt.Frame()
	click(t, tt, l10n.TR("reports.batch.sort_speed"))
	tt.Frame()
	if s.openedReport.overviewSort != batchOverviewSortSpeed {
		t.Fatalf("expected overviewSort=speed, got %d", s.openedReport.overviewSort)
	}

	assertPreviewHomeClean(t, home)
}

func TestPreviewReportSpecialtyScenesInteractive(t *testing.T) {
	home, p, tt := newPreviewEnv(t, 1200, 2200)

	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.report_long_missing")))
	tt.Frame()
	if !tt.HasText("preview-case-000") || tt.HasText("preview-case-051") {
		t.Fatalf("expected page 1 of long report requests: %v", tt.Texts())
	}
	click(t, tt, l10n.TR("common.pagination.next_cases"))
	tt.Frame()
	if p.state.openedReport.requestsPage != 1 || !tt.HasText("preview-case-051") {
		t.Fatalf("expected page 2: page=%d", p.state.openedReport.requestsPage)
	}
	click(t, tt, l10n.TR("common.pagination.prev_cases"))
	tt.Frame()
	if p.state.openedReport.requestsPage != 0 {
		t.Fatalf("expected page 1: page=%d", p.state.openedReport.requestsPage)
	}

	// Broken report read failure + retry recovery.
	p.state.openReport("broken-report")
	tt.Frame()
	if p.state.openedReport == nil || p.state.openedReport.failure == nil || !tt.HasText(l10n.TR("preview.report.read_failed")) {
		t.Fatalf("expected read failure banner on broken-report: %v", tt.Texts())
	}
	click(t, tt, l10n.TR("reports.detail.retry_read"))
	tt.Frame()
	if p.state.openedReport.failure != nil || !tt.HasText("Preview-Model-Q4.gguf") {
		t.Fatalf("retry_read did not recover broken-report: %+v", p.state.openedReport.failure)
	}

	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.report_svg_pelican")))
	tt.Frame()
	assertHasTexts(t, tt, "report_svg_pelican", l10n.TR("reports.svg.title"), l10n.TR("reports.svg.source_fold"), "svg-pelican-01")
	if strings.Contains(strings.Join(tt.Texts(), "\n"), "<svg") {
		t.Fatal("SVG raw source should start collapsed")
	}
	click(t, tt, l10n.TR("reports.svg.source_fold"))
	tt.Frame()
	if !strings.Contains(strings.Join(tt.Texts(), "\n"), "<svg") {
		t.Fatalf("clicking source_fold did not reveal raw <svg source")
	}

	assertPreviewHomeClean(t, home)
}

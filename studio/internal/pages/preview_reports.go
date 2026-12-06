//go:build ui_debug && !release

package pages

import (
	"fmt"
	"path/filepath"
	"slices"

	"github.com/egoist/mygo"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
)

const previewPelicanSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 360 220" width="360" height="220">` +
	`<rect width="360" height="220" fill="#f8fafc"/>` +
	`<line x1="20" y1="184" x2="340" y2="184" stroke="#cbd5e1" stroke-width="3" stroke-linecap="round"/>` +
	`<g fill="none" stroke="#1e293b" stroke-width="4">` +
	`<g transform="translate(115 150)"><circle r="30"/><line x1="-26" y1="0" x2="26" y2="0" stroke-width="2"/><line x1="0" y1="-26" x2="0" y2="26" stroke-width="2"/>` +
	`<animateTransform attributeName="transform" type="rotate" from="0 0 0" to="360 0 0" dur="1.4s" repeatCount="indefinite" additive="sum"/></g>` +
	`<g transform="translate(245 150)"><circle r="30"/><line x1="-26" y1="0" x2="26" y2="0" stroke-width="2"/><line x1="0" y1="-26" x2="0" y2="26" stroke-width="2"/>` +
	`<animateTransform attributeName="transform" type="rotate" from="0 0 0" to="360 0 0" dur="1.4s" repeatCount="indefinite" additive="sum"/></g>` +
	`<path d="M115 150 L168 150 L215 102 L145 102 Z M215 102 L245 150 M205 90 L230 90" stroke-linejoin="round" stroke-linecap="round"/></g>` +
	`<g><animateTransform attributeName="transform" type="translate" values="0 0;0 -4;0 0" dur="0.7s" repeatCount="indefinite"/>` +
	`<ellipse cx="165" cy="94" rx="28" ry="18" fill="#ffffff" stroke="#334155" stroke-width="3"/>` +
	`<path d="M150 92 Q132 76 146 72 Q165 78 176 92" fill="#e2e8f0" stroke="#334155" stroke-width="2.5">` +
	`<animateTransform attributeName="transform" type="rotate" values="0 160 90;-14 160 90;0 160 90" dur="0.7s" repeatCount="indefinite"/></path>` +
	`<path d="M184 86 Q196 66 202 58" fill="none" stroke="#334155" stroke-width="6" stroke-linecap="round"/>` +
	`<circle cx="204" cy="54" r="11" fill="#ffffff" stroke="#334155" stroke-width="3"/><circle cx="208" cy="51" r="2" fill="#0f172a"/>` +
	`<path d="M214 52 L252 57 Q234 72 213 61 Z" fill="#f59e0b" stroke="#b45309" stroke-width="2"/></g></svg>`

type previewNoopShareCardSink struct{}

func (previewNoopShareCardSink) CopyPNG([]byte) error { return nil }
func (previewNoopShareCardSink) SavePNG(_ *mygo.Window, _, name string, _ []byte) (string, bool, error) {
	return name, false, nil
}

func previewShareCardScene(s *viewState) {
	s.reports = append([]core.ReportSummary{previewReportSummary("compare-report")}, s.reports...)
	s.openReport("compare-report")
	if s.openedReport != nil && s.openedReport.index != nil && len(s.openedReport.index.Runs) > 0 {
		s.openShareCard(nil, buildBatchReportShareCard(l10n.CurrentLocale(), s.openedReport.index.Runs, 0, "Apple M4 Pro · 64 GB"))
	}
}

func localizePreviewReportRun(run *core.ReportRun, locale string) {
	keys := []string{"common.category.math", "common.category.qa", "preview.fixture.category"}
	matchKey := func(val string) string {
		for _, k := range keys {
			if val == l10n.T(l10n.LanguageZhHans, k) || val == l10n.T(l10n.LanguageEn, k) {
				return k
			}
		}
		return ""
	}
	for i := range run.Dashboard.Categories {
		switch run.Dashboard.Categories[i].ID {
		case "math":
			if matchKey(run.Dashboard.Categories[i].Label) == "common.category.math" {
				run.Dashboard.Categories[i].Label = l10n.T(locale, "common.category.math")
			} else {
				run.Dashboard.Categories[i].Label = l10n.T(locale, "preview.fixture.category")
			}
		case "qa":
			run.Dashboard.Categories[i].Label = l10n.T(locale, "common.category.qa")
		}
	}
	for i := range run.Requests {
		if k := matchKey(run.Requests[i].CategoryLabel); k != "" {
			run.Requests[i].CategoryLabel = l10n.T(locale, k)
		}
	}
}

func previewReportSummary(id string) core.ReportSummary {
	index := previewReportFixture(id)
	modified := "2026-10-16T23:59:30Z"
	if id == "compare-report" {
		modified = "2026-10-17T00:05:00Z"
	}
	summary := core.ReportSummary{ReportId: id, Path: "/preview/reports/" + id, ModifiedAt: previewValue(modified)}
	for _, run := range index.Runs {
		summary.RunIds = append(summary.RunIds, run.Source.RunID)
		if run.Source.Path != "" {
			summary.RunPaths = append(summary.RunPaths, previewValue(run.Source.Path))
		}
		summary.RunSummaries = append(summary.RunSummaries, core.ReportListRunFromStudioRun(run))
	}
	return summary
}

func previewReportFixture(reference string) *core.ReportIndex {
	index, err := inferyard.ParseStudioReport(previewReportJSON)
	if err != nil {
		panic("invalid bundled UI preview report: " + err.Error())
	}
	baseRun := &index.Runs[0]
	baseRun.Source.RunID, baseRun.Source.Path = "preview-run", "/preview/results/preview-run"
	baseRun.Model, baseRun.Profile.Title, baseRun.Profile.Machine.CPU = "Preview-Model-Q4.gguf", previewValue("Preview-Model-Q4.gguf"), previewValue("Apple M4 Pro")
	localizePreviewReportRun(baseRun, l10n.CurrentLocale())

	switch reference {
	case "pelican-report":
		baseRun.Source.RunID, baseRun.Source.Path = "pelican-preview-run", "/preview/results/pelican-preview-run"
		baseRun.Facets.BundleLabel = inferyard.DefaultBundlePelican + " · 1.0.0"
		zero := core.ReportCounts{Numerator: previewValue(int64(0)), Denominator: previewValue(int64(0)), Excluded: previewValue(int64(0))}
		baseRun.Dashboard.Quality = core.ReportQuality{StudioCounts: zero, Complete: false, Reason: previewValue("quality_incomplete_or_not_applicable")}
		baseRun.Dashboard.Categories = []core.ReportCategory{}
		lat := 2480.0
		baseRun.Requests = []core.ReportRequest{{
			CaseID: "svg-pelican-01", CategoryLabel: "svg", State: "completed", Quality: previewValue("not_applicable"),
			LatencyMS: &lat, Prompt: previewValue("Generate an animated SVG of a pelican riding a bicycle"), Response: previewValue(previewPelicanSVG),
		}}
		baseRun.Summary.CompletionRate = core.ReportCounts{Numerator: previewValue(int64(1)), Denominator: previewValue(int64(1)), Excluded: previewValue(int64(0))}
		baseRun.Dashboard.Latency = core.ReportLatency{SampleCount: previewValue(int64(1)), Excluded: previewValue(int64(0)), Min: &lat, P50: &lat, Max: &lat}
		baseRun.SVGOutputs = previewPelicanOutputs()
	case "long-report":
		for i := range 52 {
			baseRun.Requests = append(baseRun.Requests, core.ReportRequest{CaseID: fmt.Sprintf("preview-case-%03d", i), CategoryLabel: l10n.TR("preview.fixture.category"), State: "completed"})
		}
		baseRun.Dashboard.Latency.Excluded = previewValue(int64(len(baseRun.Requests)) - *baseRun.Dashboard.Latency.SampleCount)
	case "compare-report":
		baseRun.ContextSize = previewValue(int64(8192))
		for _, spec := range []struct {
			id, model, family string
			binary            *string
			ctx, passed       int64
			tps, latMS, rssGB float64
		}{
			{"preview-run-small", "Preview-Small.gguf", "mlx-lm", previewValue("/preview/engines/mlx-lm"), 8192, 10, 54.2, 615.0, 3.8},
			{"20261201T110312Z-a84e40e29aa24d4da2b3ab571385cf2d", "Qwen3.8-27B-4bit", "mlx-lm", nil, 8192, 12, 13.52, 463.1, 14.48},
			{"20261201T142133Z-4046898e7f214f3690c73e9205c4a1da", "Qwen3.6-35B-A3B-4bit", "mlx-lm", nil, 8192, 11, 36.77, 178.0, 18.68},
			{"20261201T143040Z-1efcc426d6ed44958aa101cc76faee3e", "GPT-OSS-20B-MXFP4-Q8", "vllm", nil, 8192, 11, 69.00, 1494.6, 13.84},
			{"20261201T144512Z-9bc1426d6ed44958aa101cc76faee991", "Qwen3.6-35B-A3B-8bit", "vllm", nil, 32768, 12, 26.89, 248.4, 37.78},
			{"20261201T150218Z-7de1426d6ed44958aa101cc76faee552", "Qwen3.8-Flash-Next-Q2_0", "polystrata", nil, 8192, 11, 9.90, 912.0, 38.54},
		} {
			extraIdx, _ := inferyard.ParseStudioReport(previewReportJSON)
			extra := extraIdx.Runs[0]
			extra.Source.RunID, extra.Source.Path = spec.id, "/preview/results/"+spec.id
			extra.Model, extra.ContextSize, extra.Profile.Title = spec.model, previewValue(spec.ctx), previewValue(spec.model)
			extra.Profile.Engine.BinaryPath, extra.Profile.Engine.Family, extra.Profile.Engine.Adapter = spec.binary, previewValue(spec.family), "local_openai_v1"
			extra.Profile.Machine.CPU = previewValue("Apple M4 Pro")
			extra.Dashboard.Quality = core.ReportQuality{StudioCounts: core.ReportCounts{Numerator: previewValue(spec.passed), Denominator: previewValue(int64(13)), Excluded: previewValue(int64(0))}, Complete: true}
			extra.Dashboard.Throughput.OutputTokensPerSecond, extra.Dashboard.Latency.P50 = previewValue(spec.tps), previewValue(spec.latMS)
			extra.Dashboard.SampledPeakRSSBytes, extra.Dashboard.SampledPeakRSSReason = previewValue(spec.rssGB*float64(1<<30)), nil
			localizePreviewReportRun(&extra, l10n.CurrentLocale())
			index.Runs = append(index.Runs, extra)
		}
	}
	return &index
}

func previewPelicanOutputs() []core.ReportSVGOutput {
	svg := previewPelicanSVG
	return []core.ReportSVGOutput{{CaseID: "svg-pelican-01", Prompt: "Generate an animated SVG of a pelican riding a bicycle", Status: "ok", SVG: &svg, Bytes: int64(len(svg))}}
}

func previewPelicanOutputsForRun(run core.ReportRun) []core.ReportSVGOutput {
	const prompt = "Generate an animated SVG of a pelican riding a bicycle"
	var outputs []core.ReportSVGOutput
	for _, req := range run.Requests {
		if req.CategoryLabel != svgCategoryLabel {
			continue
		}
		out := core.ReportSVGOutput{CaseID: req.CaseID, Prompt: prompt, Status: "not_found"}
		if req.State == "completed" {
			svg := previewPelicanSVG
			out.Status, out.SVG, out.Bytes = "ok", &svg, int64(len(svg))
		}
		outputs = append(outputs, out)
	}
	return outputs
}

func (p *previewSession) report(reference string) (*core.ReportIndex, *core.ApiError) {
	if index := p.indexes[reference]; index != nil {
		return index, nil
	}
	if reference == "broken-report" && !p.reportReadFailed {
		p.reportReadFailed = true
		return nil, &core.ApiError{Code: "report_unreadable", Message: l10n.TR("preview.report.read_failed")}
	}
	switch reference {
	case "preview-report", "compare-report", "long-report", "pelican-report", "broken-report":
		return previewReportFixture(reference), nil
	default:
		return nil, core.Err("not_found")
	}
}

func (p *previewSession) detail(id string) *core.RunTaskDetail {
	if detail := p.details[id]; detail != nil {
		return detail
	}
	if id == "preview-run" || id == "preview-run-small" {
		detail := previewDetailFixture(id)
		detail.Task.State, detail.Task.RunId, detail.Task.RunPath = "done", previewValue(id), previewValue("/preview/results/"+id)
		p.details[id] = detail
		return detail
	}
	return nil
}

func (p *previewSession) createReport(paths []string) string {
	s := p.state
	id := p.nextID("report")
	index := &core.ReportIndex{}
	reportsRoot := emptyText(s.settings.Effective.ReportsRoot)
	if reportsRoot == "" {
		reportsRoot = "/preview/reports"
	}
	summary := core.ReportSummary{ReportId: id, Path: filepath.Join(reportsRoot, id), ModifiedAt: previewValue(p.timestamp())}
	for _, history := range s.historyRuns() {
		if !slices.Contains(paths, history.Path) {
			continue
		}
		run := previewReportFixture("").Runs[0]
		run.Model, run.Profile.Title = emptyText(history.ModelName), history.ModelName
		run.Profile.Engine.BinaryPath, run.Profile.Engine.Family = history.Engine, history.EngineFamily
		run.Source.RunID, run.Source.Path, run.Facets.BundleLabel, run.Diagnostic = history.RunId, history.Path, emptyText(history.Bundle), true
		if !history.Sealed {
			run.Summary.StopReason = emptyText(history.StopReason)
		}
		if detail := p.details[history.RunId]; detail != nil && detail.Progress != nil {
			applyPreviewProgress(&run, detail, emptyText(history.Bundle), history.Sealed)
			previewReportMetrics(&run, detail)
		}
		if emptyText(history.Bundle) == inferyard.DefaultBundlePelican {
			run.SVGOutputs = previewPelicanOutputsForRun(run)
		}
		index.Runs = append(index.Runs, run)
		summary.RunIds = append(summary.RunIds, history.RunId)
		summary.RunPaths = append(summary.RunPaths, previewValue(history.Path))
		summary.RunSummaries = append(summary.RunSummaries, core.ReportListRunFromStudioRun(run))
	}
	p.indexes[id] = index
	s.reports = append(s.reports, summary)
	return id
}

func applyPreviewProgress(run *core.ReportRun, detail *core.RunTaskDetail, bundle string, sealed bool) {
	p := detail.Progress
	run.Requests = nil
	var completed int64
	for _, item := range p.Cases {
		if item.State == "completed" {
			completed++
		}
		run.Requests = append(run.Requests, core.ReportRequest{
			CaseID: item.CaseId, CategoryLabel: emptyText(item.Category), State: item.State,
			Quality: item.QualityState, LatencyMS: item.DurationMs, Prompt: item.Prompt,
			Response: item.Response, ReferenceAnswer: item.ReferenceAnswer,
		})
	}
	total := p.Done
	if p.Total != nil {
		total = *p.Total
	}
	run.Summary.CompletionRate = core.ReportCounts{Numerator: previewValue(completed), Denominator: previewValue(total), Excluded: previewValue(max(total-p.Done, 0))}
	run.Dashboard.Quality, run.Dashboard.Categories = previewReportQuality(tallyPreviewCases(p.Cases), total, bundle, sealed)
}

func previewReportQuality(score core.RunScore, total int64, bundle string, sealed bool) (core.ReportQuality, []core.ReportCategory) {
	if score.Valid == 0 {
		zero := core.ReportCounts{Numerator: previewValue(int64(0)), Denominator: previewValue(int64(0)), Excluded: previewValue(int64(0))}
		return core.ReportQuality{StudioCounts: zero, Complete: false, Reason: previewValue("quality_incomplete_or_not_applicable")}, []core.ReportCategory{}
	}
	excluded := int64(0)
	if bundle != inferyard.DefaultBundlePelican && total > int64(score.Valid) {
		excluded = total - int64(score.Valid)
	}
	counts := core.ReportCounts{Numerator: previewValue(int64(score.Passed)), Denominator: previewValue(int64(score.Valid)), Excluded: previewValue(excluded)}
	complete := sealed && excluded == 0
	quality := core.ReportQuality{StudioCounts: counts, Complete: complete}
	if !complete {
		quality.Reason = previewValue("quality_incomplete_or_not_applicable")
	}
	return quality, []core.ReportCategory{{ID: "math", Label: l10n.TR("preview.fixture.category"), Rate: counts}}
}

func previewReportMetrics(run *core.ReportRun, detail *core.RunTaskDetail) {
	d := &run.Dashboard
	d.Latency.Min, d.Latency.P50, d.Latency.P95, d.Latency.Max = nil, nil, nil, nil
	var durations []float64
	for _, r := range run.Requests {
		if r.LatencyMS != nil {
			durations = append(durations, *r.LatencyMS)
		}
	}
	d.Latency.SampleCount, d.Latency.Excluded = previewValue(int64(len(durations))), previewValue(int64(len(run.Requests)-len(durations)))
	if len(durations) > 0 {
		slices.Sort(durations)
		mid := len(durations) / 2
		median := durations[mid]
		if len(durations)%2 == 0 {
			median = (durations[mid-1] + median) / 2
		}
		d.Latency.Min, d.Latency.Max = previewValue(durations[0]), previewValue(durations[len(durations)-1])
		d.Latency.P50, d.Latency.P95 = previewValue(median), previewValue(durations[(len(durations)*95-1)/100])
	}
	d.SampledPeakRSSBytes, d.SampledMinimumAvailableBytes = nil, nil
	d.SampledPeakRSSReason, d.MinimumAvailableReason = previewValue("no_samples"), previewValue("no_samples")
	for _, sample := range detail.Resources {
		if sample.MissingReason != nil || sample.Source.Unit != "bytes" || sample.Value == nil {
			continue
		}
		v := *sample.Value
		if sample.Source.Metric == "service_rss" && (d.SampledPeakRSSBytes == nil || v > *d.SampledPeakRSSBytes) {
			d.SampledPeakRSSBytes, d.SampledPeakRSSReason = previewValue(v), nil
		}
		if sample.Source.Metric == "system_mem_available" && (d.SampledMinimumAvailableBytes == nil || v < *d.SampledMinimumAvailableBytes) {
			d.SampledMinimumAvailableBytes, d.MinimumAvailableReason = previewValue(v), nil
		}
	}
}

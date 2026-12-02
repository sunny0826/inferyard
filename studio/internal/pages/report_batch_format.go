package pages

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
)

const (
	batchOverviewSortDefault = iota
	batchOverviewSortQuality
	batchOverviewSortSpeed
)

type reportBatchFacets struct {
	multiModel     bool
	multiEngine    bool
	multiContext   bool
	multiBundle    bool
	allDecodeSpeed bool
	comboCounts    map[string]int
}

func analyzeReportBatch(runs []core.ReportRun) reportBatchFacets {
	f := reportBatchFacets{
		allDecodeSpeed: len(runs) > 0,
		comboCounts:    make(map[string]int, len(runs)),
	}
	models := map[string]bool{}
	engines := map[string]bool{}
	contexts := map[int64]bool{}
	bundles := map[string]bool{}
	for _, run := range runs {
		if m := reportModel(run); m != "" && m != "—" {
			models[m] = true
		}
		if e := reportRunEngine(run); e != "" {
			engines[e] = true
		}
		if run.ContextSize != nil && *run.ContextSize > 0 {
			contexts[*run.ContextSize] = true
		}
		if b := strings.TrimSpace(run.Facets.BundleLabel); b != "" {
			bundles[b] = true
		}
		if run.Dashboard.Throughput == nil || run.Dashboard.Throughput.DecodeTokensPerSecond == nil {
			f.allDecodeSpeed = false
		}
		f.comboCounts[reportRunComboKey(run)]++
	}
	f.multiModel = len(models) > 1
	f.multiEngine = len(engines) > 1
	f.multiContext = len(contexts) > 1
	f.multiBundle = len(bundles) > 1
	return f
}

func reportRunComboKey(run core.ReportRun) string {
	var ctx int64
	if run.ContextSize != nil {
		ctx = *run.ContextSize
	}
	return fmt.Sprintf("%s\x00%s\x00%d\x00%s",
		reportModel(run), reportRunEngine(run), ctx, strings.TrimSpace(run.Facets.BundleLabel))
}

func reportRunEngine(run core.ReportRun) string {
	return core.ReportEngineDisplay(run.Profile.Engine)
}

func shortRunIDTime(runID string) string {
	trimmed := strings.TrimSpace(runID)
	if trimmed == "" {
		return ""
	}
	prefix := trimmed
	if idx := strings.IndexByte(trimmed, '-'); idx > 0 {
		prefix = trimmed[:idx]
	}
	if ts, err := time.Parse("20060102T150405Z", prefix); err == nil {
		return ts.Local().Format("01-02 15:04:05")
	}
	if len(trimmed) > 16 {
		return trimmed[:12] + "…"
	}
	return trimmed
}

func reportRunDotColor(c *ui.Context, run core.ReportRun) ui.Color {
	t := tokens(c)
	q := run.Dashboard.Quality
	if q.Numerator == nil || q.Denominator == nil || *q.Denominator <= 0 {
		return t.Color.BorderStrong
	}
	if !q.Complete {
		return t.Color.Active.Solid
	}
	ratio := float64(*q.Numerator) / float64(*q.Denominator)
	if ratio < 0.5 {
		return t.Color.Warning.Solid
	}
	return t.Color.Success.Solid
}

func reportRunSpeedValue(run core.ReportRun, preferDecode bool) *float64 {
	tp := run.Dashboard.Throughput
	if tp == nil {
		return nil
	}
	if preferDecode && tp.DecodeTokensPerSecond != nil {
		return tp.DecodeTokensPerSecond
	}
	if tp.OutputTokensPerSecond != nil {
		return tp.OutputTokensPerSecond
	}
	return tp.DecodeTokensPerSecond
}

func reportRunQualityRatio(run core.ReportRun) (float64, bool) {
	q := run.Dashboard.Quality
	if q.Numerator == nil || q.Denominator == nil || *q.Denominator <= 0 {
		return 0, false
	}
	return float64(*q.Numerator) / float64(*q.Denominator), true
}

func reportRunScoreSummaryFor(c *ui.Context, run core.ReportRun) string {
	q := run.Dashboard.Quality
	if q.Numerator != nil && q.Denominator != nil && *q.Denominator > 0 {
		counts := reportRate(q.StudioCounts)
		if q.Complete {
			pct := float64(*q.Numerator) * 100 / float64(*q.Denominator)
			return fmt.Sprintf("%.1f%% (%s)", pct, strings.ReplaceAll(counts, " ", ""))
		}
		return counts
	}
	if run.Dashboard.Latency.P50 != nil {
		return reportScaled(run.Dashboard.Latency.P50, 1000, "s")
	}
	if run.Summary.CompletionRate.Denominator != nil && *run.Summary.CompletionRate.Denominator > 0 {
		return reportRate(run.Summary.CompletionRate)
	}
	return "—"
}

func reportRunCompactMetricFor(c *ui.Context, run core.ReportRun, preferDecode bool) string {
	var parts []string
	q := run.Dashboard.Quality
	if q.Numerator != nil && q.Denominator != nil && *q.Denominator > 0 {
		if q.Complete {
			parts = append(parts, fmt.Sprintf("%.1f%%", float64(*q.Numerator)*100/float64(*q.Denominator)))
		} else {
			parts = append(parts, strings.ReplaceAll(reportRate(q.StudioCounts), " ", ""))
		}
	}
	if speed := reportRunSpeedValue(run, preferDecode); speed != nil {
		parts = append(parts, reportDecimal(*speed)+" tok/s")
	} else if len(parts) == 0 && run.Dashboard.Latency.P50 != nil {
		parts = append(parts, reportScaled(run.Dashboard.Latency.P50, 1000, "s"))
	}
	return strings.Join(parts, " · ")
}

func reportRunPerfSummary(run core.ReportRun, preferDecode bool) string {
	var parts []string
	if speed := reportRunSpeedValue(run, preferDecode); speed != nil {
		parts = append(parts, reportDecimal(*speed)+" tok/s")
	}
	if run.Dashboard.SampledPeakRSSBytes != nil {
		parts = append(parts, reportScaled(run.Dashboard.SampledPeakRSSBytes, 1<<30, "GiB"))
	}
	return strings.Join(parts, " · ")
}

func reportRunSubtitleParts(run core.ReportRun, facets reportBatchFacets) []string {
	var parts []string
	if eng := reportRunEngine(run); eng != "" {
		parts = append(parts, eng)
	} else if b := core.ComputeBackendLabel(run.Profile.Engine.Backend); b != "" {
		parts = append(parts, b)
	}
	if run.ContextSize != nil && *run.ContextSize > 0 {
		parts = append(parts, formatContextTokens(*run.ContextSize))
	}
	if facets.multiBundle && strings.TrimSpace(run.Facets.BundleLabel) != "" {
		parts = append(parts, displayValue(run.Facets.BundleLabel))
	}
	if facets.comboCounts[reportRunComboKey(run)] > 1 || len(parts) == 0 {
		if ts := shortRunIDTime(run.Source.RunID); ts != "" {
			parts = append(parts, ts)
		}
	}
	return parts
}

func reportRunTriggerTitle(run core.ReportRun, facets reportBatchFacets) string {
	parts := []string{reportModel(run)}
	if eng := reportRunEngine(run); eng != "" && (facets.multiEngine || !facets.multiModel) {
		parts = append(parts, eng)
	}
	if run.ContextSize != nil && *run.ContextSize > 0 && facets.multiContext {
		parts = append(parts, formatContextTokens(*run.ContextSize))
	}
	if facets.multiBundle && strings.TrimSpace(run.Facets.BundleLabel) != "" {
		parts = append(parts, displayValue(run.Facets.BundleLabel))
	}
	if facets.comboCounts[reportRunComboKey(run)] > 1 {
		if ts := shortRunIDTime(run.Source.RunID); ts != "" {
			parts = append(parts, ts)
		}
	}
	return strings.Join(parts, " · ")
}

func reportRunLabel(run core.ReportRun) string {
	return reportRunLabelFor(nil, -1, run, reportBatchFacets{})
}

func reportRunLabelFor(c *ui.Context, index int, run core.ReportRun, facets reportBatchFacets) string {
	var parts []string
	if index >= 0 {
		parts = append(parts, fmt.Sprintf("#%d", index+1))
	}
	parts = append(parts, reportModel(run))
	parts = append(parts, reportRunSubtitleParts(run, facets)...)
	if metric := reportRunCompactMetricFor(c, run, facets.allDecodeSpeed); metric != "" {
		parts = append(parts, metric)
	}
	return strings.Join(parts, " · ")
}

func reportRunMatchesQuery(index int, run core.ReportRun, query string) bool {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return true
	}
	fields := []string{
		fmt.Sprintf("#%d", index+1),
		reportModel(run),
		run.Model,
		reportRunEngine(run),
		run.Facets.BundleLabel,
		run.Source.RunID,
		run.Profile.Engine.Backend,
	}
	if run.ContextSize != nil && *run.ContextSize > 0 {
		fields = append(fields, formatContextTokens(*run.ContextSize))
	}
	for _, f := range fields {
		if f != "" && strings.Contains(strings.ToLower(f), q) {
			return true
		}
	}
	return false
}

func orderedBatchRunIndices(runs []core.ReportRun, sortMode int, preferDecode bool) []int {
	indices := make([]int, len(runs))
	for i := range runs {
		indices[i] = i
	}
	if sortMode == batchOverviewSortDefault {
		return indices
	}
	compareQuality := func(a, b int) int {
		ra, oka := reportRunQualityRatio(runs[a])
		rb, okb := reportRunQualityRatio(runs[b])
		if oka != okb {
			if oka {
				return -1
			}
			return 1
		}
		if !oka {
			return 0
		}
		return cmp.Compare(rb, ra)
	}
	compareSpeed := func(a, b int) int {
		sa := reportRunSpeedValue(runs[a], preferDecode)
		sb := reportRunSpeedValue(runs[b], preferDecode)
		if (sa != nil) != (sb != nil) {
			if sa != nil {
				return -1
			}
			return 1
		}
		if sa == nil {
			return 0
		}
		return cmp.Compare(*sb, *sa)
	}
	slices.SortStableFunc(indices, func(a, b int) int {
		if sortMode == batchOverviewSortSpeed {
			if d := compareSpeed(a, b); d != 0 {
				return d
			}
			if d := compareQuality(a, b); d != 0 {
				return d
			}
			return cmp.Compare(a, b)
		}
		if d := compareQuality(a, b); d != 0 {
			return d
		}
		if d := compareSpeed(a, b); d != 0 {
			return d
		}
		return cmp.Compare(a, b)
	})
	return indices
}

func batchSortOptionLabel(c *ui.Context, mode int) string {
	switch mode {
	case batchOverviewSortQuality:
		return tr(c, "reports.batch.sort_quality")
	case batchOverviewSortSpeed:
		return tr(c, "reports.batch.sort_speed")
	default:
		return tr(c, "reports.batch.sort_default")
	}
}

package pages

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
)

func reportListRunTitle(run core.ReportListRun) string {
	if title := emptyText(run.Title); title != "" {
		return displayValue(title)
	}
	return reportText(run.Model)
}

func reportDistinctModelCount(report core.ReportSummary) int {
	seen := map[string]bool{}
	for _, run := range report.RunSummaries {
		if m := reportListRunTitle(run); m != "" && m != "—" {
			seen[m] = true
		}
	}
	return len(seen)
}

func reportSharedBundleLabel(report core.ReportSummary) (string, bool) {
	if len(report.RunSummaries) == 0 {
		return "", false
	}
	shared := ""
	for _, run := range report.RunSummaries {
		b := strings.TrimSpace(run.BundleLabel)
		if b == "" {
			return "", false
		}
		if shared == "" {
			shared = b
		} else if shared != b {
			return "", false
		}
	}
	return displayValue(shared), true
}

func reportSummaryAllDecode(report core.ReportSummary) bool {
	if len(report.RunSummaries) == 0 {
		return false
	}
	for _, run := range report.RunSummaries {
		if run.DecodeTPS == nil {
			return false
		}
	}
	return true
}

func reportListRunSpeed(run core.ReportListRun, preferDecode bool) *float64 {
	if preferDecode {
		return run.DecodeTPS
	}
	return run.OutputTPS
}

func reportHeading(report core.ReportSummary) string {
	return reportHeadingFor(nil, report)
}

func reportHeadingFor(c *ui.Context, report core.ReportSummary) string {
	if report.Unreadable {
		return trf(c, "reports.list.unreadable_heading", "id", report.ReportId)
	}
	if len(report.RunSummaries) == 0 {
		return report.ReportId
	}
	primary := reportListRunTitle(report.RunSummaries[0])
	if models := reportDistinctModelCount(report); models > 1 {
		return trf(c, "reports.list.multi_model_heading", "model", primary, "count", models)
	}
	return primary
}

func reportSubheading(report core.ReportSummary) string {
	return reportSubheadingFor(nil, report)
}

func reportSubheadingFor(c *ui.Context, report core.ReportSummary) string {
	parts := []string{}
	if len(report.RunSummaries) <= 1 {
		if label := reportBundleLabel(report); label != "" {
			parts = append(parts, label)
		}
	} else if shared, ok := reportSharedBundleLabel(report); ok && shared != "" {
		parts = append(parts, shared)
	}
	parts = append(parts, trf(c, "reports.list.run_count", "count", len(report.RunIds)))
	if report.ModifiedAt != nil {
		parts = append(parts, trf(c, "reports.list.updated_inline", "time", displayValue(formatTimestamp(*report.ModifiedAt))))
	}
	return joinParts(parts)
}

func reportBundleLabel(report core.ReportSummary) string {
	for _, run := range report.RunSummaries {
		if run.BundleLabel != "" {
			return displayValue(run.BundleLabel)
		}
	}
	return ""
}

type reportCardMeta struct {
	multi        bool
	sharedBundle bool
	multiContext bool
	heading      string
}

func newReportCardMeta(c *ui.Context, report core.ReportSummary) reportCardMeta {
	_, sharedBundle := reportSharedBundleLabel(report)
	return reportCardMeta{
		multi:        len(report.RunSummaries) > 1,
		sharedBundle: sharedBundle,
		multiContext: reportSummaryMultiContext(report),
		heading:      reportHeadingFor(c, report),
	}
}

func reportRunLine(report core.ReportSummary, run core.ReportListRun) string {
	return reportRunLineFor(nil, report, run)
}

func reportRunLineFor(c *ui.Context, report core.ReportSummary, run core.ReportListRun) string {
	return reportRunLineWithMeta(c, newReportCardMeta(c, report), run)
}

func reportRunLineWithMeta(c *ui.Context, meta reportCardMeta, run core.ReportListRun) string {
	var prefixParts []string
	if run.Model != "" && (meta.multi || reportText(run.Model) != meta.heading) {
		prefixParts = append(prefixParts, reportListRunTitle(run))
	}
	if meta.multi && run.Engine != "" {
		prefixParts = append(prefixParts, run.Engine)
	}
	if meta.multi && run.ContextSize != nil && *run.ContextSize > 0 && meta.multiContext {
		prefixParts = append(prefixParts, formatContextTokens(*run.ContextSize))
	}
	if meta.multi && !meta.sharedBundle && run.BundleLabel != "" {
		prefixParts = append(prefixParts, displayValue(run.BundleLabel))
	}
	prefix := ""
	if len(prefixParts) > 0 {
		prefix = strings.Join(prefixParts, " · ") + " · "
	}
	quality := run.Quality
	if quality.Numerator == nil || quality.Denominator == nil {
		return prefix + tr(c, "reports.list.pass_unrecorded")
	}
	line := prefix + trf(c, "reports.list.pass_rate", "rate", reportRate(quality.StudioCounts))
	if !quality.Complete {
		line = trf(c, "reports.list.pass_rate_partial", "line", line)
	}
	return line
}

func reportSummaryMultiContext(report core.ReportSummary) bool {
	seen := map[int64]bool{}
	for _, run := range report.RunSummaries {
		if run.ContextSize != nil && *run.ContextSize > 0 {
			seen[*run.ContextSize] = true
		}
	}
	return len(seen) > 1
}

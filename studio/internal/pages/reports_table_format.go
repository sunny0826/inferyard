package pages

import (
	"fmt"
	"strings"
	"time"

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

func shortReportBundleLabel(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if head, _, ok := strings.Cut(trimmed, " · "); ok {
		head = strings.TrimSpace(head)
		if head != "" {
			return head
		}
	}
	return trimmed
}

func joinNonEmptyParts(parts ...string) string {
	filtered := make([]string, 0, len(parts))
	for _, p := range parts {
		if s := strings.TrimSpace(p); s != "" {
			filtered = append(filtered, s)
		}
	}
	return strings.Join(filtered, " · ")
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

type reportAggregateMetrics struct {
	engine      string
	engineCount int
	backend     string
	contextText string
	hasPass     bool
	passText    string
	passRatio   float64
	passDot     ui.Color
	partialPass bool
	hasSpeed    bool
	speedValue  string
	speedLabel  string
	hasMem      bool
	memText     string
	isBest      bool
}

func summarizeReportRowMetrics(c *ui.Context, report core.ReportSummary) reportAggregateMetrics {
	t := tokens(c)
	m := reportAggregateMetrics{passDot: t.Color.BorderStrong}
	if len(report.RunSummaries) == 0 {
		return m
	}
	allDecode := reportSummaryAllDecode(report)
	speedMetricKey := "common.metric.output_throughput"
	if allDecode {
		speedMetricKey = "speed.metric.decode"
	}
	m.speedLabel = tr(c, speedMetricKey)
	engines := map[string]bool{}
	backends := reportSummaryBackends(report)
	if len(backends) == 1 {
		m.backend = core.ComputeBackendLabel(backends[0])
	}

	single := len(report.RunSummaries) == 1
	m.isBest = !single
	if single {
		if run := report.RunSummaries[0]; run.ContextSize != nil && *run.ContextSize > 0 {
			m.contextText = formatContextTokens(*run.ContextSize)
		}
	}
	var bestPassRatio, bestSpeed, maxMem float64 = -1, -1, -1
	for _, run := range report.RunSummaries {
		if eng := strings.TrimSpace(run.Engine); eng != "" {
			if m.engine == "" {
				m.engine = eng
			}
			engines[eng] = true
		}
		if run.Quality.Numerator != nil && run.Quality.Denominator != nil && *run.Quality.Denominator > 0 {
			ratio := float64(*run.Quality.Numerator) / float64(*run.Quality.Denominator)
			if !m.hasPass || ratio > bestPassRatio {
				m.hasPass, bestPassRatio, m.passRatio = true, ratio, ratio
				m.passText = reportRate(run.Quality.StudioCounts)
				m.partialPass = single && !run.Quality.Complete
				m.passDot = reportQualityDotColor(c, run.Quality, ratio)
			}
		}
		if speed := reportListRunSpeed(run, allDecode); speed != nil && (!m.hasSpeed || *speed > bestSpeed) {
			m.hasSpeed, bestSpeed = true, *speed
			m.speedValue = reportDecimal(*speed)
		}
		if run.PeakRSSBytes != nil && (!m.hasMem || *run.PeakRSSBytes > maxMem) {
			m.hasMem, maxMem = true, *run.PeakRSSBytes
			m.memText = fmt.Sprintf("%.2f GiB", maxMem/(1<<30))
		}
	}
	m.engineCount = len(engines)
	return m
}

func reportQualityDotColor(c *ui.Context, q core.ReportQuality, ratio float64) ui.Color {
	t := tokens(c)
	if !q.Complete {
		return t.Color.Active.Solid
	}
	if ratio < 0.5 {
		return t.Color.Warning.Solid
	}
	return t.Color.Success.Solid
}

func formatReportListTimestamp(raw string) (short, full string) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", ""
	}
	parsed, err := time.Parse(time.RFC3339Nano, trimmed)
	if err != nil {
		return displayValue(trimmed), displayValue(trimmed)
	}
	local := parsed.Local()
	full = local.Format("2006-01-02 15:04:05")
	if local.Year() == time.Now().Year() {
		return local.Format("01-02 15:04"), full
	}
	return local.Format("2006-01-02"), full
}

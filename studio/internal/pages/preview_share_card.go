//go:build ui_debug && !release

package pages

import (
	"github.com/egoist/mygo"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

type previewNoopShareCardSink struct{}

func (previewNoopShareCardSink) CopyPNG([]byte) error { return nil }

func (previewNoopShareCardSink) SavePNG(_ *mygo.Window, _, defaultName string, _ []byte) (string, bool, error) {
	return defaultName, false, nil
}

func previewShareCardScene(s *viewState) {
	s.reports = append([]core.ReportSummary{previewReportSummary("compare-report")}, s.reports...)
	s.openReport("compare-report")
	if s.openedReport != nil && s.openedReport.index != nil && len(s.openedReport.index.Runs) > 0 {
		spec := buildBatchReportShareCard(l10n.CurrentLocale(), s.openedReport.index.Runs, 0, "Apple M4 Pro · 64 GB")
		s.openShareCard(nil, spec)
	}
}

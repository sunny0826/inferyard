package pages

import (
	"context"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
	"inferyard/studio/internal/l10n"
)

func (s *viewState) unifiedReportCard(c *ui.Context, report core.UnifiedReportSummary, multiSource bool) {
	s.unifiedReportCardWithSweep(c, report, multiSource, s.findSweepIDForUnifiedReport(report))
}

func (s *viewState) unifiedReportCardWithSweep(c *ui.Context, report core.UnifiedReportSummary, multiSource bool, sweepID string) {
	modelHint := ""
	if !report.Unreadable {
		modelHint = s.modelIconHint(reportHeadingFor(c, report.ReportSummary))
		if len(report.RunSummaries) > 0 {
			modelHint += " " + s.modelIconHint(reportText(report.RunSummaries[0].Model))
		}
	}
	exclusivity := report.Exclusivity
	if !report.IsRemote {
		exclusivity = s.reportExclusivity(report.ReportId)
	}
	showSourceBadges := report.IsRemote || multiSource
	footerNotice := ""
	if report.IsRemote && !report.SourceOnline {
		footerNotice = tr(c, "nodes.reports.offline")
	}
	cardKey := "unified-report-" + report.ReportRef
	expanded := s.expandedReportCards[cardKey]
	renderReportCard(
		c,
		report.ReportSummary,
		cardKey,
		modelHint,
		exclusivity,
		func() {
			if sweepID != "" {
				inlineBadge(c, tr(c, "sweep.history.badge"), stateInfo, badgeOptions{Size: sizeSM})
			}
			if !showSourceBadges {
				return
			}
			if report.IsRemote {
				inlineBadge(c, trf(c, "nodes.reports.remote", "node", report.NodeName), stateInfo, badgeOptions{Size: sizeSM})
				verifiedKind, verifiedLabel := stateNeutral, tr(c, "nodes.reports.unverified")
				if report.VerifiedFromRaw {
					verifiedKind, verifiedLabel = stateSuccess, tr(c, "nodes.reports.verified")
				}
				inlineBadge(c, verifiedLabel, verifiedKind, badgeOptions{Size: sizeSM})
			} else {
				inlineBadge(c, unifiedReportNodeName(c, report), stateNeutral, badgeOptions{Size: sizeSM})
			}
		},
		func() {
			if sweepID != "" {
				outlineIconButton(c, remixicon.SlidersHorizontal, tr(c, "sweep.history.open_batch")).
					AlignSelf(ui.Center).
					Label(trf(c, "reports.list.open_batch_aria", "id", report.ReportId)).
					OnClick(func() { s.openSweepFromReports(sweepID, "") })
			}
			if !report.IsRemote || !report.SourceOnline {
				return
			}
			if outlineIconButton(c, remixicon.Play, tr(c, "nodes.reports.resume")).AlignSelf(ui.Center).Disabled(s.busy || !report.CanResume).Clicked() {
				s.runRemoteReport(report, "resume")
			}
			if outlineIconButton(c, remixicon.RotateCw, tr(c, "nodes.reports.rerun")).AlignSelf(ui.Center).Disabled(s.busy || !report.CanRerun).Clicked() {
				s.runRemoteReport(report, "rerun")
			}
		},
		footerNotice,
		func() { s.openReport(report.ReportRef) },
		func(runIdx int) { s.openReportAtRun(report.ReportRef, runIdx) },
		expanded,
		func() {
			if s.expandedReportCards == nil {
				s.expandedReportCards = map[string]bool{}
			}
			s.expandedReportCards[cardKey] = !s.expandedReportCards[cardKey]
		},
	)
}

func (s *viewState) runRemoteReport(report core.UnifiedReportSummary, action string) {
	nodeID, reportID, ok := remoteReportReferenceParts(report.ReportRef)
	if !ok || s.busy {
		return
	}
	run := func(ctx context.Context) ([]core.RunTask, *core.ApiError) {
		if action == "resume" {
			if s.nodes.resumeRemoteFn != nil {
				return s.nodes.resumeRemoteFn(ctx, nodeID, reportID)
			}
			return s.service.ResumeRemoteReport(ctx, nodeID, reportID)
		}
		if s.nodes.rerunRemoteFn != nil {
			return s.nodes.rerunRemoteFn(ctx, nodeID, reportID)
		}
		return s.service.RerunRemoteReport(ctx, nodeID, reportID)
	}
	s.workAs("remote-report-"+action, func() (string, *core.ApiError) {
		_, err := run(s.nodeContext())
		if err != nil {
			return "", err
		}
		if action == "resume" {
			return l10n.TR("nodes.reports.resumed"), nil
		}
		return l10n.TR("nodes.reports.rerunning"), nil
	})
}

func (s *viewState) openReportComparePicker() {
	reports := s.reportSummaries()
	if len(reports) < 2 {
		return
	}
	hasRef := func(ref string) bool {
		for _, r := range reports {
			if r.ReportRef == ref {
				return true
			}
		}
		return false
	}
	if !hasRef(s.nodes.compareLeftRef) {
		s.nodes.compareLeftRef = reports[0].ReportRef
	}
	if !hasRef(s.nodes.compareRightRef) || s.nodes.compareRightRef == s.nodes.compareLeftRef {
		s.nodes.compareRightRef = ""
		for _, report := range reports {
			if report.ReportRef != s.nodes.compareLeftRef {
				s.nodes.compareRightRef = report.ReportRef
				break
			}
		}
	}
	s.nodes.comparePickerOpen = true
}

func (s *viewState) reportComparePicker(c *ui.Context) {
	t := tokens(c)
	studioDialog(c.Key("report-compare-picker"), &s.nodes.comparePickerOpen, components.DialogOptions{Label: tr(c, "nodes.compare.title")}, func(panel ui.Element) {
		panel.Width(c.Theme().Space(140)).MaxWidthPercent(92).Children(func() {
			ui.Column(c).FillWidth().Gap(t.Density.CardGap).Children(func() {
				heading(c, tr(c, "nodes.compare.title"), 2)
				s.reportRefSelect(c, tr(c, "nodes.compare.left"), &s.nodes.compareLeftRef)
				s.reportRefSelect(c, tr(c, "nodes.compare.right"), &s.nodes.compareRightRef)
				ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
				ui.Row(c).FillWidth().Justify(ui.End).Gap(t.Density.Row).Children(func() {
					if button(c, tr(c, "common.cancel")).Clicked() {
						s.nodes.comparePickerOpen = false
					}
					if primaryButton(c, tr(c, "nodes.compare.run")).Disabled(s.nodes.compareLeftRef == "" || s.nodes.compareRightRef == "" || s.nodes.compareLeftRef == s.nodes.compareRightRef).Clicked() {
						s.loadReportComparison()
					}
				})
			})
		})
	})
}

func (s *viewState) reportRefSelect(c *ui.Context, label string, selected *string) {
	reports := s.reportSummaries()
	ui.Field(c, label, func() {
		choice := studioSelect(c, selected)
		current := *selected
		currentLabel := s.comparisonReportNameFor(c, current)
		choice.Trigger.FillWidth().MinWidth(0).Label(label).Value(currentLabel).Children(func() { ui.Text(c, currentLabel).SingleLine() })
		choice.Popup(func(ui.Element) {
			components.ScrollView(c, components.ScrollViewOptions{}).Label(label).MaxHeight(300).Children(func() {
				for _, report := range reports {
					ref := report.ReportRef
					name := s.comparisonReportNameFor(c, ref)
					choice.Item(ref).Label(name).Children(func() { ui.Text(c, name).SingleLine() })
				}
			})
		})
		choice.Trigger.Changed()
	})
}

func (s *viewState) comparisonReportName(reference string) string {
	return s.comparisonReportNameFor(nil, reference)
}

func unifiedReportNodeName(c *ui.Context, report core.UnifiedReportSummary) string {
	nodeName := strings.TrimSpace(report.NodeName)
	if !report.IsRemote && (nodeName == "" || nodeName == core.LocalNodeID) {
		return tr(c, "nodes.reports.local")
	}
	return nodeName
}

func (s *viewState) comparisonReportNameFor(c *ui.Context, reference string) string {
	for _, report := range s.reportSummaries() {
		if report.ReportRef == reference {
			return unifiedReportNodeName(c, report) + " · " + reportHeadingFor(c, report.ReportSummary)
		}
	}
	return reference
}

func (s *viewState) remoteNodeDisplayName(nodeID string) string {
	for _, node := range s.nodes.snapshots {
		if node.Record.NodeID == nodeID {
			return nodeDisplayName(node)
		}
	}
	return nodeID
}

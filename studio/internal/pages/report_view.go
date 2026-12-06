package pages

import (
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
)

type reportViewState struct {
	reference            string
	index                *core.ReportIndex
	failure              *core.ApiError
	loading              bool
	loadSeq              uint64
	run                  int
	runQuery             string
	overview             pageTableState
	overviewSort         int
	overviewCollapsed    bool
	requestsPage         int
	requestsQuery        string
	requestsFilter       string
	svgIndex             int
	svgStage             svgStageView
	svgLoadedKey         string
	svgStageErr          bool
	categories, requests pageTableState
	detailCaseOpen       bool
	detailCaseIndex      int
}

func (s *viewState) readReport(reference string) (*core.ReportIndex, *core.ApiError) {
	if s.preview != nil {
		return s.preview.report(reference)
	}
	if s.service == nil {
		return nil, core.Err("not_found")
	}
	if nodeID, reportID, ok := remoteReportReferenceParts(reference); ok {
		return s.service.RemoteReportIndex(nodeID, reportID)
	}
	return s.service.ReportIndex(reference)
}

func (s *viewState) hasCachedReportExclusivity(reference string) bool {
	if _, _, remote := remoteReportReferenceParts(reference); remote {
		return false
	}
	if s.reportExclusivities == nil || reference == "" {
		return false
	}
	if _, ok := s.reportExclusivities[reference]; ok {
		return true
	}
	base := filepath.Base(reference)
	if base != "" && base != "." && base != "/" {
		if _, ok := s.reportExclusivities[base]; ok {
			return true
		}
	}
	return false
}

func (s *viewState) storeReportExclusivity(reference, status string) {
	if _, _, remote := remoteReportReferenceParts(reference); remote {
		return
	}
	if reference == "" || status == "" {
		return
	}
	if s.reportExclusivities == nil {
		s.reportExclusivities = map[string]string{}
	}
	s.reportExclusivities[reference] = status
	if base := filepath.Base(reference); base != "" && base != "." && base != "/" {
		s.reportExclusivities[base] = status
	}
}

func (s *viewState) retryOpenedReport() {
	if s.openedReport == nil {
		return
	}
	returnSweep := s.reportReturnSweepID
	s.openReportAtRun(s.openedReport.reference, s.openedReport.run)
	s.reportReturnSweepID = returnSweep
}

func clampReportRunIndex(index *core.ReportIndex, run int) int {
	if index == nil || len(index.Runs) == 0 || run <= 0 {
		return 0
	}
	return min(run, len(index.Runs)-1)
}

func (s *viewState) openReport(reference string) {
	s.openReportAtRun(reference, 0)
}

func (s *viewState) openReportAtRun(reference string, runIndex int) {
	if s.speed != nil {
		s.speed.opened = nil
	}
	s.nodes.compareOpen = false
	s.nodes.comparePickerOpen = false
	s.reportReturnSweepID = ""
	s.historyDetailPath = ""
	s.closeOpenedReport()
	s.selected = "reports"
	_, _, remoteRef := remoteReportReferenceParts(reference)

	if s.preview != nil || (s.win == nil && s.updateWindow == nil) {
		index, e := s.readReport(reference)
		if s.preview == nil && s.service != nil && !remoteRef && reference != "" && !s.hasCachedReportExclusivity(reference) {
			s.storeReportExclusivity(reference, s.service.ReportExclusivity(reference))
		}
		s.openedReport = &reportViewState{reference: reference, index: index, failure: e, run: clampReportRunIndex(index, runIndex)}
		return
	}

	if s.service != nil && !remoteRef {
		if cached, ok := s.service.CachedReportIndex(reference); ok {
			s.openedReport = &reportViewState{reference: reference, index: cached, run: clampReportRunIndex(cached, runIndex)}
			if reference != "" && !s.hasCachedReportExclusivity(reference) {
				svc := s.service
				go func() {
					excl := svc.ReportExclusivity(reference)
					s.updateView(func() { s.storeReportExclusivity(reference, excl) })
				}()
			}
			return
		}
	}

	s.reportLoadSeq++
	seq := s.reportLoadSeq
	s.openedReport = &reportViewState{reference: reference, loading: true, loadSeq: seq, run: max(0, runIndex)}
	needExcl := s.service != nil && !remoteRef && reference != "" && !s.hasCachedReportExclusivity(reference)
	svc := s.service
	go func() {
		index, e := s.readReport(reference)
		var excl string
		if needExcl && svc != nil {
			excl = svc.ReportExclusivity(reference)
		}
		s.updateView(func() {
			if excl != "" {
				s.storeReportExclusivity(reference, excl)
			}
			if s.openedReport == nil || s.openedReport.loadSeq != seq {
				return
			}
			s.openedReport.loading = false
			s.openedReport.index = index
			s.openedReport.failure = e
			s.openedReport.run = clampReportRunIndex(index, s.openedReport.run)
		})
	}()
}

func (s *viewState) reportView(c *ui.Context) {
	report := s.openedReport
	if report == nil {
		return
	}
	id := displayName(report.reference)
	if report.loading {
		host := ui.Column(c.Key("report-loading-" + report.reference)).FillWidth().MinHeight(360).
			Gap(tokens(c).Density.Section).Transition(sizeHeightTransition(c))
		show := delayedVisible(c, host, "report-load", true)
		host.Children(func() {
			if show {
				pageLoadingSkeleton(c)
			}
		})
		return
	}
	if report.failure != nil {
		errorRecoveryBanner(c, report.failure, func() {
			refreshIconButton(c, tr(c, "reports.detail.retry_read"), false).OnClick(func() {
				s.retryOpenedReport()
			})
		})
		return
	}
	if len(report.index.Runs) == 0 {
		emptyGuideCard(c, emptyGuideOptions{
			Icon:    remixicon.FileText,
			Title:   tr(c, "reports.detail.empty_runs"),
			Surface: emptyCard,
		})
		return
	}
	report.run = clampReportRunIndex(report.index, report.run)
	run := report.index.Runs[report.run]
	var facets reportBatchFacets
	if len(report.index.Runs) > 1 {
		facets = analyzeReportBatch(report.index.Runs)
	}
	sweepID := s.findSweepIDForOpenedReport()
	t := tokens(c)
	iconR := concentricRadius(t.Radius.Surface, t.Card.Padding)
	engineName := reportRunEngine(run)
	applyMaterial(c, ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Stack).
		Padding(t.Card.Padding), materialCard).Children(func() {
		modelIconBox(c, s.modelIconHint(reportModel(run)), 38, iconR)
		ui.Column(c).Grow(1).MinWidth(220).Gap(t.Density.Tight).Children(func() {
			ui.Row(c).Wrap().AlignItems(ui.Center).Gap(t.Density.Row).MinHeight(badgeRowMinHeight(c)).Children(func() {
				if run.Facets.BundleLabel != "" {
					inlineBadge(c, reportText(run.Facets.BundleLabel), stateNeutral, badgeOptions{Size: sizeSM, Style: badgeOutline})
				}
				if engineName != "" {
					s.enginePill(c, engineName)
				}
				computeBackendBadge(c, run.Profile.Engine.Backend)
				if run.Summary.StopReason != "" {
					inlineBadge(c, stopReasonLabelFor(c, run.Summary.StopReason), stopReasonStateKind(run.Summary.StopReason), badgeOptions{Size: sizeSM, Style: badgeDot})
				}
				if run.Diagnostic {
					inlineBadge(c, tr(c, "reports.detail.diagnostic_badge"), stateWarning, badgeOptions{Size: sizeSM, Style: badgeSoft})
				}
				if sweepID != "" {
					if sweepHistoryBadgeClicked(c, "report-detail-sweep-"+report.reference) {
						s.openSweepFromReports(sweepID, report.reference)
						return
					}
				}
				exclusivityBadge(c, s.reportExclusivity(report.reference))
			})
			metaParts := []string{id}
			if len(report.index.Runs) == 1 {
				if rid := strings.TrimSpace(run.Source.RunID); rid != "" && rid != id {
					metaParts = append(metaParts, rid)
				}
			}
			if cpu := strings.TrimSpace(emptyText(run.Profile.Machine.CPU)); cpu != "" {
				metaParts = append(metaParts, cpu)
			}
			ui.Text(c, strings.Join(metaParts, " · ")).
				FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).SingleLine().Selectable()
		})
		if len(report.index.Runs) > 1 {
			report.runPicker(c, facets)
		}
	})
	if s.openedReport == nil {
		return
	}
	if len(report.index.Runs) > 1 {
		report.batchOverviewView(c, facets)
		run = report.index.Runs[report.run]
		sweepID = s.findSweepIDForOpenedReport()
	}
	reportMetrics(c, run)
	s.reportSVGSection(c, report, run)
	reportTelemetryBand(c, run)
	report.categoryView(c, run)
	reportSummaryGrid(c,
		func(c *ui.Context) { reportProfileView(c, run) },
		func(c *ui.Context) { s.reportSourceView(c, report, run, sweepID) },
	)
	if s.openedReport == nil {
		return
	}
	report.requestView(c, run)
	s.reportCaseDrawer(c, report, run)
}

func reportSectionCard(c *ui.Context, icon func() *ui.SVG, title string, trailing func(), body func()) {
	t := tokens(c)
	applyMaterial(c, ui.Column(c).FillWidth().MinWidth(0).Gap(t.Density.CardGap).Padding(t.Card.Padding), materialCard).Children(func() {
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			if icon != nil {
				components.Icon(c, icon).Size(15, 15).TextColor(t.Color.FgSecondary).Shrink(0)
			}
			heading(c, title, 2)
			if trailing != nil {
				ui.Box(c).Grow(1)
				trailing()
			}
		})
		if body != nil {
			body()
		}
	})
}

func reportKVRow(c *ui.Context, label, value string, tabular, muted, emphasize bool) {
	reportKVRowWithIcon(c, label, value, tabular, muted, emphasize, nil)
}

func reportKVRowWithIcon(c *ui.Context, label, value string, tabular, muted, emphasize bool, icon func()) {
	t := tokens(c)
	ariaLabel := trf(c, "device.row.aria_label", "label", label, "value", value)
	valColor := t.Color.FgPrimary
	if muted || value == "" || value == "—" {
		valColor = t.Color.FgTertiary
	}
	renderText := func() {
		el := ui.Text(c, value).TextColor(valColor).Selectable().Label(ariaLabel)
		if tabular {
			el.FontFeatures("tnum")
		}
		if emphasize && !muted && value != "—" {
			el.Bold()
		}
	}
	renderVal := func() {
		if icon == nil {
			renderText()
			return
		}
		ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Tight + 2).Children(func() {
			icon()
			renderText()
		})
	}
	if compactLayout(c) {
		ui.Column(c).FillWidth().Gap(2).Padding(t.Density.Tight, 0).Children(func() {
			ui.Text(c, label).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
			renderVal()
		})
		return
	}
	ui.Row(c).FillWidth().AlignItems(ui.Start).Gap(t.Density.Stack).Padding(t.Density.Tight+1, 0).Children(func() {
		ui.Box(c).Width(c.Theme().Rem(9)).Shrink(0).Padding(1, 0, 0, 0).Children(func() {
			ui.Text(c, label).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
		})
		ui.Box(c).Grow(1).MinWidth(0).Children(renderVal)
	})
}

func reportKVDivider(c *ui.Context) {
	ui.Box(c).FillWidth().Height(1).Background(tokens(c).Color.BorderSubtle)
}

func stopReasonStateKind(raw string) stateKind {
	switch raw {
	case "plan_finished", "completed":
		return stateSuccess
	case "run_in_progress":
		return stateActive
	case "user_cancelled", "cancelled", "interrupted_checkpoint", "diagnostic_run_not_formal", "unscorable_case", "service_stop_unconfirmed":
		return stateWarning
	default:
		return stateNeutral
	}
}

func reportSummaryGrid(c *ui.Context, cards ...func(*ui.Context)) {
	if compactLayout(c) {
		for _, build := range cards {
			build(c)
		}
		return
	}
	ui.Grid(c).Columns(2).Gap(tokens(c).Density.Stack).Children(func() {
		for _, build := range cards {
			build(c)
		}
	})
}

func stopReasonLabel(raw string) string {
	return stopReasonLabelFor(nil, raw)
}

func stopReasonLabelFor(c *ui.Context, raw string) string {
	switch raw {
	case "":
		return "—"
	case "plan_finished", "completed":
		return tr(c, "reports.stop_reason.completed")
	case "user_cancelled", "cancelled":
		return tr(c, "reports.stop_reason.user_cancelled")
	case "run_in_progress":
		return tr(c, "reports.stop_reason.run_in_progress")
	case "interrupted_checkpoint":
		return tr(c, "reports.stop_reason.interrupted_checkpoint")
	case "diagnostic_run_not_formal":
		return tr(c, "reports.stop_reason.diagnostic_run_not_formal")
	case "check_only_no_formal_cases":
		return tr(c, "reports.stop_reason.check_only_no_formal_cases")
	case "unscorable_case":
		return tr(c, "reports.stop_reason.unscorable_case")
	case "service_stop_unconfirmed":
		return tr(c, "reports.stop_reason.service_stop_unconfirmed")
	default:
		return raw
	}
}

func reportModel(run core.ReportRun) string {
	if run.Profile.Title != nil && *run.Profile.Title != "" {
		return displayValue(*run.Profile.Title)
	}
	return reportText(run.Model)
}

func reportProfileView(c *ui.Context, run core.ReportRun) {
	reportSectionCard(c, remixicon.Cpu, tr(c, "reports.detail.profile.title"), nil, func() {
		ui.Column(c).FillWidth().Gap(0).Children(func() {
			reportKVRow(c, tr(c, "reports.detail.profile.model"), reportModel(run), false, false, true)
			reportKVDivider(c)
			engine := reportRunEngine(run)
			if engine == "" {
				if run.Profile.Engine.Adapter == "local_openai_v1" {
					engine = tr(c, "reports.detail.profile.openai_compatible")
				} else {
					engine = run.Profile.Engine.Adapter
				}
			}
			backend := core.ComputeBackendLabel(run.Profile.Engine.Backend)
			if backend == "" {
				backend = strings.ToUpper(run.Profile.Engine.Backend)
			}
			engineVal := reportText(engine) + " · " + reportText(backend)
			if run.Threads != nil {
				engineVal = trf(c, "reports.detail.profile.engine_value", "engine", reportText(engine), "backend", reportText(backend), "threads", reportNumber(run.Threads))
			}
			t := tokens(c)
			var engIcon func()
			if strings.TrimSpace(engine) != "" {
				engName := engine
				engBackend := run.Profile.Engine.Backend
				engIcon = func() {
					renderBrandEngineIcon(c, engName, 14, t.Color.FgPrimary)
					renderBrandBackendIcon(c, engBackend, 13, t.Color.FgPrimary)
				}
			}
			reportKVRowWithIcon(c, tr(c, "reports.detail.profile.engine"), engineVal, true, false, false, engIcon)
			if run.ContextSize != nil && *run.ContextSize > 0 {
				reportKVDivider(c)
				reportKVRow(c, tr(c, "reports.detail.profile.context"), formatContextTokens(*run.ContextSize), true, false, false)
			}
			reportKVDivider(c)
			machine := run.Profile.Machine
			var machineIcon func()
			if cpuName := emptyText(machine.CPU); cpuName != "" {
				if svg, _ := resolveBrandHardwareIcon(cpuName); svg != nil {
					machineIcon = func() { renderBrandHardwareIcon(c, cpuName, 14, remixicon.Cpu, t.Color.FgPrimary) }
				}
			}
			reportKVRowWithIcon(c, tr(c, "reports.detail.profile.machine"), trf(c, "reports.detail.profile.machine_value", "cpu", reportText(emptyText(machine.CPU)), "cores", reportNumber(machine.LogicalCPUs), "memory", reportScaled(machine.MemoryTotalBytes, 1<<30, "GiB")), true, false, false, machineIcon)
			reportKVDivider(c)
			reportKVRow(c, tr(c, "reports.detail.profile.bundle"), reportText(run.Facets.BundleLabel), false, run.Facets.BundleLabel == "", false)
		})
	})
}

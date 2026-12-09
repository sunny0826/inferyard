package pages

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	remixicon "inferyard/studio/internal/icons/kubai"
	"inferyard/studio/internal/l10n"
)

const (
	reportsTabList = iota
	reportsTabSpeed
	reportsTabSweeps
)

type reportsListUIState struct {
	query, sourceFilter string
}

func (s *viewState) reportsView(c *ui.Context) {
	switch {
	case s.nodes.compareOpen:
		s.reportCompareView(c)
		return
	case s.speed != nil && s.speed.opened != nil:
		s.speedResultView(c)
		return
	case s.openedReport != nil:
		s.reportView(c)
		return
	}
	if s.reportsTab < reportsTabList || s.reportsTab > reportsTabSweeps {
		s.reportsTab = reportsTabList
	}
	t := tokens(c)
	ui.Column(c.Key("reports-tabs")).FillWidth().Gap(t.Density.Stack).Children(func() {
		s.pageUnderlineTabs(c, &s.reportsTab, tr(c, "reports.tab.reports"), tr(c, "common.context_speed"), tr(c, "sweep.tab"))
		tabPanel(c, "reports", s.reportsTab, t.Density.Stack, func() {
			switch s.reportsTab {
			case reportsTabSpeed:
				s.speedReportsTabView(c)
			case reportsTabSweeps:
				s.sweepsReportsTabView(c)
			default:
				s.reportsTableView(c)
			}
		})
	})
	s.reportSourcesDialog(c)
	s.reportComparePicker(c)
}

func (s *viewState) speedReportsTabView(c *ui.Context) {
	if s.speed == nil || len(s.speed.history) == 0 {
		emptyGuideCard(c, emptyGuideOptions{
			Icon: remixicon.Gauge, Title: tr(c, "common.context_speed"),
			Description: tr(c, "reports.speed.empty_description"), Surface: emptyCard,
		})
		return
	}
	s.speedHistoryView(c)
}

func (s *viewState) reportSourcesDialog(c *ui.Context) {
	dirty := s.reportDialogOpen && s.reportChoices.Len() > 0
	c.Key("report-sources-drawer")
	drawerTitle := tr(c, "reports.action.create_from_history")
	drawer(c, &s.reportDialogOpen, drawerOptions{
		Label: drawerTitle, Title: drawerTitle, Width: c.Theme().Space(140),
		GuardClose: dirty, SuspendDismiss: s.reportDiscardConfirm,
		OnCloseAttempt: func() { s.reportDiscardConfirm = true },
	}, func(panel ui.Element) {
		t := tokens(c)
		ui.Column(c).FillWidth().Grow(1).MinHeight(0).Gap(t.Density.Stack).Children(func() {
			secondaryCaption(c, tr(c, "reports.dialog.select_runs"))
			runs := s.historyRuns()
			switch {
			case s.historyError != nil:
				renderErr := func() {
					errorRecoveryBanner(c, s.historyError, func() {
						refreshIconButton(c, tr(c, "reports.dialog.retry_load"), false).OnClick(s.refreshAction)
					})
				}
				if len(runs) == 0 {
					ui.Column(c).FillWidth().Grow(1).MinHeight(220).Children(renderErr)
				} else {
					renderErr()
				}
			case !s.loaded || s.hydrating:
				row := ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row)
				if len(runs) == 0 {
					row.Grow(1).MinHeight(220).Justify(ui.Center)
				}
				row.Children(func() {
					activitySpinner(c, tr(c, "reports.dialog.loading"))
					secondaryCaption(c, tr(c, "reports.dialog.loading"))
				})
			case len(runs) == 0:
				ui.Column(c).FillWidth().Grow(1).MinHeight(220).Justify(ui.Center).Children(func() {
					emptyGuideCard(c, emptyGuideOptions{
						Icon: remixicon.FileText, Title: tr(c, "reports.dialog.empty"), Surface: emptySunken,
						Action: func() {
							primaryButton(c, tr(c, "shell.nav.new_task")).OnClick(func() {
								s.reportDialogOpen = false
								s.newBenchmark()
							})
						},
					})
				})
			}
			known := map[any]bool{}
			for _, r := range runs {
				known[r.Path] = true
			}
			for path := range s.reportChoices.All() {
				if !known[path] {
					s.reportChoices.Remove(path)
				}
			}
			if len(runs) > 0 {
				itemRadius := concentricRadius(t.Radius.Inset, t.Density.Tight)
				srcWrap := ui.Column(c.Key("report-sources-wrap")).FillWidth().Grow(1).MinHeight(220).Gap(t.Density.Tight)
				srcSearch := ui.Local(srcWrap, "report-sources-search", func() selectSearchState { return selectSearchState{} })
				srcWrap.Children(func() {
					multiSelectFilterToolbar(c, "report-sources-bar", tr(c, "reports.dialog.sources_list_aria"), &srcSearch.query, len(runs),
						s.reportChoices.Len() >= min(len(runs), 100), s.reportChoices.Len() == 0,
						func() {
							for _, r := range runs {
								if s.reportChoices.Len() >= 100 {
									break
								}
								if selectQueryMatches(srcSearch.query, historySourceTitle(r), historySourceMeta(r)) {
									s.reportChoices.Add(r.Path)
								}
							}
						},
						func() { s.reportChoices.Clear() },
					)
					matched := 0
					applyMaterial(c, ui.Scroll(c.Key("report-sources")).FillWidth().Grow(1).MinHeight(200), materialSunken).
						Label(tr(c, "reports.dialog.sources_list_aria")).Children(func() {
						ui.Column(c).FillWidth().Gap(t.Density.Tight).Padding(t.Density.Row).Children(func() {
							for _, r := range runs {
								primary, meta := historySourceTitle(r), historySourceMeta(r)
								if !selectQueryMatches(srcSearch.query, primary, meta) {
									continue
								}
								matched++
								checked := s.reportChoices.Has(r.Path)
								row := ui.Column(c.Key(r.Path)).FillWidth().MinWidth(0).Gap(2).Padding(t.Density.Row, t.Density.Stack).Radius(itemRadius)
								if checked {
									row.Background(t.Color.AccentSelection)
								} else if row.Hovered() {
									row.Background(t.Color.SurfaceHover)
								}
								setChoice := func(on bool) {
									if on {
										s.reportChoices.Add(r.Path)
									} else {
										s.reportChoices.Remove(r.Path)
									}
								}
								var cbChanged bool
								row.Children(func() {
									if components.Checkbox(c, &checked, primary).Disabled(s.busy).Changed() {
										cbChanged = true
										setChoice(checked)
									}
									captionNum(c, meta).MinWidth(0)
								})
								if !s.busy && !cbChanged && row.Clicked() {
									setChoice(!checked)
								}
							}
							if matched == 0 {
								studioSelectNoMatch(c, srcSearch.query, len(runs))
							}
						})
					})
				})
			}
			count := s.reportChoices.Len()
			createReason := pick(count < 1 || count > 100, tr(c, "reports.dialog.selection_range_hint"), "")
			cardDivider(c)
			hWrapCenter(c, t.Density.Row, func() {
				ui.Text(c, trf(c, "reports.dialog.selected_count", "count", count)).FontSize(t.Type.Caption).FontFeatures("tnum").
					TextColor(pick(count > 100, t.Color.Danger.Fg, t.Color.FgSecondary)).Grow(1)
				button(c, tr(c, "common.close")).OnClick(func() {
					if s.reportChoices.Len() > 0 {
						s.reportDiscardConfirm = true
					} else {
						s.reportDialogOpen = false
					}
				})
				withDisabledTooltip(c, createReason, func() ui.Element {
					return primaryActionButton(c, tr(c, "reports.dialog.create"), s.actionBusy("create-report")).Disabled(s.busy || count < 1 || count > 100).OnClick(func() {
						var paths []string
						for _, r := range runs {
							if s.reportChoices.Has(r.Path) {
								paths = append(paths, r.Path)
							}
						}
						s.reportDialogOpen = false
						s.createReportFromPaths(c, paths)
					})
				})
			}).FillWidth()
		})
	})
	if confirmAlertDialog(c, &s.reportDiscardConfirm, tr(c, "reports.dialog.discard_aria"), tr(c, "reports.dialog.discard_title"), tr(c, "reports.dialog.discard_message"), tr(c, "reports.dialog.discard_confirm"), tr(c, "reports.dialog.discard_cancel"), false) == components.DialogConfirmed {
		s.reportChoices.Clear()
		s.reportDialogOpen = false
	}
}

func historySourceTitle(r core.RunSummary) string {
	return strings.Join(appendNonEmpty([]string{displayValue(historyModel(r))}, core.ReportEngineDisplay(core.ReportEngine{BinaryPath: r.Engine, Family: r.EngineFamily})), " · ")
}

func historySourceMeta(r core.RunSummary) string {
	parts := []string{historyBundleDisplay(r), runScore(r)}
	if started := historyStarted(r); started != "" && started != "—" {
		parts = append(parts, started)
	} else if ts := shortRunIDTime(r.RunId); ts != "" {
		parts = append(parts, ts)
	}
	return strings.Join(parts, " · ")
}

func (s *viewState) matchReportRunAssets(ref string, run core.ReportRun) (nodeID, modelName, engineName string, ok bool) {
	targetNode := core.LocalNodeID
	if nID, _, isRemote := remoteReportReferenceParts(ref); isRemote {
		targetNode = nID
	}
	reg := s.registry
	if targetNode != core.LocalNodeID {
		node, found := s.findNode(targetNode)
		if !found || !node.Online {
			return "", "", "", false
		}
		reg = core.ProjectNodeRegistry(node)
	}
	wantModel := strings.TrimSpace(run.Model)
	if wantModel == "" {
		return "", "", "", false
	}
	wantNorm, matchedModel := normalizeMatchToken(wantModel), ""
	for _, m := range reg.Models {
		if m.Available && (strings.EqualFold(m.Name, wantModel) || strings.EqualFold(modelLabel(m), wantModel) || (wantNorm != "" && normalizeMatchToken(m.Name) == wantNorm)) {
			matchedModel = m.Name
			break
		}
	}
	if matchedModel == "" {
		return "", "", "", false
	}
	wantEngine, wantFamily, wantBin := strings.TrimSpace(core.ReportEngineDisplay(run.Profile.Engine)), strings.TrimSpace(emptyText(run.Profile.Engine.Family)), strings.TrimSpace(emptyText(run.Profile.Engine.BinaryPath))
	matchedEngine := ""
	for _, eng := range reg.Engines {
		if (wantBin != "" && cleanMatchPath(eng.Path) == cleanMatchPath(wantBin)) || (wantEngine != "" && strings.EqualFold(eng.Name, wantEngine)) {
			matchedEngine = eng.Name
			break
		}
		if matchedEngine == "" && wantFamily != "" && strings.EqualFold(eng.Family, wantFamily) {
			matchedEngine = eng.Name
		}
	}
	if matchedEngine == "" && len(reg.Engines) > 0 {
		matchedEngine = reg.Engines[0].Name
	}
	if matchedEngine == "" {
		return "", "", "", false
	}
	return targetNode, matchedModel, matchedEngine, true
}

func (s *viewState) canRunReportRun(ref string, run core.ReportRun) bool {
	_, _, _, ok := s.matchReportRunAssets(ref, run)
	return ok
}

func (s *viewState) openServiceParamsFromReportRun(ref string, run core.ReportRun) {
	nodeID, modelName, engineName, ok := s.matchReportRunAssets(ref, run)
	if !ok {
		return
	}
	if nodeID != "" && nodeID != s.activeNodeID() {
		s.selectViewNode(nodeID)
	}
	ctxSize := int64(8192)
	if run.ContextSize != nil && *run.ContextSize > 0 {
		ctxSize = *run.ContextSize
	}
	s.navigateTo("services", "")
	s.openServiceParamsDrawerForPreset(core.ServicePreset{Model: modelName, Engine: engineName, ContextSize: ctxSize})
}

func (s *viewState) unifiedReportTableRowWithSweep(c *ui.Context, report core.UnifiedReportSummary, multiSource bool, sweepID string, layout reportTableLayout) {
	modelHint := ""
	if !report.Unreadable {
		modelHint = s.modelIconHint(reportHeadingFor(c, report.ReportSummary))
		if len(report.RunSummaries) > 0 {
			modelHint += " " + s.modelIconHint(reportText(report.RunSummaries[0].Model))
		}
	}
	exclusivity := pick(report.IsRemote, report.Exclusivity, s.reportExclusivity(report.ReportId))
	cardKey := "unified-report-" + report.ReportRef
	renderReportTableRow(c, reportTableRowSpec{
		report: report.ReportSummary, rowKey: cardKey, modelHint: modelHint, exclusivity: exclusivity,
		sweepID: sweepID, showSource: report.IsRemote || multiSource, isRemote: report.IsRemote,
		sourceName: unifiedReportNodeName(c, report), sourceOnline: report.SourceOnline, verifiedFromRaw: report.VerifiedFromRaw,
		extraActions: func() {
			if sweepID != "" {
				outlineIconButton(c, remixicon.SlidersHorizontal, tr(c, "sweep.history.open_batch")).AlignSelf(ui.Center).
					Label(trf(c, "reports.list.open_batch_aria", "id", report.ReportId)).OnClick(func() { s.openSweepFromReports(sweepID, "") })
			}
			if !report.IsRemote || !report.SourceOnline {
				return
			}
			outlineIconButton(c, remixicon.Play, tr(c, "nodes.reports.resume")).AlignSelf(ui.Center).Disabled(s.busy || !report.CanResume).OnClick(func() { s.runRemoteReport(report, "resume") })
			outlineIconButton(c, remixicon.RotateCw, tr(c, "nodes.reports.rerun")).AlignSelf(ui.Center).Disabled(s.busy || !report.CanRerun).OnClick(func() { s.runRemoteReport(report, "rerun") })
		},
		open: func() { s.openReport(report.ReportRef) }, openRun: func(runIdx int) { s.openReportAtRun(report.ReportRef, runIdx) },
		expanded:       s.expandedReportCards[cardKey],
		toggleExpanded: func() { setMap(&s.expandedReportCards, cardKey, !s.expandedReportCards[cardKey]) },
	}, layout)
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
		if _, err := run(s.nodeContext()); err != nil {
			return "", err
		}
		return l10n.TR(pick(action == "resume", "nodes.reports.resumed", "nodes.reports.rerunning")), nil
	})
}

func (s *viewState) openReportComparePicker() {
	reports := s.reportSummaries()
	if len(reports) < 2 {
		return
	}
	hasRef := func(ref string) bool {
		return slices.ContainsFunc(reports, func(r core.UnifiedReportSummary) bool { return r.ReportRef == ref })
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
			vStack(c, t.Density.CardGap, func() {
				heading(c, tr(c, "nodes.compare.title"), 2)
				s.reportRefSelect(c, "compare-left-select", tr(c, "nodes.compare.left"), &s.nodes.compareLeftRef, s.nodes.compareRightRef)
				s.reportRefSelect(c, "compare-right-select", tr(c, "nodes.compare.right"), &s.nodes.compareRightRef, s.nodes.compareLeftRef)
				compareBlocked := s.nodes.compareLeftRef == "" || s.nodes.compareRightRef == "" || s.nodes.compareLeftRef == s.nodes.compareRightRef
				cardDivider(c)
				dialogActionsRow(c, func() {
					button(c, tr(c, "common.cancel")).OnClick(func() { s.nodes.comparePickerOpen = false })
					withDisabledTooltip(c, pick(compareBlocked, tr(c, "nodes.compare.same_report_disabled"), ""), func() ui.Element {
						return primaryButton(c, tr(c, "nodes.compare.run")).Disabled(compareBlocked).OnClick(s.loadReportComparison)
					})
				})
			})
		})
	})
}

func (s *viewState) reportRefSelect(c *ui.Context, key, label string, selected *string, excludeRef string) {
	reports := s.reportSummaries()
	opts := make([]components.NativeSelectOption[string], 0, len(reports))
	for _, report := range reports {
		ref := report.ReportRef
		opts = append(opts, components.NativeSelectOption[string]{
			Value: ref, Label: s.comparisonReportNameFor(c, ref),
			Disabled: excludeRef != "" && ref == excludeRef && ref != *selected,
		})
	}
	studioSelectField(c, key, label, "", selected, opts, false)
}

func unifiedReportNodeName(c *ui.Context, report core.UnifiedReportSummary) string {
	nodeName := strings.TrimSpace(report.NodeName)
	if !report.IsRemote && (nodeName == "" || nodeName == core.LocalNodeID) {
		return tr(c, "nodes.role.local")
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
	return cmp.Or(nodeID, "")
}

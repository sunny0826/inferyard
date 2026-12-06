package pages

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
)

const (
	reportsTabList = iota
	reportsTabSpeed
	reportsTabSweeps
)

type reportsListUIState struct {
	query        string
	sourceFilter string
}

func (s *viewState) reportsView(c *ui.Context) {
	if s.nodes.compareOpen {
		s.reportCompareView(c)
		return
	}
	if s.speed != nil && s.speed.opened != nil {
		s.speedResultView(c)
		return
	}
	if s.openedReport != nil {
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
			Icon:        remixicon.Gauge,
			Title:       tr(c, "common.context_speed"),
			Description: tr(c, "reports.speed.empty_description"),
			Surface:     emptyCard,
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
		Label:          drawerTitle,
		Title:          drawerTitle,
		Width:          c.Theme().Space(140),
		GuardClose:     dirty,
		SuspendDismiss: s.reportDiscardConfirm,
		OnCloseAttempt: func() { s.reportDiscardConfirm = true },
	}, func(panel ui.Element) {
		t := tokens(c)
		ui.Column(c).FillWidth().Grow(1).MinHeight(0).Gap(t.Density.Stack).Children(func() {
			ui.Text(c, tr(c, "reports.dialog.select_runs")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
			runs := s.historyRuns()
			if s.historyError != nil {
				if len(runs) == 0 {
					ui.Column(c).FillWidth().Grow(1).MinHeight(220).Children(func() {
						errorRecoveryBanner(c, s.historyError, func() {
							refreshIconButton(c, tr(c, "reports.dialog.retry_load"), false).OnClick(s.refreshAction)
						})
					})
				} else {
					errorRecoveryBanner(c, s.historyError, func() {
						refreshIconButton(c, tr(c, "reports.dialog.retry_load"), false).OnClick(s.refreshAction)
					})
				}
			} else if !s.loaded || s.hydrating {
				row := ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row)
				if len(runs) == 0 {
					row.Grow(1).MinHeight(220).Justify(ui.Center)
				}
				row.Children(func() {
					activitySpinner(c, tr(c, "reports.dialog.loading"))
					ui.Text(c, tr(c, "reports.dialog.loading")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
				})
			} else if len(runs) == 0 {
				ui.Column(c).FillWidth().Grow(1).MinHeight(220).Justify(ui.Center).Children(func() {
					emptyGuideCard(c, emptyGuideOptions{
						Icon:    remixicon.FileText,
						Title:   tr(c, "reports.dialog.empty"),
						Surface: emptySunken,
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
								r := r
								primary := historySourceTitle(r)
								meta := historySourceMeta(r)
								if !selectQueryMatches(srcSearch.query, primary, meta) {
									continue
								}
								matched++
								checked := s.reportChoices.Has(r.Path)
								row := ui.Column(c.Key(r.Path)).FillWidth().Gap(2).
									Padding(t.Density.Row, t.Density.Stack).Radius(itemRadius)
								if checked {
									row.Background(t.Color.AccentSelection)
								} else if row.Hovered() {
									row.Background(t.Color.SurfaceHover)
								}
								var cbChanged bool
								row.Children(func() {
									if components.Checkbox(c, &checked, primary).Disabled(s.busy).Changed() {
										cbChanged = true
										if checked {
											s.reportChoices.Add(r.Path)
										} else {
											s.reportChoices.Remove(r.Path)
										}
									}
									ui.Text(c, meta).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).SingleLine()
								})
								if !s.busy && !cbChanged && row.Clicked() {
									if checked {
										s.reportChoices.Remove(r.Path)
									} else {
										s.reportChoices.Add(r.Path)
									}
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
			createReason := ""
			if count < 1 || count > 100 {
				createReason = tr(c, "reports.dialog.selection_range_hint")
			}
			cardDivider(c)
			ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				countColor := t.Color.FgSecondary
				if count > 100 {
					countColor = t.Color.Danger.Fg
				}
				ui.Text(c, trf(c, "reports.dialog.selected_count", "count", count)).
					FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(countColor).Grow(1)
				if button(c, tr(c, "common.close")).Clicked() {
					if s.reportChoices.Len() > 0 {
						s.reportDiscardConfirm = true
					} else {
						s.reportDialogOpen = false
					}
				}
				withDisabledTooltip(c, createReason, func() ui.Element {
					btn := primaryActionButton(c, tr(c, "reports.dialog.create"), s.actionBusy("create-report")).Disabled(s.busy || count < 1 || count > 100)
					if btn.Clicked() {
						paths := []string{}
						for _, r := range runs {
							if s.reportChoices.Has(r.Path) {
								paths = append(paths, r.Path)
							}
						}
						s.reportDialogOpen = false
						s.createReportFromPaths(c, paths)
					}
					return btn
				})
			})
		})
	})
	if confirmAlertDialog(c, &s.reportDiscardConfirm, tr(c, "reports.dialog.discard_aria"), tr(c, "reports.dialog.discard_title"), tr(c, "reports.dialog.discard_message"), tr(c, "reports.dialog.discard_confirm"), tr(c, "reports.dialog.discard_cancel"), false) == components.DialogConfirmed {
		s.reportChoices.Clear()
		s.reportDialogOpen = false
	}
}

func historySourceTitle(r core.RunSummary) string {
	model := displayValue(historyModel(r))
	eng := core.ReportEngineDisplay(core.ReportEngine{BinaryPath: r.Engine, Family: r.EngineFamily})
	if eng != "" {
		return model + " · " + eng
	}
	return model
}

func historySourceMeta(r core.RunSummary) string {
	parts := []string{historyBundleDisplay(r), runScore(r)}
	started := historyStarted(r)
	if started != "" && started != "—" {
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
	wantNorm := normalizeMatchToken(wantModel)
	matchedModel := ""
	for _, m := range reg.Models {
		if m.Available && (strings.EqualFold(m.Name, wantModel) || strings.EqualFold(modelLabel(m), wantModel) || (wantNorm != "" && normalizeMatchToken(m.Name) == wantNorm)) {
			matchedModel = m.Name
			break
		}
	}
	if matchedModel == "" {
		return "", "", "", false
	}

	wantEngine := strings.TrimSpace(core.ReportEngineDisplay(run.Profile.Engine))
	wantFamily := strings.TrimSpace(emptyText(run.Profile.Engine.Family))
	wantBin := strings.TrimSpace(emptyText(run.Profile.Engine.BinaryPath))
	matchedEngine := ""
	for _, eng := range reg.Engines {
		if wantBin != "" && cleanMatchPath(eng.Path) == cleanMatchPath(wantBin) {
			matchedEngine = eng.Name
			break
		}
		if wantEngine != "" && strings.EqualFold(eng.Name, wantEngine) {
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

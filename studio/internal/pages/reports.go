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
		s.pageUnderlineTabs(c, &s.reportsTab, tr(c, "reports.tab.reports"), tr(c, "reports.tab.context_speed"), tr(c, "sweep.tab"))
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
			Title:       tr(c, "reports.tab.context_speed"),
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
							primaryButton(c, tr(c, "reports.action.new_task")).OnClick(func() {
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
				applyMaterial(c, ui.Scroll(c.Key("report-sources")).FillWidth().Grow(1).MinHeight(220), materialSunken).
					Label(tr(c, "reports.dialog.sources_list_aria")).Children(func() {
					ui.Column(c).FillWidth().Gap(t.Density.Tight).Padding(t.Density.Row).Children(func() {
						for _, r := range runs {
							r := r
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
								primary := historySourceTitle(r)
								if components.Checkbox(c, &checked, primary).Disabled(s.busy).Changed() {
									cbChanged = true
									if checked {
										s.reportChoices.Add(r.Path)
									} else {
										s.reportChoices.Remove(r.Path)
									}
								}
								meta := historySourceMeta(r)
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
					})
				})
			}
			count := s.reportChoices.Len()
			ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
			ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				ui.Text(c, trf(c, "reports.dialog.selected_count", "count", count)).
					FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).Grow(1)
				if button(c, tr(c, "reports.dialog.close")).Clicked() {
					if s.reportChoices.Len() > 0 {
						s.reportDiscardConfirm = true
					} else {
						s.reportDialogOpen = false
					}
				}
				if primaryActionButton(c, tr(c, "reports.dialog.create"), s.actionBusy("create-report")).Disabled(s.busy || count < 1 || count > 100).Clicked() {
					paths := []string{}
					for _, r := range runs {
						if s.reportChoices.Has(r.Path) {
							paths = append(paths, r.Path)
						}
					}
					s.reportDialogOpen = false
					s.createReportFromPaths(c, paths)
				}
			})
		})
	})
	if studioAlertDialog(c, &s.reportDiscardConfirm, components.AlertDialogOptions{
		DialogOptions: components.DialogOptions{Label: tr(c, "reports.dialog.discard_aria")},
		Title:         tr(c, "reports.dialog.discard_title"),
		Message:       tr(c, "reports.dialog.discard_message"),
		ConfirmLabel:  tr(c, "reports.dialog.discard_confirm"),
		CancelLabel:   tr(c, "reports.dialog.discard_cancel"),
	}) == components.DialogConfirmed {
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

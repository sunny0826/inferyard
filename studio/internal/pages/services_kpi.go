package pages

import (
	"fmt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/dots"
	"inferyard/studio/internal/icons/remixicon"
	"sort"
	"strings"
)

func (s *viewState) renderServicesKPIStrip(c *ui.Context) {
	active := s.activeManagedServices()
	preparing := s.pendingStandalonePreparations()
	isRemote := s.remoteView()

	activeVal := fmt.Sprintf("%d", len(active))
	activeDot := stateNeutral
	activeSub := tr(c, "services.kpi.idle_sub")
	switch {
	case len(active) > 0:
		activeDot = stateSuccess
		activeSub = trf(c, "services.kpi.instances_count", "count", len(active))
	case len(preparing) > 0:
		activeDot = stateActive
		activeSub = tr(c, "sidebar.status.service_starting")
	case !isRemote && (s.hasOrphanService("") || s.engineState.State == "orphaned"):
		activeDot = stateWarning
		activeSub = tr(c, "services.page.summary_orphaned")
	case !isRemote && s.engineState.State == "failed":
		activeDot = stateDanger
		activeSub = tr(c, "services.page.summary_failed")
	}

	mem := s.currentMemorySummary()
	usedVal, usedUnit, usedSub := "—", "", ""
	availVal, availUnit, availSub := "—", "", ""
	var barRatio float64
	showBar := false
	barKind := stateSuccess

	if mem.Known {
		usedVal = fmt.Sprintf("%.1f", mem.UsedGB)
		usedUnit = "GiB"
		if mem.AvailableGB > 0 {
			usedSub = trf(c, "services.kpi.memory_budget_sub", "available", fmt.Sprintf("%.1f", mem.AvailableGB))
			barRatio = mem.UsedGB / mem.AvailableGB
			showBar = true
			if barRatio >= 0.85 {
				barKind = stateWarning
			}
			if barRatio >= 0.98 {
				barKind = stateDanger
			}
		}
		availVal = fmt.Sprintf("%.1f", mem.RemainingGB)
		availUnit = "GiB"
		if mem.TotalGB > 0 {
			availUnit = "GiB " + trf(c, "services.kpi.memory_total_sub", "total", fmt.Sprintf("%.0f", mem.TotalGB))
		}
	} else if snapshot, err := parseDeviceSnapshot(s.activeDevice().Snapshot); snapshot != nil && err == nil {
		hw := snapshot.object("hardware")
		total := deviceBytesFor(c, hw["memory_total_bytes"])
		avail := deviceBytesFor(c, hw["memory_available_bytes"])
		missing := tr(c, "common.unknown")
		if avail != missing {
			availVal = avail
		}
		if total != missing {
			availSub = trf(c, "services.page.summary_memory", "available", avail, "total", total)
		}
	}

	kpiStrip(c, []kpiStripItem{
		{
			Icon:    remixicon.Server,
			Label:   tr(c, "services.kpi.active"),
			Value:   activeVal,
			Sub:     activeSub,
			DotKind: activeDot,
			ShowDot: true,
		},
		{
			Icon:  remixicon.Activity,
			Label: tr(c, "services.kpi.memory_used"),
			Value: usedVal,
			Unit:  usedUnit,
			Sub:   usedSub,
		},
		{
			Icon:     remixicon.Cpu,
			Label:    tr(c, "services.kpi.memory_available"),
			Value:    availVal,
			Unit:     availUnit,
			Sub:      availSub,
			ShowBar:  showBar,
			BarRatio: barRatio,
			BarKind:  barKind,
		},
	})
}

func (s *viewState) servicesSummaryLine(c *ui.Context) string {
	var parts []string
	isRemote := s.remoteView()
	active := s.activeManagedServices()
	preparing := s.pendingStandalonePreparations()
	switch {
	case len(active) > 1:
		parts = append(parts, trf(c, "services.page.summary_running_count", "count", len(active)))
	case len(active) == 1:
		parts = append(parts, tr(c, "services.page.summary_running"))
	case len(preparing) > 0:
		parts = append(parts, tr(c, "sidebar.status.service_starting"))
	case !isRemote && (s.hasOrphanService("") || s.engineState.State == "orphaned"):
		parts = append(parts, tr(c, "services.page.summary_orphaned"))
	case !isRemote && s.engineState.State == "failed":
		parts = append(parts, tr(c, "services.page.summary_failed"))
	default:
		parts = append(parts, tr(c, "services.page.summary_idle"))
	}
	if mem := s.currentMemorySummary(); mem.Known {
		parts = append(parts, trf(c, "services.page.summary_memory_budget",
			"used", fmt.Sprintf("%.1f", mem.UsedGB),
			"remaining", fmt.Sprintf("%.1f", mem.RemainingGB),
		))
	} else if snapshot, err := parseDeviceSnapshot(s.activeDevice().Snapshot); snapshot != nil && err == nil {
		hw := snapshot.object("hardware")
		total := deviceBytesFor(c, hw["memory_total_bytes"])
		avail := deviceBytesFor(c, hw["memory_available_bytes"])
		missing := tr(c, "common.unknown")
		if total != missing && avail != missing {
			parts = append(parts, trf(c, "services.page.summary_memory", "available", avail, "total", total))
		}
	}
	return joinParts(parts)
}

type pendingServicePrep struct {
	model       string
	engine      string
	contextSize int64
}

func (s *viewState) pendingStandalonePreparations() []pendingServicePrep {
	if len(s.standalone.preparing) == 0 {
		return nil
	}
	services := s.effectiveManagedServices()
	var out []pendingServicePrep
	for model, active := range s.standalone.preparing {
		if !active || strings.TrimSpace(model) == "" {
			continue
		}
		modelAsset, hasModel := s.findModelAsset(model)
		attempt := s.standalone.lastParams[model]
		wantID := ""
		if attempt.engine != "" {
			wantID = core.ServiceIDFor(model, attempt.engine)
		}
		alreadyShown := false
		for _, st := range services {
			if wantID != "" && st.ServiceID != "" {
				if st.ServiceID == wantID {
					alreadyShown = true
					break
				}
				continue
			}
			modelMatch := (st.ModelName != "" && st.ModelName == model) || displayName(st.Model) == model ||
				(hasModel && standaloneServiceMatchesModel(st, modelAsset))
			engineMatch := attempt.engine == "" || st.EngineName == "" || st.EngineName == attempt.engine
			if modelMatch && engineMatch {
				alreadyShown = true
				break
			}
		}
		if alreadyShown {
			continue
		}
		out = append(out, pendingServicePrep{
			model:       model,
			engine:      attempt.engine,
			contextSize: attempt.context,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].model < out[j].model
	})
	return out
}

func (s *viewState) renderPreparingServiceCard(c *ui.Context, prep pendingServicePrep) {
	t := tokens(c)
	outerR := t.Radius.Surface
	pad := t.Card.Padding
	innerR := concentricRadius(outerR, pad)
	cardKey := core.ServiceIDFor(prep.model, prep.engine)
	ctxStr := formatContextTokens(prep.contextSize)

	applyMaterial(c, ui.Column(c.Key("preparing-service-card-"+cardKey)).FillWidth().MinHeight(140).Padding(pad).Gap(t.Density.Row), materialCard).Radius(outerR).Children(func() {
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			modelIconBox(c, s.modelIconHint(prep.model), 28, innerR)
			ui.Text(c, prep.model).Bold().FontSize(t.Type.CardTitle).SingleLine()
			if prep.engine != "" {
				s.enginePill(c, prep.engine)
			}
			if ctxStr != "" {
				inlineBadge(c, ctxStr, stateNeutral, badgeOptions{Size: sizeSM, Style: badgeOutline})
			}
			ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
				dotLoader(c, dots.PatternOrbit, 14, t.Color.Active.Solid, "")
				inlineBadge(c, tr(c, "models.serve.badge.preparing"), stateActive, badgeOptions{Size: sizeSM, Style: badgeSoft})
			})
		})
		progressBar(c, -1, tr(c, "sidebar.status.service_starting"))
	})
}

func applyAccentBorderOverlay(el ui.Element, accent ui.Color, radius float32) {
	el.Border(1, accent).DrawOver(func(p *ui.Painter, r ui.Rect) {
		inset := ui.Rect{X: r.X + 0.75, Y: r.Y + 0.75, W: max(0, r.W-1.5), H: max(0, r.H-1.5)}
		p.Stroke(inset, accent, max(0, radius-0.75), 1.5)
	})
}

func serviceStateBadgeMinWidth(c *ui.Context) float32 {
	loc := contextLocale(c)
	return dotBadgeMinWidth(c, c.Theme().Rem(.86), 12+tokens(c).Density.Tight,
		stateLabelFor(loc, "running"), stateLabelFor(loc, "starting"), stateLabelFor(loc, "stopping"),
		stateLabelFor(loc, "orphaned"), stateLabelFor(loc, "stopped"), stateLabelFor(loc, "failed"))
}

type quitServiceDialogState struct {
	open        bool
	quitApp     bool
	appQuitting bool
	bypassClose bool
	closeWindow func()
	quitAppFn   func()
}

func (s *viewState) localStandaloneServices() []core.EngineState {
	var all []core.EngineState
	if len(s.managedServices) > 0 {
		all = s.managedServices
	} else {
		switch s.engineState.State {
		case "starting", "running", "stopping", "orphaned":
			all = []core.EngineState{s.engineState}
		}
	}
	if len(all) == 0 {
		return nil
	}
	out := make([]core.EngineState, 0, len(all))
	for _, st := range all {
		if st.Origin == core.EngineOriginStandalone && (st.State == "running" || st.State == "starting") {
			out = append(out, st)
		}
	}
	return out
}

func (s *viewState) standaloneServiceRunning() bool {
	return len(s.localStandaloneServices()) > 0
}

func (s *viewState) shouldShowQuitServiceDialog() bool {
	if s.quitDialog.bypassClose {
		return false
	}
	if (s.ctx != nil && s.ctx.Err() != nil) || (s.service != nil && s.service.Closing()) {
		return false
	}
	if s.minimizeToTray && !s.trayUnavailable && !s.quitDialog.appQuitting {
		return false
	}
	return s.standaloneServiceRunning()
}

func (s *viewState) handleWindowClose(e *mygo.CloseEvent) {
	if !s.shouldShowQuitServiceDialog() {
		return
	}
	if e != nil {
		e.PreventDefault()
	}
	s.quitDialog.open = true
	s.quitDialog.quitApp = s.quitDialog.appQuitting
	s.restoreAndFocusWindow()
}

func (s *viewState) requestTrayQuit() {
	s.runOnUI(func() {
		if s.service != nil && s.preview == nil {
			s.managedServices = s.service.ManagedServices()
			s.engineState = s.service.Engine()
		}
		if !s.standaloneServiceRunning() {
			s.quitApplication()
			return
		}
		s.quitDialog.open = true
		s.quitDialog.quitApp = true
		s.restoreAndFocusWindow()
	})
}

func (s *viewState) quitApplication() {
	if s.quitDialog.quitAppFn != nil {
		s.quitDialog.quitAppFn()
		return
	}
	mygo.App.Quit()
}

func (s *viewState) confirmQuitWithServicePolicy(keepRunning bool) {
	if s.service != nil {
		s.service.SetKeepServicesOnShutdown(keepRunning)
	}
	quitApp := s.quitDialog.quitApp
	s.quitDialog.open = false
	s.quitDialog.quitApp = false
	s.quitDialog.bypassClose = true
	if quitApp {
		s.quitApplication()
		return
	}
	if s.quitDialog.closeWindow != nil {
		s.quitDialog.closeWindow()
		return
	}
	if s.win != nil {
		s.win.Close()
	}
}

func (s *viewState) quitServiceDialog(c *ui.Context) {
	if !s.quitDialog.open {
		s.quitDialog.quitApp = false
		studioDialog(c, &s.quitDialog.open, components.DialogOptions{Label: tr(c, "services.quit_dialog.title")}, nil)
		return
	}
	t := tokens(c)
	title := tr(c, "services.quit_dialog.title")
	active := s.localStandaloneServices()
	count := len(active)
	if count == 0 {
		count = 1
	}
	msg := trf(c, "services.quit_dialog.message_multi", "count", count)
	if count == 1 && len(active) == 1 {
		msg = trf(c, "services.quit_dialog.message", "model", s.serviceModelTitle(c, active[0]))
	}
	studioDialog(c.Key("quit-service-confirm-dialog"), &s.quitDialog.open, components.DialogOptions{Label: title}, func(panel ui.Element) {
		panel.Role(ui.RoleAlertDialog).Width(c.Theme().Space(135)).MaxWidthPercent(92).Children(func() {
			ui.Column(c).FillWidth().Gap(t.Density.CardGap).Children(func() {
				heading(c, title, 2)
				prettyText(c, msg).TextColor(t.Color.FgSecondary)
				cardDivider(c)
				ui.Row(c).FillWidth().Wrap().Justify(ui.End).AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
					if button(c, tr(c, "common.cancel")).Clicked() {
						s.quitDialog.open = false
						s.quitDialog.quitApp = false
						s.quitDialog.appQuitting = false
					}
					if dangerButton(c, tr(c, "services.quit_dialog.stop_all_and_quit")).Clicked() {
						s.confirmQuitWithServicePolicy(false)
					}
					if primaryButton(c, tr(c, "services.quit_dialog.keep_and_quit")).Clicked() {
						s.confirmQuitWithServicePolicy(true)
					}
				})
			})
		})
	})
}

func (s *viewState) serviceDrawersAndDialogs(c *ui.Context) {
	s.serviceUsageDrawer(c)
	s.serviceParamsDrawer(c)
	s.deletePresetDialog(c)
	s.quitServiceDialog(c)
	s.extConnCheckDialog(c)
}

package pages

import (
	"fmt"
	"sort"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/dots"
	"inferyard/studio/internal/icons/remixicon"
)

func (s *viewState) deviceSnapshotMemoryStrings(c *ui.Context) (avail, total string, ok bool) {
	snapshot, err := parseDeviceSnapshot(s.activeDevice().Snapshot)
	if snapshot == nil || err != nil {
		return "", "", false
	}
	hw := snapshot.object("hardware")
	missing := tr(c, "common.unknown")
	avail, total = deviceBytesFor(c, hw["memory_available_bytes"]), deviceBytesFor(c, hw["memory_total_bytes"])
	if avail == missing {
		avail = ""
	}
	if total == missing {
		total = ""
	}
	return avail, total, avail != "" || total != ""
}

func (s *viewState) renderServicesKPIStrip(c *ui.Context) {
	active, preparing, isRemote := s.activeManagedServices(), s.pendingStandalonePreparations(), s.remoteView()
	activeDot, activeSub := stateNeutral, tr(c, "services.kpi.idle_sub")
	switch {
	case len(active) > 0:
		activeDot, activeSub = stateSuccess, trf(c, "services.kpi.instances_count", "count", len(active))
	case len(preparing) > 0:
		activeDot, activeSub = stateActive, tr(c, "sidebar.status.service_starting")
	case !isRemote && (s.hasOrphanService("") || s.engineState.State == "orphaned"):
		activeDot, activeSub = stateWarning, tr(c, "services.page.summary_orphaned")
	case !isRemote && s.engineState.State == "failed":
		activeDot, activeSub = stateDanger, tr(c, "services.page.summary_failed")
	}

	mem := s.currentMemorySummary()
	usedVal, usedUnit, usedSub := "—", "", ""
	availVal, availUnit, availSub := "—", "", ""
	var barRatio float64
	showBar, barKind := false, stateSuccess

	if mem.Known {
		usedVal, usedUnit = fmt.Sprintf("%.1f", mem.UsedGB), "GiB"
		if mem.AvailableGB > 0 {
			usedSub = trf(c, "services.kpi.memory_budget_sub", "available", fmt.Sprintf("%.1f", mem.AvailableGB))
			barRatio, showBar = mem.UsedGB/mem.AvailableGB, true
			barKind = pick(barRatio >= 0.98, stateDanger, pick(barRatio >= 0.85, stateWarning, stateSuccess))
		}
		availVal, availUnit = fmt.Sprintf("%.1f", mem.RemainingGB), "GiB"
		if mem.TotalGB > 0 {
			availUnit += " " + trf(c, "services.kpi.memory_total_sub", "total", fmt.Sprintf("%.0f", mem.TotalGB))
		}
	} else if avail, total, ok := s.deviceSnapshotMemoryStrings(c); ok {
		if avail != "" {
			availVal = avail
		}
		if total != "" {
			availSub = trf(c, "services.page.summary_memory", "available", pick(avail != "", avail, tr(c, "common.unknown")), "total", total)
		}
	}

	kpiStrip(c, []kpiStripItem{
		{Icon: remixicon.Server, Label: tr(c, "services.kpi.active"), Value: fmt.Sprintf("%d", len(active)), Sub: activeSub, DotKind: activeDot, ShowDot: true},
		{Icon: remixicon.Activity, Label: tr(c, "services.kpi.memory_used"), Value: usedVal, Unit: usedUnit, Sub: usedSub},
		{Icon: remixicon.Cpu, Label: tr(c, "services.kpi.memory_available"), Value: availVal, Unit: availUnit, Sub: availSub, ShowBar: showBar, BarRatio: barRatio, BarKind: barKind},
	})
}

func (s *viewState) servicesSummaryLine(c *ui.Context) string {
	isRemote, active, preparing := s.remoteView(), s.activeManagedServices(), s.pendingStandalonePreparations()
	status := tr(c, "services.page.summary_idle")
	switch {
	case len(active) > 1:
		status = trf(c, "services.page.summary_running_count", "count", len(active))
	case len(active) == 1:
		status = tr(c, "services.page.summary_running")
	case len(preparing) > 0:
		status = tr(c, "sidebar.status.service_starting")
	case !isRemote && (s.hasOrphanService("") || s.engineState.State == "orphaned"):
		status = tr(c, "services.page.summary_orphaned")
	case !isRemote && s.engineState.State == "failed":
		status = tr(c, "services.page.summary_failed")
	}
	parts := []string{status}
	if mem := s.currentMemorySummary(); mem.Known {
		parts = append(parts, trf(c, "services.page.summary_memory_budget", "used", fmt.Sprintf("%.1f", mem.UsedGB), "remaining", fmt.Sprintf("%.1f", mem.RemainingGB)))
	} else if avail, total, ok := s.deviceSnapshotMemoryStrings(c); ok && avail != "" && total != "" {
		parts = append(parts, trf(c, "services.page.summary_memory", "available", avail, "total", total))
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
		wantID := pick(attempt.engine != "", core.ServiceIDFor(model, attempt.engine), "")
		shown := false
		for _, st := range services {
			if wantID != "" && st.ServiceID != "" {
				if st.ServiceID == wantID {
					shown = true
					break
				}
				continue
			}
			modelMatch := (st.ModelName != "" && st.ModelName == model) || displayName(st.Model) == model ||
				(hasModel && standaloneServiceMatchesModel(st, modelAsset))
			if modelMatch && (attempt.engine == "" || st.EngineName == "" || st.EngineName == attempt.engine) {
				shown = true
				break
			}
		}
		if !shown {
			out = append(out, pendingServicePrep{model: model, engine: attempt.engine, contextSize: attempt.context})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].model < out[j].model })
	return out
}

func (s *viewState) renderPreparingServiceCard(c *ui.Context, prep pendingServicePrep) {
	t := tokens(c)
	outerR, pad := t.Radius.Surface, t.Card.Padding
	innerR := concentricRadius(outerR, pad)
	ctxStr := formatContextTokens(prep.contextSize)
	applyMaterial(c, ui.Column(c.Key("preparing-service-card-"+core.ServiceIDFor(prep.model, prep.engine))).FillWidth().MinHeight(140).Padding(pad).Gap(t.Density.Row), materialCard).Radius(outerR).Children(func() {
		hWrap(c, t.Density.Row, func() {
			modelIconBox(c, s.modelIconHint(prep.model), 28, innerR)
			ui.Text(c, prep.model).Bold().FontSize(t.Type.CardTitle).SingleLine()
			if prep.engine != "" {
				s.enginePill(c, prep.engine)
			}
			if ctxStr != "" {
				smBadge(c, ctxStr, stateNeutral, badgeOutline)
			}
			hCenter(c, t.Density.Tight, func() {
				dotLoader(c, dots.PatternOrbit, 14, t.Color.Active.Solid, "")
				smBadge(c, tr(c, "models.serve.badge.preparing"), stateActive, badgeSoft)
			})
		})
		progressBar(c, -1, tr(c, "sidebar.status.service_starting"))
	})
}

func applyAccentBorderOverlay(el ui.Element, accent ui.Color, radius float32) {
	el.Border(1, accent).DrawOver(func(p *ui.Painter, r ui.Rect) {
		p.Stroke(ui.Rect{X: r.X + 0.75, Y: r.Y + 0.75, W: max(0, r.W-1.5), H: max(0, r.H-1.5)}, accent, max(0, radius-0.75), 1.5)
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
	return filterStandaloneServices(s.localManagedServices())
}

func (s *viewState) standaloneServiceRunning() bool { return len(s.localStandaloneServices()) > 0 }

func (s *viewState) shouldShowQuitServiceDialog() bool {
	if s.quitDialog.bypassClose || (s.ctx != nil && s.ctx.Err() != nil) || (s.service != nil && s.service.Closing()) {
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
	s.quitDialog.open, s.quitDialog.quitApp = true, s.quitDialog.appQuitting
	s.restoreAndFocusWindow()
}

func (s *viewState) requestTrayQuit() {
	s.runOnUI(func() {
		if s.service != nil && s.preview == nil {
			s.managedServices, s.engineState = s.service.ManagedServices(), s.service.Engine()
		}
		if !s.standaloneServiceRunning() {
			s.quitApplication()
			return
		}
		s.quitDialog.open, s.quitDialog.quitApp = true, true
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
	s.quitDialog.open, s.quitDialog.quitApp, s.quitDialog.bypassClose = false, false, true
	if quitApp {
		s.quitApplication()
	} else if s.quitDialog.closeWindow != nil {
		s.quitDialog.closeWindow()
	} else if s.win != nil {
		s.win.Close()
	}
}

func (s *viewState) quitServiceDialog(c *ui.Context) {
	if !s.quitDialog.open {
		s.quitDialog.quitApp = false
	}
	title := tr(c, "services.quit_dialog.title")
	alertDialogScaffold(c, "quit-service-confirm-dialog", &s.quitDialog.open, title, 135, func() {
		active := s.localStandaloneServices()
		count := max(1, len(active))
		msg := trf(c, "services.quit_dialog.message_multi", "count", count)
		if len(active) == 1 {
			msg = trf(c, "services.quit_dialog.message", "model", s.serviceModelTitle(c, active[0]))
		}
		prettyText(c, msg).TextColor(tokens(c).Color.FgSecondary)
	}, func() {
		button(c, tr(c, "common.cancel")).OnClick(func() {
			s.quitDialog.open, s.quitDialog.quitApp, s.quitDialog.appQuitting = false, false, false
		})
		dangerButton(c, tr(c, "services.quit_dialog.stop_all_and_quit")).OnClick(func() { s.confirmQuitWithServicePolicy(false) })
		primaryButton(c, tr(c, "services.quit_dialog.keep_and_quit")).OnClick(func() { s.confirmQuitWithServicePolicy(true) })
	})
}

func (s *viewState) serviceDrawersAndDialogs(c *ui.Context) {
	s.serviceUsageDrawer(c)
	s.serviceParamsDrawer(c)
	s.deletePresetDialog(c)
	s.quitServiceDialog(c)
	s.extConnCheckDialog(c)
}

package pages

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
)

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
				components.Text(c, msg).TextColor(t.Color.FgSecondary)
				ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
				ui.Row(c).FillWidth().Wrap().Justify(ui.End).AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
					if button(c, tr(c, "services.quit_dialog.cancel")).Clicked() {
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

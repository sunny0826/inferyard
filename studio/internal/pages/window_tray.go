package pages

import (
	"github.com/egoist/mygo"
	"inferyard/studio/internal/core"
)

type WindowHooks struct {
	BindTray         func(win *mygo.Window) func(bool) error
	MinimizeToTray   func() error
	RestoreFromTray  func()
	OnLocaleChanged  func(locale string)
	BindTrayControls func(navigate func(page string), requestQuit func())
}

func (s *viewState) bindWindowHooks(w *mygo.Window, hooks []WindowHooks, initialMinimizeToTray bool) func() {
	var localeHook func(string)
	if len(hooks) > 0 {
		h := hooks[0]
		s.minimizeToTrayNow = h.MinimizeToTray
		s.restoreFromTray = h.RestoreFromTray
		localeHook = h.OnLocaleChanged
		if h.BindTrayControls != nil {
			h.BindTrayControls(s.navigateFromTray, s.requestTrayQuit)
		}
		if h.BindTray != nil {
			s.applyMinimizeToTray = h.BindTray(w)
			_ = s.syncMinimizeToTrayIfNeeded()
		} else {
			s.appliedMinimizeToTray = initialMinimizeToTray
		}
	} else {
		s.appliedMinimizeToTray = initialMinimizeToTray
	}
	return mygo.App.OnLocaleChanged(func(locale string) {
		if localeHook != nil {
			localeHook(locale)
		}
		go s.refresh(true)
	})
}

func (s *viewState) navigateFromTray(page string) {
	s.runOnUI(func() {
		openLocalPage := func() {
			s.selectViewNode(core.LocalNodeID)
			s.navigateToNow(page, "")
		}
		if s.guardLeaveSettings(page, openLocalPage) {
			if s.win != nil {
				s.win.Invalidate()
			}
			return
		}
		openLocalPage()
		if s.win != nil {
			s.win.Invalidate()
		}
	})
}

func (s *viewState) restoreAndFocusWindow() {
	if s.restoreFromTray != nil {
		s.restoreFromTray()
	} else if s.win != nil {
		if s.win.IsMinimized() {
			s.win.Restore()
		}
		if !s.win.IsVisible() {
			s.win.Show()
		}
		s.win.Focus()
		mygo.App.Focus()
	}
	if s.win != nil {
		s.win.Invalidate()
	}
}

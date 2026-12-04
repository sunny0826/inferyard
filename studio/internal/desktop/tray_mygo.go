package desktop

import (
	"runtime"

	"github.com/egoist/mygo"
	"inferyard/studio/internal/l10n"
)

// NewTrayController binds tray and close-to-tray handling to a MyGo window.
func NewTrayController(cfg TrayConfig) *TrayController {
	toolTip := cfg.ToolTip
	if toolTip == "" {
		toolTip = l10n.TR("app.name")
	}
	quitFn := cfg.OnQuit
	if quitFn == nil {
		quitFn = mygo.App.Quit
	}
	icons := newTrayIconSet()
	hooks := trayHooks{
		win:       cfg.Window,
		runOnMain: mygo.RunOnMain,
		focusApp:  mygo.App.Focus,
		quitApp:  quitFn,
		logf:     cfg.Logf,
		createTray: func(onShow, onQuit func()) (TrayIcon, error) {
			idlePNG, idleTemplate := icons.forStatus(TrayEngineStatus{State: TrayEngineIdle}, false)
			tray, err := mygo.NewTray(mygo.TrayOptions{
				ID:             trayID,
				Icon:           idlePNG,
				IconIsTemplate: idleTemplate,
				ToolTip:        toolTip,
				Menu:           buildTrayMenu(TrayEngineStatus{State: TrayEngineIdle}, onShow, onQuit),
			})
			if err != nil {
				return nil, err
			}
			if trayUsesLeftClickRestore(runtime.GOOS) {
				tray.OnClick(onShow)
			}
			return tray, nil
		},
		refreshMenu: func(icon TrayIcon, status TrayEngineStatus, onShow, onQuit func()) {
			icon.SetMenu(buildTrayMenu(status, onShow, onQuit))
		},
		onClose: func(shouldHide func() bool) func() {
			if cfg.Window == nil {
				return nil
			}
			return cfg.Window.OnClose(func(e *mygo.CloseEvent) {
				if shouldHide() {
					e.PreventDefault()
					cfg.Window.Hide()
				}
			})
		},
		onClosed: func(fn func()) func() {
			if cfg.Window == nil {
				return nil
			}
			return cfg.Window.OnClosed(fn)
		},
		onBeforeQuit:   func(fn func()) func() { return mygo.App.OnBeforeQuit(func(*mygo.QuitEvent) { fn() }) },
		onQuitCanceled: func(fn func()) func() { return mygo.App.OnQuitCanceled(fn) },
		onActivate:     func(fn func(bool)) func() { return mygo.App.OnActivate(fn) },
	}
	controller := newTrayController(hooks, false)
	controller.icons = icons
	if cfg.InitialEnabled {
		_ = controller.SetEnabled(true)
	}
	return controller
}

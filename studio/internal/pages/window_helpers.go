package pages

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"github.com/oneo-me/onevra/source/shells/sidebar"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
	"inferyard/studio/internal/l10n"
	"sync"
	"time"
)

var (
	frameViewMu    sync.RWMutex
	frameViewOwner *viewState
)

func activeFrameViewState() *viewState {
	frameViewMu.RLock()
	defer frameViewMu.RUnlock()
	return frameViewOwner
}

func (s *viewState) bindFrameViewState() func() {
	frameViewMu.Lock()
	prev := frameViewOwner
	frameViewOwner = s
	frameViewMu.Unlock()
	return func() {
		frameViewMu.Lock()
		frameViewOwner = prev
		frameViewMu.Unlock()
	}
}

func (s *viewState) loadingView(c *ui.Context) {
	if s.failure != nil || s.refreshFailure != "" {
		button(c, tr(c, "shell.loading.retry_page")).AlignSelf(ui.Start).OnClick(s.refreshAction)
		return
	}
	host := ui.Column(c.Key("page-loading")).FillWidth().MinHeight(360).Gap(tokens(c).Density.Section).Transition(sizeHeightTransition(c))
	show := delayedVisible(c, host, "page-load", !s.loaded || s.hydrating)
	host.Children(func() {
		if show {
			pageLoadingSkeletonFor(c, canonicalPageID(s.selected))
		}
	})
}

func (s *viewState) refreshAction() {
	if s.simulate(previewReload) {
		return
	}
	if !s.busy {
		go s.refresh(true)
	}
}

func validatedPathField(c *ui.Context, s *viewState, label, description, errMsg string, value *string, spec browseSpec, onSubmit func()) ui.Element {
	return validatedField(c, validatedFieldOptions{
		Label:       label,
		Description: description,
		Error:       errMsg,
		Input: func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(tokens(c).Density.Row).Children(func() {
				el := studioTextBox(c, value).Grow(1).MinWidth(0)
				if onSubmit != nil && el.Submitted() {
					onSubmit()
				}
				button(c, tr(c, "browse.button")).Shrink(0).Label(trf(c, "browse.button_label", "label", label)).Disabled(s.busy || !s.canBrowse()).OnClick(func() {
					s.browsePath(value, spec)
				})
			})
		},
	})
}

func field(c *ui.Context, label string, value *string) ui.Element {
	return fieldWithSubmit(c, label, value, nil)
}

func fieldWithSubmit(c *ui.Context, label string, value *string, onSubmit func()) ui.Element {
	return ui.Field(c, label, func() {
		el := studioTextBox(c, value)
		if onSubmit != nil && el.Submitted() {
			onSubmit()
		}
	})
}

func text(p *string) string {
	if p == nil || *p == "" {
		return l10n.TR("common.missing")
	}
	return *p
}

func emptyText(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func terminal(state string) bool { return state == "done" || state == "failed" || state == "cancelled" }

func (s *viewState) pageScroll() *ui.ScrollState {
	if s.scrolls == nil {
		s.scrolls = map[string]*ui.ScrollState{}
	}
	key := canonicalPageID(s.selected)
	switch key {
	case "benchmarks":
		if s.detailID != "" {
			key = "detail"
		} else if s.benchmarksTab == benchmarksTabHistory {
			key = "benchmarks/history"
		}
	case "reports":
		if s.nodes.compareOpen {
			key = "reports/compare"
		} else if s.openedReport != nil {
			key = "report/" + s.openedReport.reference
		} else if s.speed != nil && s.speed.opened != nil {
			key = "reports/speed-detail"
		} else if s.reportsTab == reportsTabSpeed {
			key = "reports/speed"
		} else if s.reportsTab == reportsTabSweeps {
			key = "reports/sweeps"
		}
	case "overview", "models", "engines":
	case "settings":
		if s.settingsTab == settingsTabAbout {
			key = "settings/about"
		}
	}
	if s.scrolls[key] == nil {
		s.scrolls[key] = &ui.ScrollState{}
	}
	return s.scrolls[key]
}

func (s *viewState) shouldVerifyEngines(full, visible bool, now time.Time) bool {
	if !visible || (!full && !s.lastEngineVerification.IsZero() && now.Sub(s.lastEngineVerification) < 5*time.Second) {
		return false
	}
	s.lastEngineVerification = now
	return true
}

func (s *viewState) openLocalEngineWizard(family string) {
	s.wizardOpenRequested = true
	s.wizardPresetFamily = family
	s.navigateTo("engines", "")
	s.pageScroll().ScrollTo(0, 0, ui.Animation{})
}

func (s *viewState) contentView(c *ui.Context) {
	defer s.bindFrameViewState()()
	page := canonicalPageID(s.selected)
	if page != "reports" && s.openedReport != nil && s.openedReport.svgStage != nil {
		s.openedReport.releaseSVGStage()
	}
	s.consumeFeedback(c)
	s.dropStaleStopPrompt()
	s.clearPromptOnNavigation()
	t := tokens(c)
	root := ui.Column(c).Lang(uiLang(c)).Grow(1).MinWidth(0).Fill().Padding(sidebar.HeaderHeight(c), 0, 0, 0)
	swap := beginViewSwap(root, page, pageOrder(page), false)
	root.Children(func() {
		scroll := ui.Scroll(c.Key(page)).Grow(1).TrackScroll(s.pageScroll()).Padding(t.Density.Row, t.Density.Page, t.Density.Page, t.Density.Page)
		swap.enter(c, scroll)
		scroll.Children(func() {
			ui.Column(c).Gap(t.Density.Section).Children(func() {
				s.feedback(c)
				if !s.loaded || (s.hydrating && (page == "benchmarks" || page == "reports")) {
					s.loadingView(c)
					return
				}
				switch page {
				case "overview":
					s.overviewView(c)
				case "services":
					s.servicesView(c)
				case "models":
					s.modelsPageView(c)
				case "engines":
					s.enginesPageView(c)
				case "benchmarks":
					detailOrder := 0
					if s.detailID != "" {
						detailOrder = 1
					}
					host := ui.Column(c).FillWidth().Gap(t.Density.Section)
					detail := beginViewSwap(host, s.detailID, detailOrder, true)
					host.Children(func() {
						view := ui.Column(c.Key("benchmarks-view-" + s.detailID)).FillWidth().Gap(t.Density.Section)
						detail.enter(c, view)
						view.Children(func() {
							if s.detailID != "" {
								s.detailView(c)
							} else {
								s.benchmarksView(c)
							}
						})
					})
				case "reports":
					s.reportsView(c)
				case "settings":
					s.settingsView(c)
				default:
					s.overviewView(c)
				}
			})
		})
	})
	q := s.queueActivity()
	activeQ := s.activeQueueActivity()
	if s.destructiveDialogModal(c, destructiveOption{
		kind: destructiveStopEngine, id: "header", label: tr(c, "shell.header.stop_engine.label"), confirmLabel: tr(c, "shell.header.stop_engine.confirm"),
		prompt:   tr(c, "common.confirm.stop_engine.prompt"),
		disabled: !s.stopEnabled(true, q.active()),
	}) {
		s.stopEngine()
	}
	if destructiveKind(s.pendingDestructive.kind) == destructiveStopService {
		targetID := s.pendingDestructive.id
		if svc, ok := s.findManagedServiceByID(targetID); ok {
			if s.destructiveDialogModal(c, destructiveOption{
				kind:         destructiveStopService,
				id:           targetID,
				label:        tr(c, "common.confirm.stop_engine.label"),
				confirmLabel: tr(c, "services.card.stop_confirm_action"),
				prompt:       trf(c, "services.card.stop_confirm_prompt", "model", s.serviceModelTitle(c, svc)),
				disabled:     !s.serviceStopEnabled(svc, activeQ.active()),
			}) {
				s.stopManagedServiceByID(svc.ServiceID)
			}
		}
	}
	s.resumeDialog(c)
	s.settingsDiscardDialog(c)
	s.cleanWorkspaceArtifactsDialog(c)
	s.standaloneDialogs(c)
	s.serviceDrawersAndDialogs(c)
	s.shareCardDialog(c)
	s.updateDialog(c)
	s.updateReadyPrompt(c)
	s.nodesDialogs(c)
	s.studioNotifications(c)
	studioToasts(c)
	applyRecede(c, root)
}

func pageOrder(page string) int {
	for i, n := range navigation {
		if n.id == page {
			return i
		}
	}
	return len(navigation)
}

type WindowHooks struct {
	BindTray         func(win *mygo.Window) func(bool) error
	MinimizeToTray   func() error
	RestoreFromTray  func()
	OnLocaleChanged  func(locale string)
	BindTrayControls func(navigate func(page string), requestQuit func())
}

func (s *viewState) bindWindowHooks(w *mygo.Window, hooks []WindowHooks, initialMinimizeToTray bool) func() {
	var localeHook func(string)
	s.appliedMinimizeToTray = initialMinimizeToTray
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
		}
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
		if !s.guardLeaveSettings(page, openLocalPage) {
			openLocalPage()
		}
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

func pageShellOptions(title, stateKey string, left, content func(*ui.Context)) sidebar.ShellOptions {
	return sidebar.ShellOptions{
		Title:              title,
		Width:              1120,
		Height:             800,
		MinWidth:           800,
		MinHeight:          600,
		StateKey:           stateKey,
		LeftWidth:          232,
		LeftToggleTrailing: true,
		Left:               left,
		Content:            content,
		Theme:              studioTheme,
		Toasts:             components.ToastOptions{Placement: components.ToastTop},
	}
}

func (s *viewState) activeBackAction(c *ui.Context) (string, func()) {
	page := canonicalPageID(s.selected)
	if !s.loaded || (s.hydrating && (page == "benchmarks" || page == "reports")) {
		return "", nil
	}
	switch page {
	case "benchmarks":
		if s.detailID != "" {
			return tr(c, "detail.back_dashboard"), func() {
				s.detailID = ""
				s.detailCaseID = ""
			}
		}
		if !s.benchFlowOpen && s.openedSweepID() != "" {
			backLabel := tr(c, "benchmarks.action.back_list")
			if s.sweepResult != nil && s.sweepResult.returnToReports {
				if s.sweepResult.returnReportRef != "" {
					backLabel = tr(c, "reports.detail.back_to_report")
				} else if s.sweepResult.returnReportsTab == reportsTabSweeps {
					backLabel = tr(c, "reports.sweeps.back")
				} else {
					backLabel = tr(c, "reports.detail.back")
				}
			}
			return backLabel, func() {
				s.closeSweep()
			}
		}
		if (!s.remoteView() && s.environmentMissing()) || s.newTaskPending {
			return "", nil
		}
		if s.benchFlowOpen {
			return tr(c, "benchmarks.action.back_list"), func() {
				s.benchFlowOpen = false
				s.historyFromFlow = false
			}
		}
		if s.benchmarksTab == benchmarksTabHistory {
			if s.historyFromFlow {
				return tr(c, "onboarding.guide.back_dashboard"), func() {
					s.historyFromFlow = false
					s.benchFlowOpen = true
					s.benchmarksTab = benchmarksTabTasks
				}
			}
			return tr(c, "benchmarks.action.back_list"), func() {
				s.benchmarksTab = benchmarksTabTasks
			}
		}
	case "reports":
		if s.nodes.compareOpen {
			return tr(c, "reports.detail.back"), func() { s.nodes.compareOpen = false }
		}
		if s.speed != nil && s.speed.opened != nil {
			return tr(c, "speed.action.back_history"), func() {
				s.speed.opened, s.speed.readError, s.speed.readErr, s.speed.reading = nil, "", nil, false
				s.reportsTab = reportsTabSpeed
			}
		}
		if s.openedReport != nil {
			if returnSweep := s.reportReturnSweepID; returnSweep != "" {
				return tr(c, "sweep.action.back_result"), func() {
					s.reportReturnSweepID = ""
					s.closeOpenedReport()
					s.openSweep(returnSweep)
				}
			}
			return tr(c, "reports.detail.back"), func() {
				s.closeOpenedReport()
				s.reportsTab = reportsTabList
			}
		}
	}
	return "", nil
}

func (s *viewState) shellLeftHeader(c *ui.Context) {
	label, onBack := s.activeBackAction(c)
	if label == "" || onBack == nil {
		return
	}
	if sidebar.IconButton(c, remixicon.ArrowLeft(), label).Clicked() {
		onBack()
	}
}

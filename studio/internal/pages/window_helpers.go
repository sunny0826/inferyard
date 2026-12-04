package pages

import (
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/shells/sidebar"
	"inferyard/studio/internal/l10n"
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
	host := ui.Column(c.Key("page-loading")).FillWidth().MinHeight(360).Gap(tokens(c).Density.Section)
	show := delayedVisible(c, host, "page-load", !s.loaded || s.hydrating)
	host.Children(func() {
		if show {
			pageLoadingSkeleton(c)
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

func (s *viewState) header(c *ui.Context, title string) {
	heading(c, title, 1)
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
	case "library":
		switch s.libraryTab {
		case libraryTabEngines:
			key = "library/engines"
		case libraryTabRecommended:
			key = "library/recommended"
		default:
			key = "library/models"
		}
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
	s.libraryTab = 1
	s.navigateTo("library", "")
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
	root := ui.Column(c).Grow(1).MinWidth(0).Fill().Padding(sidebar.HeaderHeight(c), 0, 0, 0)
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
				case "services":
					s.servicesView(c)
				case "library":
					s.libraryView(c)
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
					s.servicesView(c)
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
				label:        tr(c, "services.card.stop_confirm_title"),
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
	if motionTuner != nil {
		motionTuner(c)
	}
}

// pageOrder ranks pages in sidebar order, so a page change knows which
// way it travels; settings, in the footer, comes last.
func pageOrder(page string) int {
	for i, n := range navigation {
		if n.id == page {
			return i
		}
	}
	return len(navigation)
}

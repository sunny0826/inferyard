package pages

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"github.com/oneo-me/onevra/source/shells/sidebar"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
	"inferyard/studio/internal/l10n"
)

func (s *viewState) guardLeaveSettings(targetPage string, action func()) bool {
	target := canonicalPageID(targetPage)
	if canonicalPageID(s.selected) == "settings" && target != "settings" && s.settingsUnsaved() {
		s.pendingNavAction = action
		s.settingsLeaveConfirm = true
		return true
	}
	return false
}

func (s *viewState) resolvePageRedirect(page string) string {
	raw := strings.TrimPrefix(strings.TrimSpace(page), "/")
	switch raw {
	case "dashboard":
		return "benchmarks"
	case "library":
		return "models"
	case "downloads":
		if s.downloadsUI != nil && s.downloadsUI.activeTab == 0 {
			return "engines"
		}
		return "models"
	case "device":
		s.openOverviewHardwareDetails()
		return "overview"
	default:
		return canonicalPageID(raw)
	}
}

func (s *viewState) navigateToNow(page, detail string) {
	if prev := canonicalPageID(s.selected); prev != "" && prev != "settings" {
		s.rememberPageForWorkspace(prev)
	}
	resolved := s.resolvePageRedirect(page)
	if resolved != "reports" && s.openedReport != nil {
		s.openedReport.releaseSVGStage()
	}
	s.pendingDestructive = destructiveRequest{}
	s.selected, s.detailID = resolved, detail
	s.rememberPageForWorkspace(resolved)
	s.promptPage = resolved
}

func (s *viewState) navigateTo(page, detail string) {
	if s.guardLeaveSettings(page, func() { s.navigateToNow(page, detail) }) {
		return
	}
	s.navigateToNow(page, detail)
}

func (s *viewState) openGeneralSettings() {
	s.settingsTab = settingsTabGeneral
	s.navigateTo("settings", "")
}

func (s *viewState) selectPageNow(id string) {
	resolved := s.resolvePageRedirect(id)
	detail := s.detailID
	if resolved != "benchmarks" {
		detail = ""
	}
	s.navigateToNow(resolved, detail)
	if (resolved != "overview" && resolved != "models" && resolved != "engines") || s.service == nil {
		return
	}
	go func() {
		s.service.VerifyEngines()
		if s.win != nil {
			s.win.Update(func() { s.checks = s.service.EngineChecks() })
		}
	}()
}

func (s *viewState) resetActivePage(resolved string) {
	switch resolved {
	case "benchmarks":
		s.detailID = ""
		s.detailCaseID = ""
		if s.sweepResult != nil {
			s.sweepResult.returnToReports = false
			s.sweepResult.returnReportRef = ""
		}
		s.closeSweep()
		s.benchmarksTab = benchmarksTabTasks
		s.historyFromFlow = false
		s.historyDetailPath = ""
		if !s.newTaskPending {
			s.benchFlowOpen = false
		}
		if s.speed != nil {
			s.speed.opened = nil
		}
		if s.reportDialogOpen && s.reportChoices.Len() == 0 {
			s.reportDialogOpen = false
		}
	case "reports":
		s.historyDetailPath = ""
		s.nodes.compareOpen = false
		s.nodes.comparePickerOpen = false
		s.nodes.reportSyncOpen = false
		if s.openedReport != nil {
			s.closeOpenedReport()
			s.reportsTab = reportsTabList
		}
		if s.speed != nil {
			s.speed.opened = nil
		}
		if s.reportDialogOpen && s.reportChoices.Len() == 0 {
			s.reportDialogOpen = false
		}
	case "services":
		s.serviceParams.open = false
		s.serviceUsage.open = false
		s.extCheckDialog.open = false
	case "overview", "models", "engines":
		s.standalone.drawerOpen = false
		s.serviceParams.open = false
		s.serviceUsage.open = false
		if s.downloadsUI != nil {
			s.downloadsUI.modelDrawerOpen = false
			s.downloadsUI.engineDrawerOpen = false
		}
		s.nodes.remoteModelDetails = ""
		s.nodes.remoteEngineDetails = ""
		s.libraryHwExpanded = false
		s.overviewHwExpanded = false
		s.nodes.hwExpanded = false
	case "settings":
		s.settingsTab = settingsTabGeneral
	}
	s.pageScroll().ScrollTo(0, 0, ui.Animation{})
}

func (s *viewState) selectPage(id string) {
	resolved := canonicalPageID(id)
	if s.selected != "design_system" && canonicalPageID(s.selected) == resolved && id == resolved {
		s.resetActivePage(resolved)
		return
	}
	if s.guardLeaveSettings(resolved, func() { s.selectPageNow(id) }) {
		return
	}
	s.selectPageNow(id)
}

func (s *viewState) leftNav(c *ui.Context) {
	s.renderLeftNav(c, true)
}

func (s *viewState) renderLeftNav(c *ui.Context, fillHeight bool) {
	t := tokens(c)
	navBody := func() {
		ui.Column(c).FillWidth().Padding(t.Density.Tight, t.Density.Row).Gap(t.Density.Row).Children(func() {
			s.nodeSwitcher(c)
			s.workspaceModeSwitcher(c)
			if s.service != nil {
				if paths := s.service.BoundPaths(); paths != nil {
					ui.Column(c).FillWidth().Padding(0, t.Density.Row, t.Density.Tight, t.Density.Row).Gap(t.Density.Hairline).Children(func() {
						components.Text(c, tr(c, "shell.nav.dev_env")).Bold().FontSize(t.Type.ShellLabel).Balance()
						components.Text(c, paths.SourceLabel).FontSize(t.Type.ShellDetail).TextColor(t.Color.FgSecondary)
					})
				}
			}
			activeWS := s.activeWorkspace()
			ui.Column(c.Key("nav-list-"+activeWS)).FillWidth().Gap(t.Density.Hairline).
				Role(ui.RoleNavigation).Label(tr(c, "workspace.switcher.aria")).Children(func() {
				for _, n := range navigationForWorkspace(activeWS) {
					n := n
					var trailing func()
					if n.id == "benchmarks" {
						trailing = func() { s.newTaskPlusButton(c) }
					}
					countText, countLive := s.sidebarNavCount(n.id)
					s.sidebarNavRow(c, n.id, tr(c, n.labelKey), n.icon, countText, countLive, trailing)
				}
			})
		})
	}
	root := ui.Column(c).Lang(uiLang(c)).FillWidth().MinWidth(0).Padding(sidebar.HeaderHeight(c), 0, t.Density.Row, 0)
	if fillHeight {
		root.FillHeight()
	} else {
		root.Shrink(0)
	}
	root.Children(func() {
		if fillHeight {
			ui.Scroll(c).Grow(1).FillWidth().Children(navBody)
		} else {
			navBody()
		}
		ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
		s.sidebarFooterBar(c)
	})
}

func (s *viewState) sidebarFooterBar(c *ui.Context) {
	t := tokens(c)
	bar := ui.Row(c.Key("sidebar-footer-bar")).FillWidth().AlignItems(ui.Center).
		Padding(t.Density.Tight, t.Density.Row, 0, t.Density.Row).Gap(t.Density.Tight)
	studioTooltipGroup(c, bar, func() {
		ui.ScrollHorizontal(c).Grow(1).Shrink(1).MinWidth(0).AlignItems(ui.Center).Gap(2).Children(func() {
			s.sidebarStatusArea(c)
		})
		ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(2).Children(func() {
			s.notificationBell(c, 0)
			s.sidebarSettingsIcon(c)
		})
	})
}

func (s *viewState) sidebarSettingsIcon(c *ui.Context) {
	t := tokens(c)
	label := tr(c, "nav.settings")
	active := canonicalPageID(s.selected) == "settings"
	fg := t.Color.FgSecondary
	if active {
		fg = t.Color.FgPrimary
	}
	btn := ui.Box(c.Key("nav-settings")).Size(sidebarFooterIconSize, sidebarFooterIconSize).
		Radius(t.Radius.Control).AlignItems(ui.Center).Justify(ui.Center).Shrink(0).
		Role(ui.RoleButton).Focusable().AccessSelected(active).Label(label)
	if active {
		btn.Background(t.Color.AccentSelection)
	} else if btn.Pressed() {
		btn.Background(t.Color.SurfacePressed)
		fg = t.Color.FgPrimary
	} else if btn.Hovered() {
		btn.Background(t.Color.SurfaceHover)
		fg = t.Color.FgPrimary
	}
	if btn.Clicked() {
		s.pendingDestructive = destructiveRequest{}
		s.closeSidebarPopoversExcept(nil)
		s.selectPage("settings")
	}
	btn.Children(func() {
		components.Icon(c, remixicon.Settings).Size(15, 15).TextColor(fg).Role(ui.RoleNone)
	})
	studioTooltip(c, btn, label)
}

func (s *viewState) sidebarNavRow(c *ui.Context, id, label string, icon func() *ui.SVG, countText string, countLive bool, trailing func()) {
	t := tokens(c)
	active := s.selected != "design_system" && canonicalPageID(s.selected) == id
	onSelect := func() {
		s.pendingDestructive = destructiveRequest{}
		if id == "benchmarks" {
			s.detailID = ""
		}
		s.selectPage(id)
	}
	fg := t.Color.FgSecondary
	iconFg := fg
	if active {
		fg = t.Color.FgPrimary
		iconFg = t.Color.Accent
	}
	renderCountPill := func() {
		if countText == "" {
			return
		}
		bg, txtFg := t.Color.Canvas, t.Color.FgSecondary
		if countLive {
			sc := stateScale(c, stateSuccess)
			bg, txtFg = sc.SubtleBg, sc.Fg
		}
		pillFont := c.Theme().Rem(.78)
		pillMinW := max(float32(24), tabularSampleWidth(c, "99+", pillFont, 700)+12)
		ui.Box(c).Shrink(0).MinWidth(pillMinW).AlignItems(ui.Center).Justify(ui.Center).
			Padding(1, 6).Radius(t.Radius.Full).Background(bg).Children(func() {
			el := ui.Text(c, countText).FontSize(pillFont).FontFeatures("tnum").TextColor(txtFg).SingleLine()
			if countLive {
				el.Bold()
			}
		})
	}
	if trailing == nil {
		row := ui.Row(c.Key("nav-"+id)).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).
			Padding(t.Density.Inset, t.Density.Row).Radius(t.Radius.Control).
			Role(ui.RoleButton).Focusable().AccessSelected(active).Label(label)
		if active {
			row.Background(t.Color.AccentSelection)
		} else if row.Pressed() {
			row.Background(t.Color.SurfacePressed)
			fg = t.Color.FgPrimary
			iconFg = fg
		} else if row.Hovered() {
			row.Background(t.Color.SurfaceHover)
			fg = t.Color.FgPrimary
			iconFg = fg
		}
		if row.Clicked() {
			onSelect()
		}
		var txt ui.Element
		row.Children(func() {
			sidebarIconSlot(c, func() {
				components.Icon(c, icon).Size(15, 15).TextColor(iconFg)
			})
			txt = ui.Text(c, label).FontSize(t.Type.Body).TextColor(fg).Grow(1).MinWidth(0).SingleLine()
			if active {
				txt.Bold()
			}
			renderCountPill()
		})
		weight := 400
		if active {
			weight = 700
		}
		tooltipOnParentIfTruncated(c, row, txt, label, label, t.Type.Body, weight)
		return
	}
	row := ui.Row(c.Key("nav-"+id)).FillWidth().AlignItems(ui.Center).Gap(t.Density.Tight).
		Padding(0, t.Density.Row, 0, 0).Radius(t.Radius.Control)
	row.Children(func() {
		btn := ui.Row(c.Key("nav-btn-"+id)).Grow(1).MinWidth(0).AlignItems(ui.Center).Gap(t.Density.Row).
			Padding(t.Density.Inset, t.Density.Tight, t.Density.Inset, t.Density.Row).Radius(t.Radius.Control).
			Role(ui.RoleButton).Focusable().AccessSelected(active).Label(label)
		if active {
			row.Background(t.Color.AccentSelection)
		} else if btn.Pressed() {
			row.Background(t.Color.SurfacePressed)
			fg = t.Color.FgPrimary
			iconFg = fg
		} else if btn.Hovered() {
			row.Background(t.Color.SurfaceHover)
			fg = t.Color.FgPrimary
			iconFg = fg
		}
		if btn.Clicked() {
			onSelect()
		}
		var txt ui.Element
		btn.Children(func() {
			sidebarIconSlot(c, func() {
				components.Icon(c, icon).Size(15, 15).TextColor(iconFg)
			})
			txt = ui.Text(c, label).FontSize(t.Type.Body).TextColor(fg).Grow(1).MinWidth(0).SingleLine()
			if active {
				txt.Bold()
			}
			renderCountPill()
		})
		weight := 400
		if active {
			weight = 700
		}
		tooltipOnParentIfTruncated(c, btn, txt, label, label, t.Type.Body, weight)
		trailing()
	})
}

func (s *viewState) newTaskPlusButton(c *ui.Context) {
	hint := s.newTaskEntryHintFor(contextLocale(c))
	label := tr(c, "shell.nav.new_task")
	if hint == "" {
		plus := iconButton(c, remixicon.Plus, label, components.IconButtonCompact).Size(24, 24).Padding(0).AlignSelf(ui.Center)
		if plus.Clicked() {
			if s.guardLeaveSettings("benchmarks", func() { s.newBenchmark() }) {
				return
			}
			s.newBenchmark()
		}
		return
	}
	iconButtonWithTooltip(c, hint, func() ui.Element {
		return iconButton(c, remixicon.Plus, "", components.IconButtonCompact).
			Label(label).Size(24, 24).Padding(0).AlignSelf(ui.Center).Disabled(true)
	})
}

func (s *viewState) newTaskEntryHint() string {
	return s.newTaskEntryHintFor("")
}

func (s *viewState) newTaskEntryHintFor(locale string) string {
	switch {
	case s.environmentMissing():
		return l10n.T(locale, "shell.nav.new_task_hint.env_missing")
	case s.roundWorkActive():
		return l10n.T(locale, "shell.nav.new_task_hint.round_active")
	case canonicalPageID(s.selected) == "benchmarks" && s.benchFlowOpen && s.detailID == "" && s.resumeSource == nil &&
		s.activeSpeedCurrent() == nil && s.preparingTask():
		return l10n.T(locale, "shell.nav.new_task_hint.already_preparing")
	}
	return ""
}

func (s *viewState) roundWorkActive() bool {
	if s.busy || s.newTaskPending || s.binding || s.running() != nil || s.queueActivity().active() {
		return true
	}
	if s.engineState.Origin != core.EngineOriginStandalone && (s.engineState.State == "starting" || s.engineState.State == "stopping") {
		return true
	}
	if cur := s.localSpeedCurrent(); cur != nil && cur.active() {
		return true
	}
	switch s.task.stage {
	case "", "prepare_candidate", "done":
		return false
	}
	return s.task.failure == nil && s.engineState.State != "failed"
}

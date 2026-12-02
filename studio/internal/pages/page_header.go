package pages

import (
	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
)

type pageHeaderSpec struct {
	title   string
	badges  func()
	actions func()
}

func headerControlSize(c *ui.Context) float32 {
	return max(float32(32), c.Theme().Rem(2))
}

func headerOutlineIconButton(c *ui.Context, icon func() *ui.SVG, label string) ui.Element {
	sz := headerControlSize(c)
	return outlineIconButton(c, icon, label).Size(sz, sz).AlignSelf(ui.Center)
}

func headerPrimaryIconButton(c *ui.Context, icon func() *ui.SVG, label string) ui.Element {
	sz := headerControlSize(c)
	return primaryIconButton(c, icon, label).Size(sz, sz).AlignSelf(ui.Center)
}

func headerRefreshIconButton(c *ui.Context, label string, active bool) ui.Element {
	sz := headerControlSize(c)
	return refreshIconButton(c, label, active).Size(sz, sz).AlignSelf(ui.Center)
}

func headerPrimaryActionButton(c *ui.Context, label string, active bool) ui.Element {
	sz := headerControlSize(c)
	return primaryActionButton(c, label, active).MinHeight(sz).Height(sz).AlignSelf(ui.Center)
}

func (s *viewState) shellContentTitle(c *ui.Context, trailingMeta func(*ui.Context)) {
	s.renderShellContentTitle(c, s.activePageHeader(c), trailingMeta)
}

func (s *viewState) renderShellContentTitle(c *ui.Context, spec pageHeaderSpec, trailingMeta func(*ui.Context)) {
	t := tokens(c)
	collapsed := s.shell != nil && !s.shell.LeftExpanded()
	// Sidebar shell already insets ContentTitle by 16px on the leading edge (when expanded)
	// and 16px on the trailing edge (on macOS); add the remaining gap to align with Density.Page.
	sidePad := max(float32(0), t.Density.Page-16)
	leftPad := sidePad
	if collapsed {
		leftPad = 0
	}
	row := ui.Row(c.Key("content-title-bar")).Fill().AlignItems(ui.Center).
		Padding(0, sidePad, 0, leftPad).Gap(t.Density.Row)
	studioTooltipGroup(c, row, func() {
		ui.Row(c).Shrink(1).MinWidth(0).AlignItems(ui.Center).Gap(t.Density.Row).Clip().Children(func() {
			if collapsed {
				s.shellLeftHeader(c)
			}
			if spec.title != "" {
				heading(c, spec.title, 1).SingleLine().MinWidth(0)
			}
			if spec.badges != nil {
				spec.badges()
			}
		})
		ui.Spacer(c)
		ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			if trailingMeta != nil {
				trailingMeta(c)
			}
			s.updateHeaderBadge(c)
			if spec.actions != nil {
				spec.actions()
			}
		})
	})
}

func (s *viewState) activePageHeader(c *ui.Context) pageHeaderSpec {
	page := canonicalPageID(s.selected)
	if !s.loaded || (s.hydrating && (page == "benchmarks" || page == "reports")) {
		return pageHeaderSpec{title: s.loadingPageTitle(c)}
	}
	switch page {
	case "services":
		return s.servicesPageHeader(c)
	case "library":
		return s.libraryPageHeader(c)
	case "benchmarks":
		return s.benchmarksPageHeader(c)
	case "reports":
		return s.reportsPageHeader(c)
	case "settings":
		return pageHeaderSpec{title: tr(c, "nav.settings")}
	default:
		return s.servicesPageHeader(c)
	}
}

func (s *viewState) loadingPageTitle(c *ui.Context) string {
	page := canonicalPageID(s.selected)
	if page == "benchmarks" {
		if s.detailID != "" {
			return tr(c, "shell.page.run_detail")
		}
		return tr(c, "nav.benchmarks")
	}
	if page == "settings" {
		return tr(c, "nav.settings")
	}
	for _, n := range navigation {
		if n.id == page {
			return tr(c, n.labelKey)
		}
	}
	return tr(c, "shell.loading.getting_started")
}

func (s *viewState) remoteNodeHeaderBadges(c *ui.Context, node core.NodeSnapshot) func() {
	return func() {
		statusText, statusKind := s.nodeStatusBadge(c, node)
		inlineBadge(c, s.nodeName(c, node), stateNeutral, badgeOptions{Size: sizeSM})
		inlineBadge(c, statusText, statusKind, badgeOptions{Size: sizeSM, Style: badgeDot})
	}
}

func (s *viewState) servicesPageHeader(c *ui.Context) pageHeaderSpec {
	isRemote := s.remoteView()
	node := s.activeNode()
	needsSetup := !isRemote && s.environmentMissing()
	spec := pageHeaderSpec{title: tr(c, "services.page.title")}
	if isRemote {
		spec.badges = s.remoteNodeHeaderBadges(c, node)
	}
	if needsSetup {
		return spec
	}
	spec.actions = func() {
		canOpenLauncher, blockedTipKey := s.activeLauncherStatus()
		blockedTip := ""
		if blockedTipKey != "" {
			blockedTip = tr(c, blockedTipKey)
		}
		startModelBtn := withDisabledTooltip(c, blockedTip, func() ui.Element {
			return headerPrimaryActionButton(c, tr(c, "services.page.action.start_model"), false).
				Disabled(!canOpenLauncher || (!isRemote && s.serveProbing) || s.busy)
		})
		if startModelBtn.Clicked() {
			s.openServiceParamsDrawerForNew()
		}
	}
	return spec
}

func (s *viewState) libraryPageHeader(c *ui.Context) pageHeaderSpec {
	isRemote := s.remoteView()
	node := s.activeNode()
	reg := s.activeRegistry()
	spec := pageHeaderSpec{title: tr(c, "library.page.title")}
	if isRemote {
		spec.badges = s.remoteNodeHeaderBadges(c, node)
		spec.actions = func() {
			checking := s.nodeChecking(node.Record.NodeID)
			headerRefreshIconButton(c, tr(c, "nodes.lib.rescan"), checking).
				Disabled(checking || s.busy).
				OnClick(func() { s.probeNodes(node.Record.NodeID, true) })
			headerOutlineIconButton(c, remixicon.Eye, tr(c, "nodes.action.config")).
				OnClick(func() { s.openNodeConfig(node.Record.NodeID) })
		}
		return spec
	}
	spec.actions = func() {
		headerRefreshIconButton(c, tr(c, "models.action.rescan"), reg.Refreshing || s.refreshing).
			Disabled(s.busy || reg.Refreshing || s.refreshing).OnClick(s.refreshAssetsAction)
		headerOutlineIconButton(c, remixicon.Settings, tr(c, "downloads.page.settings")).
			OnClick(func() { s.openGeneralSettings() })
	}
	return spec
}

func (s *viewState) benchmarksPageHeader(c *ui.Context) pageHeaderSpec {
	if s.detailID != "" {
		return pageHeaderSpec{title: tr(c, "detail.title")}
	}
	if s.remoteView() {
		if s.benchFlowOpen {
			node := s.activeNode()
			title := tr(c, "dashboard.title")
			if s.speed != nil && s.speed.current != nil && s.speed.current.nodeID == node.Record.NodeID {
				title = tr(c, "speed.title")
			}
			return pageHeaderSpec{
				title:  title,
				badges: s.remoteNodeHeaderBadges(c, node),
			}
		}
		if s.openedSweepID() != "" {
			return s.sweepResultPageHeader(c)
		}
		return s.benchmarksListPageHeader(c)
	}
	if s.newTaskPending {
		if s.speed != nil && s.speed.current != nil {
			return pageHeaderSpec{title: tr(c, "speed.title")}
		}
		return pageHeaderSpec{title: tr(c, "dashboard.title")}
	}
	if !s.benchFlowOpen && s.openedSweepID() != "" {
		return s.sweepResultPageHeader(c)
	}
	if s.environmentMissing() {
		return pageHeaderSpec{title: tr(c, "benchmarks.page.title")}
	}
	if s.benchFlowOpen {
		title := tr(c, "dashboard.title")
		if s.speed != nil && s.speed.current != nil {
			title = tr(c, "speed.title")
		}
		return pageHeaderSpec{
			title: title,
			actions: func() {
				if headerOutlineIconButton(c, remixicon.History, tr(c, "reports.tab.history")).Clicked() {
					s.historyFromFlow = true
					s.benchFlowOpen = false
					s.benchmarksTab = benchmarksTabHistory
				}
			},
		}
	}
	return s.benchmarksListPageHeader(c)
}

func (s *viewState) benchmarksListPageHeader(c *ui.Context) pageHeaderSpec {
	isRemote := s.remoteView()
	node := s.activeNode()
	spec := pageHeaderSpec{title: tr(c, "benchmarks.page.title")}
	if isRemote {
		spec.badges = s.remoteNodeHeaderBadges(c, node)
	}
	spec.actions = func() {
		if s.hasActiveBenchmarkFlow() {
			if headerOutlineIconButton(c, remixicon.Play, tr(c, "benchmarks.action.open_flow")).Clicked() {
				s.benchFlowOpen = true
				s.benchmarksTab = benchmarksTabTasks
			}
		}
		label := tr(c, "benchmarks.action.new")
		if isRemote {
			if node.Online && !s.busy {
				if headerPrimaryIconButton(c, remixicon.Plus, label).Clicked() {
					s.openRemoteNewBenchmark()
				}
			} else {
				tip := tr(c, "nodes.remote.offline")
				if node.Online {
					tip = tr(c, "models.action.blocked.busy")
				}
				iconButtonWithTooltip(c, tip, func() ui.Element {
					return headerPrimaryIconButton(c, remixicon.Plus, "").Label(label).Disabled(true)
				})
			}
			return
		}
		hint := s.newTaskEntryHintFor(contextLocale(c))
		if hint == "" {
			if headerPrimaryIconButton(c, remixicon.Plus, label).Clicked() {
				s.newBenchmark()
			}
		} else {
			iconButtonWithTooltip(c, hint, func() ui.Element {
				return headerPrimaryIconButton(c, remixicon.Plus, "").Label(label).Disabled(true)
			})
		}
	}
	return spec
}

func (s *viewState) sweepResultPageHeader(c *ui.Context) pageHeaderSpec {
	r := s.sweepResultUI()
	if r.loadError != nil {
		return pageHeaderSpec{title: tr(c, "sweep.tab")}
	}
	rec, ok := s.findSweepRecord(r.openedID)
	if !ok {
		return pageHeaderSpec{title: tr(c, "sweep.tab")}
	}
	return pageHeaderSpec{
		title: sweepRecordTitleFor(c, rec),
		badges: func() {
			inlineBadge(c, tr(c, "sweep.tab"), stateNeutral, badgeOptions{Size: sizeSM, Style: badgeOutline})
			if node, ok := s.findNode(rec.NodeID); ok && rec.NodeID != core.LocalNodeID {
				inlineBadge(c, s.nodeName(c, node), stateNeutral, badgeOptions{Size: sizeSM})
			}
			inlineBadge(c, sweepStateLabelFor(c, rec.State), sweepStateKind(rec.State), badgeOptions{Size: sizeSM, Style: badgeDot})
			if r.staleIDs[rec.ID] {
				inlineBadge(c, tr(c, "sweep.result.stale"), stateWarning, badgeOptions{Size: sizeSM})
			}
		},
		actions: func() {
			switch {
			case rec.State == core.SweepStateRunning || r.continuingID == rec.ID:
				if headerOutlineIconButton(c, remixicon.Square, tr(c, "sweep.action.cancel")).Disabled(r.cancellingID == rec.ID).Clicked() {
					s.cancelSweep(rec.ID)
				}
			case rec.State == core.SweepStateInterrupted:
				if headerPrimaryIconButton(c, remixicon.Play, tr(c, "sweep.action.continue")).Disabled(s.busy || s.activeSweepID() != "" || s.sweepContinueBlocked(rec)).Clicked() {
					s.continueSweep(rec.ID, false)
				}
			}
		},
	}
}

func (s *viewState) reportsPageHeader(c *ui.Context) pageHeaderSpec {
	if s.nodes.compareOpen {
		return pageHeaderSpec{
			title: tr(c, "nodes.compare.title"),
			actions: func() {
				headerOutlineIconButton(c, remixicon.Layers, tr(c, "nodes.compare.action")).
					Disabled(s.nodes.compareLoading || len(s.reportSummaries()) < 2).
					OnClick(s.openReportComparePicker)
			},
		}
	}
	if s.speed != nil && s.speed.opened != nil {
		r := s.speed.opened
		return pageHeaderSpec{
			title: tr(c, "speed.result.title"),
			actions: func() {
				headerOutlineIconButton(c, remixicon.RotateCw, tr(c, "speed.action.new_with_combo")).
					Disabled(s.busy).
					OnClick(func() { s.newSpeedTask(r) })
			},
		}
	}
	if s.openedReport != nil {
		report := s.openedReport
		id := displayName(report.reference)
		title := trf(c, "reports.detail.title_with_id", "id", id)
		if !report.loading && report.failure == nil && len(report.index.Runs) > 0 {
			title = reportModel(report.index.Runs[report.run])
		}
		sweepID := s.findSweepIDForOpenedReport()
		spec := pageHeaderSpec{title: title}
		if sweepID != "" {
			ref := report.reference
			spec.actions = func() {
				headerOutlineIconButton(c, remixicon.SlidersHorizontal, tr(c, "sweep.history.open_batch")).
					OnClick(func() { s.openSweepFromReports(sweepID, ref) })
			}
		}
		return spec
	}
	spec := pageHeaderSpec{title: tr(c, "reports.title")}
	switch s.reportsTab {
	case reportsTabList:
		spec.actions = func() {
			if len(s.sweeps) > 0 {
				headerOutlineIconButton(c, remixicon.SlidersHorizontal, tr(c, "reports.action.view_batches")).
					OnClick(func() { s.reportsTab = reportsTabSweeps })
			}
			headerOutlineIconButton(c, remixicon.Layers, tr(c, "nodes.compare.action")).
				Disabled(len(s.reportSummaries()) < 2).
				OnClick(s.openReportComparePicker)
			headerOutlineIconButton(c, remixicon.Plus, tr(c, "reports.action.create_from_history")).
				OnClick(func() {
					s.reportDialogOpen = true
					s.reportDiscardConfirm = false
				})
		}
	case reportsTabSweeps:
		spec.actions = func() {
			headerRefreshIconButton(c, tr(c, "dashboard.history.refresh"), s.refreshing).
				Disabled(s.busy).
				OnClick(s.refreshAction)
			label := tr(c, "sweep.action.start")
			if s.remoteView() {
				node := s.activeNode()
				if node.Online && !s.busy {
					headerPrimaryIconButton(c, remixicon.Plus, label).OnClick(s.openNewSweepBenchmark)
				} else {
					tip := tr(c, "nodes.remote.offline")
					if node.Online {
						tip = tr(c, "models.action.blocked.busy")
					}
					iconButtonWithTooltip(c, tip, func() ui.Element {
						return headerPrimaryIconButton(c, remixicon.Plus, "").Label(label).Disabled(true)
					})
				}
				return
			}
			if hint := s.newTaskEntryHintFor(contextLocale(c)); hint == "" {
				headerPrimaryIconButton(c, remixicon.Plus, label).OnClick(s.openNewSweepBenchmark)
			} else {
				iconButtonWithTooltip(c, hint, func() ui.Element {
					return headerPrimaryIconButton(c, remixicon.Plus, "").Label(label).Disabled(true)
				})
			}
		}
	}
	return spec
}

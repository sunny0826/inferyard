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

func (s *viewState) shellContentTitle(c *ui.Context, trailingMeta func(*ui.Context)) {
	s.renderShellContentTitle(c, s.activePageHeader(c), trailingMeta)
}

func (s *viewState) renderShellContentTitle(c *ui.Context, spec pageHeaderSpec, trailingMeta func(*ui.Context)) {
	t := tokens(c)
	collapsed := s.shell != nil && !s.shell.LeftExpanded()
	sidePad := max(float32(0), t.Density.Page-16)
	leftPad := sidePad
	if collapsed {
		leftPad = 0
	}
	row := ui.Row(c.Key("content-title-bar")).Lang(uiLang(c)).Fill().AlignItems(ui.Center).
		Padding(0, sidePad, 0, leftPad).Gap(t.Density.Row)
	studioTooltipGroup(c, row, func() {
		ui.Row(c).Shrink(1).MinWidth(0).AlignItems(ui.Center).Gap(t.Density.Row).Clip().Children(func() {
			if collapsed {
				s.shellLeftHeader(c)
			}
			if spec.title != "" {
				headerHeading(c, spec.title)
			}
			if spec.badges != nil {
				spec.badges()
			}
		})
		ui.Spacer(c)
		ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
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
	case "overview":
		return s.overviewPageHeader(c)
	case "services":
		return s.servicesPageHeader(c)
	case "models":
		return s.modelsPageHeader(c)
	case "engines":
		return s.enginesPageHeader(c)
	case "benchmarks":
		return s.benchmarksPageHeader(c)
	case "reports":
		return s.reportsPageHeader(c)
	case "settings":
		return pageHeaderSpec{title: tr(c, "nav.settings")}
	default:
		return s.overviewPageHeader(c)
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
			return headerPrimaryCTAButton(c, remixicon.Plus, tr(c, "services.page.action.start_model"), "").
				Disabled(!canOpenLauncher || (!isRemote && s.serveProbing) || s.busy)
		})
		if startModelBtn.Clicked() {
			s.openServiceParamsDrawerForNew()
		}
	}
	return spec
}

func (s *viewState) modelsPageHeader(c *ui.Context) pageHeaderSpec {
	return s.assetPageHeader(c, "models.page.title")
}

func (s *viewState) enginesPageHeader(c *ui.Context) pageHeaderSpec {
	return s.assetPageHeader(c, "engines.page.title")
}

func (s *viewState) assetPageHeader(c *ui.Context, titleKey string) pageHeaderSpec {
	isRemote := s.remoteView()
	node := s.activeNode()
	reg := s.activeRegistry()
	spec := pageHeaderSpec{title: tr(c, titleKey)}
	if isRemote {
		spec.badges = s.remoteNodeHeaderBadges(c, node)
		spec.actions = func() {
			checking := s.nodeChecking(node.Record.NodeID)
			headerRefreshIconButton(c, tr(c, "nodes.lib.rescan"), checking).
				Disabled(checking || s.busy).
				OnClick(func() { s.probeNodes(node.Record.NodeID, true) })
			headerPlainIconButton(c, remixicon.Eye, tr(c, "nodes.action.config")).
				OnClick(func() { s.openNodeConfig(node.Record.NodeID) })
		}
		return spec
	}
	spec.actions = func() {
		headerRefreshIconButton(c, tr(c, "models.action.rescan"), reg.Refreshing || s.refreshing).
			Disabled(s.busy || reg.Refreshing || s.refreshing).OnClick(s.refreshAssetsAction)
		headerPlainIconButton(c, remixicon.Settings, tr(c, "downloads.page.settings")).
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
		if s.localSpeedCurrent() != nil {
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
		if s.localSpeedCurrent() != nil {
			title = tr(c, "speed.title")
		}
		return pageHeaderSpec{
			title: title,
			actions: func() {
				if headerPlainIconButton(c, remixicon.History, tr(c, "reports.tab.history")).Clicked() {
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
			ui.Row(c.Key("bench-open-flow-action")).AlignItems(ui.Center).Gap(tokens(c).Density.Tight).Transition(collapseTransition(c)).Children(func() {
				if headerPlainIconButton(c, remixicon.Play, tr(c, "benchmarks.action.open_flow")).Clicked() {
					s.benchFlowOpen = true
					s.benchmarksTab = benchmarksTabTasks
				}
				headerActionDivider(c)
			})
		}
		label := tr(c, "benchmarks.action.new")
		if isRemote {
			if node.Online && !s.busy {
				if headerPrimaryCTAButton(c, remixicon.Plus, label, "").Clicked() {
					s.openRemoteNewBenchmark()
				}
			} else {
				tip := tr(c, "nodes.remote.offline")
				if node.Online {
					tip = tr(c, "models.action.blocked.busy")
				}
				withDisabledTooltip(c, tip, func() ui.Element {
					return headerPrimaryCTAButton(c, remixicon.Plus, label, "").Disabled(true)
				})
			}
			return
		}
		hint := s.newTaskEntryHintFor(contextLocale(c))
		if hint == "" {
			if headerPrimaryCTAButton(c, remixicon.Plus, label, "").Clicked() {
				s.newBenchmark()
			}
		} else {
			withDisabledTooltip(c, hint, func() ui.Element {
				return headerPrimaryCTAButton(c, remixicon.Plus, label, "").Disabled(true)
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
			if node, ok := s.findNode(rec.NodeID); ok && rec.NodeID != core.LocalNodeID {
				inlineBadge(c, s.nodeName(c, node), stateNeutral, badgeOptions{Size: sizeSM})
			}
			inlineBadge(c, sweepStateLabelFor(c, rec.State), sweepStateKind(rec.State), badgeOptions{Size: sizeSM, Style: badgeDot})
		},
		actions: func() {
			hasDoneItem := false
			for _, it := range rec.Items {
				if it.Status == core.SweepItemDone && it.Metrics != nil {
					hasDoneItem = true
					break
				}
			}
			headerPlainIconButton(c, remixicon.Share, tr(c, "share_card.action.export")).
				Disabled(!hasDoneItem).
				OnClick(func() {
					if hasDoneItem {
						s.openShareCard(c, buildSweepShareCard(contextLocale(c), rec))
					}
				})
			switch {
			case rec.State == core.SweepStateRunning || r.continuingID == rec.ID:
				headerActionDivider(c)
				if headerDangerIconButton(c, remixicon.Square, tr(c, "sweep.action.cancel")).Disabled(r.cancellingID == rec.ID).Clicked() {
					s.cancelSweep(rec.ID)
				}
			case rec.State == core.SweepStateInterrupted:
				headerActionDivider(c)
				if headerPrimaryCTAButton(c, remixicon.Play, tr(c, "sweep.action.continue"), "").Disabled(s.busy || s.activeSweepID() != "" || s.sweepContinueBlocked(rec)).Clicked() {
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
				cmpData := s.nodes.comparison
				canShare := cmpData != nil && !s.nodes.compareLoading && s.nodes.compareErr == nil
				headerPlainIconButton(c, remixicon.Share, tr(c, "share_card.action.export")).
					Disabled(!canShare).
					OnClick(func() {
						if canShare {
							s.openShareCard(c, buildCompareShareCard(contextLocale(c), cmpData))
						}
					})
				headerPlainIconButton(c, remixicon.Layers, tr(c, "nodes.compare.action")).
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
				canShare := r.summary != nil || len(r.samples) > 0
				headerPlainIconButton(c, remixicon.Share, tr(c, "share_card.action.export")).
					Disabled(!canShare).
					OnClick(func() {
						if canShare {
							s.openShareCard(c, buildSpeedShareCard(contextLocale(c), r, s.shareCardHardwareForNode(r.nodeID)))
						}
					})
				headerPlainIconButton(c, remixicon.RotateCw, tr(c, "speed.action.new_with_combo")).
					Disabled(s.busy).
					OnClick(func() { s.newSpeedTask(r) })
			},
		}
	}
	if s.openedReport != nil {
		report := s.openedReport
		id := displayName(report.reference)
		title := trf(c, "reports.detail.title_with_id", "id", id)
		loaded := !report.loading && report.failure == nil && report.index != nil && len(report.index.Runs) > 0
		if loaded {
			title = reportModel(report.index.Runs[report.run])
		}
		sweepID := s.findSweepIDForOpenedReport()
		ref := report.reference
		spec := pageHeaderSpec{
			title: title,
			actions: func() {
				headerPlainIconButton(c, remixicon.Share, tr(c, "share_card.action.export")).
					Disabled(!loaded).
					OnClick(func() {
						if !loaded {
							return
						}
						fallbackHW := ""
						if nodeID, _, isRemote := remoteReportReferenceParts(ref); isRemote {
							fallbackHW = s.shareCardHardwareForNode(nodeID)
						} else {
							fallbackHW = s.shareCardHardwareForNode(core.LocalNodeID)
						}
						spec := buildBatchReportShareCard(contextLocale(c), report.index.Runs, report.run, fallbackHW)
						s.openShareCard(c, spec)
					})
				if sweepID != "" {
					headerPlainIconButton(c, remixicon.SlidersHorizontal, tr(c, "sweep.history.open_batch")).
						OnClick(func() { s.openSweepFromReports(sweepID, ref) })
				}
				var run core.ReportRun
				canRun := false
				if loaded {
					run = report.index.Runs[report.run]
					canRun = s.canRunReportRun(ref, run)
				}
				headerActionDivider(c)
				if headerPrimaryCTAButton(c, remixicon.Play, tr(c, "reports.action.run_with_config"), "").Disabled(!canRun).Clicked() && canRun {
					s.openServiceParamsFromReportRun(ref, run)
				}
			},
		}
		return spec
	}
	spec := pageHeaderSpec{title: tr(c, "reports.title")}
	switch s.reportsTab {
	case reportsTabList:
		spec.actions = func() {
			if len(s.sweeps) > 0 {
				ui.Row(c.Key("reports-view-batches-action")).AlignItems(ui.Center).Transition(collapseTransition(c)).Children(func() {
					headerPlainIconButton(c, remixicon.SlidersHorizontal, tr(c, "reports.action.view_batches")).
						OnClick(func() { s.reportsTab = reportsTabSweeps })
				})
			}
			headerPlainIconButton(c, remixicon.Layers, tr(c, "nodes.compare.action")).
				Disabled(len(s.reportSummaries()) < 2).
				OnClick(s.openReportComparePicker)
			headerActionDivider(c)
			headerPrimaryCTAButton(c, remixicon.Plus, tr(c, "reports.dialog.create"), tr(c, "reports.action.create_from_history")).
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
			headerActionDivider(c)
			label := tr(c, "sweep.action.start")
			if s.remoteView() {
				node := s.activeNode()
				if node.Online && !s.busy {
					headerPrimaryCTAButton(c, remixicon.Plus, label, "").OnClick(s.openNewSweepBenchmark)
				} else {
					tip := tr(c, "nodes.remote.offline")
					if node.Online {
						tip = tr(c, "models.action.blocked.busy")
					}
					withDisabledTooltip(c, tip, func() ui.Element {
						return headerPrimaryCTAButton(c, remixicon.Plus, label, "").Disabled(true)
					})
				}
				return
			}
			if hint := s.newTaskEntryHintFor(contextLocale(c)); hint == "" {
				headerPrimaryCTAButton(c, remixicon.Plus, label, "").OnClick(s.openNewSweepBenchmark)
			} else {
				withDisabledTooltip(c, hint, func() ui.Element {
					return headerPrimaryCTAButton(c, remixicon.Plus, label, "").Disabled(true)
				})
			}
		}
	}
	return spec
}

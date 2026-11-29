package pages

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/reicon"
	"inferyard/studio/internal/inferyard"
)

func (s *viewState) remoteLibraryView(c *ui.Context) {
	t := tokens(c)
	node := s.activeNode()
	nodeID := node.Record.NodeID
	name := s.nodeName(c, node)
	assets := nodeAssetScan(node)
	checking := s.nodeChecking(nodeID)
	statusText, statusKind := s.nodeStatusBadge(c, node)
	rec, _ := core.ParseStarterRecommendation(node.DeviceSnapshot.Snapshot)
	recOpts := starterOptions(rec)
	if s.nodes.remoteModelSource == "" {
		s.nodes.remoteModelSource = s.effectiveDownloadSource()
	}
	if !s.nodes.remoteTabSelected {
		s.nodes.remoteTab = libraryTabRecommended
		if len(recOpts) == 0 && nodeTargetPlatform(node) != "" {
			s.nodes.remoteTab = libraryTabEngines
		}
	}

	ui.Column(c.Key("remote-library-" + nodeID)).FillWidth().Gap(t.Density.Section).Children(func() {
		studioTooltipGroup(c, ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row), func() {
			s.header(c, tr(c, "library.page.title"))
			inlineBadge(c, name, stateNeutral, badgeOptions{Size: sizeSM})
			inlineBadge(c, statusText, statusKind, badgeOptions{Size: sizeSM, Style: badgeDot})
			ui.Box(c).Grow(1)
			refreshIconButton(c, tr(c, "nodes.lib.rescan"), checking).
				Disabled(checking || s.busy).
				OnClick(func() { s.probeNodes(nodeID, true) })
			outlineIconButton(c, reicon.Eye, tr(c, "nodes.action.config")).
				OnClick(func() { s.openNodeConfig(nodeID) })
		})

		if !node.Online {
			scale := stateScale(c, stateWarning)
			applyNeutralNoticeStrip(c, ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row), scale, false).Children(func() {
				components.Icon(c, reicon.Clock).Size(15, 15).Shrink(0).TextColor(semanticAccentColor(c, scale)).Role(ui.RoleNone)
				ui.Text(c, tr(c, "nodes.lib.offline_strip")).FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).Grow(1).MinWidth(200)
				refreshIconButton(c, tr(c, "nodes.action.check"), checking).
					Disabled(checking || s.busy).OnClick(func() { s.checkNode(nodeID) })
			})
		}

		s.renderRemoteHardwareCard(c, node, assets)

		if downloads := visibleRemoteDownloads(node.Downloads); len(downloads) > 0 {
			s.renderRemoteDownloadsCard(c, node, downloads)
		}

		s.renderRemoteLibraryTabs(c, len(recOpts), len(assets.Models), len(assets.Engines))

		switch s.nodes.remoteTab {
		case libraryTabModels:
			s.renderRemoteModelsTab(c, node, assets)
		case libraryTabEngines:
			s.renderRemoteEnginesTab(c, node, assets)
		default:
			s.renderRemoteRecommendedTab(c, node, assets, recOpts)
		}
	})

	s.remoteModelDrawer(c, node, assets)
	s.remoteEngineDrawer(c, node)
}

func (s *viewState) renderRemoteHardwareCard(c *ui.Context, node core.NodeSnapshot, assets inferyard.AssetScan) {
	t := tokens(c)
	snapshot, parseErr := parseDeviceSnapshot(node.DeviceSnapshot.Snapshot)
	hw := nodeHardware(snapshot)
	var parts []string
	if summary := s.nodeHardwareLabel(c, node); summary != "" {
		parts = append(parts, summary)
	}
	if free := nodeDiskFree(node, assets, hw); free != nil {
		parts = append(parts, trf(c, "nodes.lib.hw_disk_free", "disk", formatDownloadBytes(*free)))
	}
	headerLine := strings.Join(parts, " · ")
	if headerLine == "" {
		headerLine = s.nodeName(c, node)
	}

	readyBadgeText := tr(c, "library.hw.ready")
	readyBadgeKind := stateSuccess
	if !node.Online {
		readyBadgeText = tr(c, "nodes.lib.hw_cached")
		readyBadgeKind = stateNeutral
	} else if len(assets.Models) == 0 || len(assets.Engines) == 0 {
		readyBadgeText = tr(c, "library.hw.missing")
		readyBadgeKind = stateWarning
	}

	applyMaterial(c, ui.Column(c.Key("remote-hw-card")).FillWidth().Padding(t.Card.Padding).Gap(t.Density.Row), materialCard).Radius(t.Radius.Surface).Children(func() {
		studioTooltipGroup(c, ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row), func() {
			components.Icon(c, reicon.Cpu).Size(16, 16).Shrink(0).TextColor(stateColor(c, stateActive)).Role(ui.RoleNone)
			ui.Text(c, headerLine).Bold().FontSize(t.Type.Body).FontFeatures("tnum").MinWidth(0).SingleLine()
			inlineBadge(c, readyBadgeText, readyBadgeKind, badgeOptions{Size: sizeSM})
			ui.Box(c).Grow(1)
			btnLabel := tr(c, "nodes.lib.hw_expand")
			btnIcon := reicon.ChevronDown
			if s.nodes.hwExpanded {
				btnLabel = tr(c, "nodes.lib.hw_collapse")
				btnIcon = reicon.ChevronUp
			}
			if outlineIconButton(c, btnIcon, btnLabel).Clicked() {
				s.nodes.hwExpanded = !s.nodes.hwExpanded
			}
		})
		if s.nodes.hwExpanded && len(hw) > 0 && parseErr == nil {
			applyMaterial(c, ui.Column(c).FillWidth().Gap(t.Density.Tight).Padding(t.Density.Row, t.Density.Stack), materialSunken).Children(func() {
				deviceHardwareRows(c, hw)
			})
		}
	})
}

func (s *viewState) renderRemoteDownloadsCard(c *ui.Context, node core.NodeSnapshot, downloads []core.RemoteDownloadTask) {
	t := tokens(c)
	name := s.nodeName(c, node)
	card(c, trf(c, "nodes.lib.dl_section", "node", name), func() {
		ui.Column(c).FillWidth().Gap(t.Density.Row).Children(func() {
			for _, dl := range downloads {
				ratio := 0.0
				if dl.TotalBytes > 0 {
					ratio = min(1.0, max(0.0, float64(dl.DownloadedBytes)/float64(dl.TotalBytes)))
				} else if dl.Percent != nil {
					ratio = min(1.0, max(0.0, *dl.Percent/100))
				}
				srcLabel := remoteDownloadSourceLabel(dl.Source)
				applyMaterial(c, ui.Column(c.Key("remote-dl-row-"+dl.TaskID)).FillWidth().Gap(t.Density.Tight).Padding(t.Density.Stack), materialSunken).Radius(t.Radius.Control).Children(func() {
					ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
						ui.Text(c, dl.Title).Bold().FontSize(t.Type.Body).MinWidth(0).SingleLine()
						if srcLabel != "" {
							inlineBadge(c, srcLabel, stateNeutral, badgeOptions{Size: sizeSM})
						}
						inlineBadge(c, tr(c, "nodes.lib.dl_direct_badge"), stateInfo, badgeOptions{Size: sizeSM})
						if dl.State == "failed" {
							inlineBadge(c, tr(c, "common.state.failed"), stateDanger, badgeOptions{Size: sizeSM})
						}
						ui.Box(c).Grow(1)
						progressText := formatDownloadBytes(dl.DownloadedBytes)
						if dl.TotalBytes > 0 {
							progressText += " / " + formatDownloadBytes(dl.TotalBytes)
						}
						if dl.State == "downloading" && dl.BytesPerSecond > 0 {
							progressText += " · " + formatRate(dl.BytesPerSecond)
						}
						ui.Text(c, progressText).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).SingleLine()
						studioTooltipGroup(c, ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(t.Density.Tight), func() {
							if dl.State == "failed" {
								req, canRetry := s.nodeDownloadRetryRequest(node, dl)
								if outlineIconButton(c, reicon.RefreshCw, tr(c, "nodes.lib.dl_retry")).
									Disabled(!canRetry || !node.Online || s.busy).Clicked() {
									s.requestNodeDownload(node, req, nil)
								}
							} else if dangerIconButton(c, reicon.X, tr(c, "nodes.lib.dl_cancel")).Disabled(!node.Online || s.busy).Clicked() {
								s.cancelRemoteDownload(node, dl.TaskID)
							}
						})
					})
					progressBar(c, ratio, dl.Title)
				})
			}
		})
	})
}

func (s *viewState) renderRemoteLibraryTabs(c *ui.Context, recCount, modelCount, engineCount int) {
	t := tokens(c)
	tabs := []struct {
		idx   int
		label string
		count int
		icon  func() *ui.SVG
	}{
		{libraryTabRecommended, tr(c, "library.tab.recommended"), recCount, reicon.Star},
		{libraryTabModels, tr(c, "library.tab.models"), modelCount, reicon.Box},
		{libraryTabEngines, tr(c, "library.tab.engines"), engineCount, reicon.Cpu},
	}
	tabPos := 0
	for i, tab := range tabs {
		if tab.idx == s.nodes.remoteTab {
			tabPos = i
			break
		}
	}
	ui.Column(c.Key("remote-library-tabbar")).FillWidth().Children(func() {
		bar := ui.TabsBase(c, &tabPos, len(tabs))
		bar.List.FillWidth().AlignItems(ui.End).Gap(t.Density.Section).
			BorderWidth(0, 0, 1, 0).BorderColor(t.Color.BorderDefault).Children(func() {
			for i, tab := range tabs {
				active := s.nodes.remoteTab == tab.idx
				item := bar.Tab(i).Column().AlignItems(ui.Center).Label(tab.label)
				fg := t.Color.FgSecondary
				if active {
					fg = t.Color.FgPrimary
				} else if item.Hovered() {
					fg = t.Color.FgPrimary.Alpha(.82)
				}
				item.Children(func() {
					row := ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Tight).
						Padding(t.Density.Row, t.Density.Tight, t.Density.Row, t.Density.Tight).
						Radius(t.Radius.Control)
					if !active && item.Hovered() {
						row.Background(t.Color.SurfaceHover)
					}
					row.Children(func() {
						components.Icon(c, tab.icon).Size(15, 15).TextColor(fg)
						txt := ui.Text(c, tab.label).FontSize(t.Type.Body).TextColor(fg).SingleLine()
						if active {
							txt.Bold()
						}
						cntBg, cntFg := t.Color.Sunken, t.Color.FgSecondary
						if active {
							cntBg, cntFg = t.Color.AccentSubtleBg, t.Color.FgPrimary
						}
						ui.Box(c).AlignSelf(ui.Center).Padding(1, 7).Radius(t.Radius.Full).Background(cntBg).Children(func() {
							ui.Text(c, fmt.Sprintf("%d", tab.count)).FontSize(c.Theme().Rem(.86)).FontFeatures("tnum").TextColor(cntFg).SingleLine()
						})
					})
					barColor := ui.RGBA(0, 0, 0, 0)
					if active {
						barColor = t.Color.Accent
					}
					ui.Box(c).FillWidth().Height(2).Radius(t.Radius.Full).Background(barColor)
				})
			}
			ui.Box(c).Grow(1)
		})
		if tabPos >= 0 && tabPos < len(tabs) && tabs[tabPos].idx != s.nodes.remoteTab {
			s.nodes.remoteTab = tabs[tabPos].idx
			s.nodes.remoteTabSelected = true
		}
	})
}

func (s *viewState) renderRemoteRecommendedTab(c *ui.Context, node core.NodeSnapshot, assets inferyard.AssetScan, opts []starterOption) {
	t := tokens(c)
	if len(opts) == 0 {
		emptyGuideCard(c, emptyGuideOptions{Icon: reicon.Star, Title: tr(c, "nodes.lib.rec_unavailable"), Surface: emptyCard})
		return
	}
	nodeID := node.Record.NodeID
	selected := s.nodes.remoteStarterSelected[nodeID]
	if selected < 0 || selected >= len(opts) {
		selected = 0
	}
	chosen := opts[selected]

	name := s.nodeName(c, node)

	applyMaterial(c, ui.Column(c.Key("remote-starter-card")).FillWidth().Gap(t.Density.CardGap).Padding(t.Card.Padding), materialCard).Children(func() {
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			ui.Row(c).Grow(1).MinWidth(0).Wrap().AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
				heading(c, tr(c, "downloads.starter.heading"), 3)
				badge(c, trf(c, "downloads.starter.options_count_badge", "count", strconv.Itoa(len(opts))), stateNeutral, badgeOptions{Style: badgeSoft, Size: sizeSM})
			})
			remoteModelSourceControl(c, tr(c, "nodes.lib.rec_source_label"), &s.nodes.remoteModelSource)
		})

		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Stretch).Gap(t.Density.Row).Children(func() {
			for i, opt := range opts {
				s.renderRemoteStarterTile(c, nodeID, assets, i, opt, i == selected)
			}
		})

		ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			req := remoteStarterRequest(chosen, s.nodes.remoteModelSource, nodeTargetPlatform(node))
			if !node.Online {
				ui.Text(c, tr(c, "nodes.lib.rec_offline_hint")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).Grow(1).MinWidth(180)
			} else if req.SourceURL == "" {
				ui.Text(c, tr(c, "nodes.lib.rec_source_unavailable")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).Grow(1).MinWidth(180)
			} else {
				ui.Box(c).Grow(1)
			}
			ctaLabel := trf(c, "nodes.lib.rec_cta", "node", name)
			if remoteDownloadInFlight(node, req.Title) {
				button(c, tr(c, "downloads.action.downloading")).Disabled(true)
			} else if primaryButton(c, ctaLabel).Disabled(!node.Online || s.busy || req.SourceURL == "" || remoteModelInstalled(assets, req.Title) || remoteModelInstalled(assets, remoteModelURLTitle(req.SourceURL))).Clicked() {
				s.requestNodeDownload(node, req, nil)
			}
		})
	})
}

func (s *viewState) renderRemoteStarterTile(c *ui.Context, nodeID string, assets inferyard.AssetScan, idx int, opt starterOption, selected bool) {
	t := tokens(c)
	installed := remoteModelInstalled(assets, starterOptionTitle(opt))
	tile := ui.Column(c.Key("remote-starter-opt-" + opt.ModelID)).MinWidth(210).Grow(1).Gap(t.Density.Row).
		Padding(t.Density.Stack).Radius(t.Radius.Floating).Role(ui.RoleButton).Focusable().
		Label(trf(c, "downloads.starter.select_option_label", "id", opt.ModelID))
	bg, border := t.Color.Sunken, t.Color.BorderSubtle
	if selected {
		bg = t.Color.Surface
		if c.Theme().Dark {
			bg = t.Color.Elevated
		}
		border = t.Color.Accent
	} else if tile.Hovered() {
		bg, border = t.Color.SurfaceHover, t.Color.BorderStrong
	}
	tile.Background(bg).Border(1.5, border)
	if selected {
		applyShadow(tile, t.Elevation.XS)
	}
	tile.OnClick(func() {
		if s.nodes.remoteStarterSelected == nil {
			s.nodes.remoteStarterSelected = make(map[string]int)
		}
		s.nodes.remoteStarterSelected[nodeID] = idx
	})
	tile.Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
			ui.Row(c).Grow(1).MinWidth(0).Wrap().AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
				badge(c, starterTierLabel(opt.Tier), starterTierState(opt.Tier), badgeOptions{Style: badgeSoft, Size: sizeSM})
				if opt.FitLevel != "" {
					badge(c, deviceLabel(opt.FitLevel), starterFitState(opt.FitLevel), badgeOptions{Style: badgeOutline, Size: sizeSM})
				}
				if installed {
					badge(c, tr(c, "downloads.badge.installed"), stateSuccess, badgeOptions{Style: badgeSoft, Size: sizeSM})
				}
			})
			checkCircle := ui.Box(c).Size(16, 16).Radius(t.Radius.Full).AlignItems(ui.Center).Justify(ui.Center).Shrink(0)
			if selected {
				checkCircle.Background(t.Color.Accent).Children(func() {
					components.Icon(c, reicon.Check).Size(10, 10).TextColor(t.Color.FgOnAccent)
				})
			} else {
				checkCircle.Border(1.5, t.Color.BorderStrong)
			}
		})
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			modelIconBox(c, opt.ModelTitle+" "+opt.Family+" "+opt.ModelID, 32, t.Radius.Control)
			ui.Column(c).Grow(1).MinWidth(0).Gap(t.Density.Hairline).Children(func() {
				ui.Text(c, starterOptionTitle(opt)).Bold()
				engineMeta := starterEngineLabel(opt.Engine)
				if opt.Backend != "" {
					engineMeta += " · " + deviceLabel(opt.Backend)
				}
				ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
					renderBrandEngineIcon(c, opt.Engine, 12, t.Color.FgSecondary)
					ui.Text(c, engineMeta).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
				})
			})
		})
		ui.Spacer(c)
		ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
		ui.Row(c).FillWidth().Wrap().Gap(t.Density.Stack).Children(func() {
			if opt.EstimatedDownloadBytes > 0 {
				starterTileMetric(c, tr(c, "downloads.starter.metric.download"), formatDownloadBytes(opt.EstimatedDownloadBytes))
			}
			if opt.EstimatedRAMBytes > 0 {
				starterTileMetric(c, tr(c, "downloads.starter.metric.ram"), formatDownloadBytes(opt.EstimatedRAMBytes))
			}
			if opt.RecommendedContext > 0 {
				starterTileMetric(c, tr(c, "downloads.starter.metric.context"), starterContextShort(opt.RecommendedContext))
			}
		})
	})
}

func nodeAssetScan(node core.NodeSnapshot) inferyard.AssetScan {
	if parsed := node.AssetsSnapshot.Parsed; parsed != nil {
		return *parsed
	}
	scan, _ := inferyard.ParseAssetScan(node.AssetsSnapshot.Snapshot)
	return scan
}

func nodeModelRoot(node core.NodeSnapshot, scan inferyard.AssetScan) string {
	if node.Record.ModelsRoot != "" {
		return node.Record.ModelsRoot
	}
	for _, root := range scan.Roots {
		if root.Kind == "models" {
			return root.Path
		}
	}
	return ""
}

func nodeDiskFree(node core.NodeSnapshot, scan inferyard.AssetScan, hw deviceObject) *int64 {
	rootPath := nodeModelRoot(node, scan)
	for _, root := range scan.Roots {
		if root.Kind == "models" && root.Path == rootPath && root.DiskFreeBytes != nil {
			return root.DiskFreeBytes
		}
	}
	if value, ok := hw["disk_free_bytes"].(json.Number); ok {
		if bytes, err := value.Int64(); err == nil && bytes >= 0 {
			return &bytes
		}
	}
	return nil
}

func activeNodeServiceCount(node core.NodeSnapshot) int {
	count := 0
	for _, service := range node.Services {
		if engineLocked(service.State) {
			count++
		}
	}
	return count
}

func activeNodeDownloadCount(node core.NodeSnapshot) int {
	count := 0
	for _, task := range node.Downloads {
		if !terminal(task.State) {
			count++
		}
	}
	return count
}

func visibleRemoteDownloads(tasks []core.RemoteDownloadTask) []core.RemoteDownloadTask {
	latest := map[string]core.RemoteDownloadTask{}
	for _, task := range tasks {
		key := task.Kind + "\x00" + task.Title
		previous, ok := latest[key]
		if !ok || previous.StartedAt <= task.StartedAt {
			latest[key] = task
		}
	}
	var visible []core.RemoteDownloadTask
	for _, task := range tasks {
		key := task.Kind + "\x00" + task.Title
		if !terminal(task.State) || (task.State == "failed" && latest[key].TaskID == task.TaskID) {
			visible = append(visible, task)
		}
	}
	return visible
}

func remoteDownloadSourceLabel(source string) string {
	for _, option := range downloadSourceOptions {
		if source == option.value {
			return option.label
		}
	}
	if source == "github" {
		return "GitHub"
	}
	return source
}
